package decision

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/baalimago/clai/internal/diag"
)

// DocumentVersion is the questions document version clai reads.
const DocumentVersion = 1

// QuestionType is the type of one question in a questions document.
type QuestionType string

const (
	Noul   QuestionType = "noul"
	Choice QuestionType = "choice"
	Score  QuestionType = "score"
	Box    QuestionType = "box"
)

// Option is one choice: its key and its description as written.
type Option struct {
	Key         string
	Description json.RawMessage
}

// NoulCriteria are a noul question's optional descriptions of yes and no;
// a nil field was absent.
type NoulCriteria struct {
	True  json.RawMessage
	False json.RawMessage
}

// Question is one question of a questions document. Instructions is nil
// when absent. Options belong to a choice, Levels to a score, Noul to a noul
// question that has criteria.
type Question struct {
	ID           string
	Type         QuestionType
	Instructions json.RawMessage
	Options      []Option
	Levels       []json.RawMessage
	Noul         *NoulCriteria
	// Criteria is the question's criteria exactly as written, nil when absent.
	Criteria json.RawMessage
}

// Questions is a parsed questions document v1, in document order.
type Questions struct {
	list []Question
}

// NewQuestions builds a document from questions already validated by the
// caller, for tests and for adapters that rebuild one.
func NewQuestions(list ...Question) Questions {
	return Questions{list: append([]Question(nil), list...)}
}

// List returns the questions in document order.
func (q Questions) List() []Question { return append([]Question(nil), q.list...) }

// Len is the number of questions.
func (q Questions) Len() int { return len(q.list) }

// ParseQuestions reads a questions document v1:
//
//	{"version": 1, "questions": {"<id>": {"type": "noul|choice|score|box",
//	  "instructions": …, "criteria": …}}}
//
// It checks the document's own structure; the limits of a route are checked
// by Limits.Validate. Every failure is an *Error with CodeInvalidDocument.
func ParseQuestions(data []byte) (Questions, error) {
	q, err := parseQuestions(data)
	if err != nil {
		return Questions{}, Fail(CodeInvalidDocument, diag.Errorf("questions document: %w", err))
	}
	return q, nil
}

type documentV1 struct {
	Version   *int            `json:"version"`
	Questions json.RawMessage `json:"questions"`
}

func parseQuestions(data []byte) (Questions, error) {
	var doc documentV1
	if err := decodeStrict(data, &doc); err != nil {
		return Questions{}, err
	}
	if doc.Version == nil {
		return Questions{}, fmt.Errorf("version is missing, want %d", DocumentVersion)
	}
	if *doc.Version != DocumentVersion {
		return Questions{}, fmt.Errorf("version %d is not supported, want %d", *doc.Version, DocumentVersion)
	}
	members, err := orderedMembers(doc.Questions, "questions")
	if err != nil {
		return Questions{}, err
	}
	if len(members) == 0 {
		return Questions{}, errors.New("questions must hold at least one question")
	}
	out := Questions{list: make([]Question, 0, len(members))}
	for _, m := range members {
		question, err := parseQuestion(m.key, m.value)
		if err != nil {
			return Questions{}, diag.Errorf("question %q: %w", m.key, err)
		}
		out.list = append(out.list, question)
	}
	return out, nil
}

type questionV1 struct {
	Type         QuestionType    `json:"type"`
	Instructions json.RawMessage `json:"instructions"`
	Criteria     json.RawMessage `json:"criteria"`
}

type noulCriteriaV1 struct {
	True  json.RawMessage `json:"true"`
	False json.RawMessage `json:"false"`
}

func parseQuestion(id string, raw json.RawMessage) (Question, error) {
	if strings.TrimSpace(id) == "" {
		return Question{}, errors.New("the id must not be empty")
	}
	var q questionV1
	if err := decodeStrict(raw, &q); err != nil {
		return Question{}, err
	}
	out := Question{ID: id, Type: q.Type, Instructions: nonNull(q.Instructions), Criteria: nonNull(q.Criteria)}
	switch q.Type {
	case Noul:
		if out.Criteria == nil {
			return out, nil
		}
		var c noulCriteriaV1
		if err := decodeStrict(out.Criteria, &c); err != nil {
			return Question{}, diag.Errorf("noul criteria must be an object with \"true\" and \"false\": %w", err)
		}
		out.Noul = &NoulCriteria{True: nonNull(c.True), False: nonNull(c.False)}
	case Choice:
		if out.Criteria == nil {
			return Question{}, errors.New("a choice needs criteria, an object of options")
		}
		members, err := orderedMembers(out.Criteria, "choice criteria")
		if err != nil {
			return Question{}, err
		}
		if len(members) == 0 {
			return Question{}, errors.New("choice criteria must hold at least one option")
		}
		for _, m := range members {
			if m.key == "" {
				return Question{}, errors.New("a choice option key must not be empty")
			}
			out.Options = append(out.Options, Option{Key: m.key, Description: nonNull(m.value)})
		}
	case Score:
		if out.Criteria == nil {
			return Question{}, errors.New("a score needs criteria, an array of levels")
		}
		if err := json.Unmarshal(out.Criteria, &out.Levels); err != nil {
			return Question{}, errors.New("score criteria must be an array of levels")
		}
		if len(out.Levels) == 0 {
			return Question{}, errors.New("score criteria must hold at least one level")
		}
	case Box:
		if out.Criteria != nil {
			return Question{}, errors.New("a box question takes no criteria")
		}
	case "":
		return Question{}, errors.New("type is missing, want noul, choice, score or box")
	default:
		return Question{}, fmt.Errorf("type %q is unknown, want noul, choice, score or box", q.Type)
	}
	return out, nil
}

func nonNull(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil
	}
	return raw
}

func decodeStrict(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("trailing data after the JSON value")
	}
	return nil
}

type rawMember struct {
	key   string
	value json.RawMessage
}

// orderedMembers reads a JSON object's members in their order and refuses a
// repeated key, which a map would silently collapse.
func orderedMembers(raw json.RawMessage, what string) ([]rawMember, error) {
	if nonNull(raw) == nil {
		return nil, fmt.Errorf("%s is missing", what)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return nil, diag.Errorf("%s: %w", what, err)
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, fmt.Errorf("%s must be an object", what)
	}
	seen := map[string]bool{}
	var members []rawMember
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, diag.Errorf("%s: %w", what, err)
		}
		key, _ := tok.(string)
		if seen[key] {
			return nil, fmt.Errorf("%s: key %q appears twice", what, key)
		}
		seen[key] = true
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, diag.Errorf("%s: %q: %w", what, key, err)
		}
		members = append(members, rawMember{key: key, value: value})
	}
	return members, nil
}
