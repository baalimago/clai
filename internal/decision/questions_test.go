package decision

import (
	"errors"
	"strings"
	"testing"
)

const specExample = `{"version": 1,
 "questions": {
   "urgent": {"type": "noul", "instructions": "Is it urgent?", "criteria": {"true": "blocked", "false": "fine"}},
   "kind":   {"type": "choice", "instructions": "Which kind?", "criteria": {"bug": "a defect", "feature": null}},
   "risk":   {"type": "score", "instructions": "How risky?", "criteria": ["low", "medium", "high"]},
   "where":  {"type": "box", "instructions": "Where?"}}}`

func TestParseQuestionsKeepsDocumentOrder(t *testing.T) {
	q, err := ParseQuestions([]byte(specExample))
	if err != nil {
		t.Fatalf("ParseQuestions: %v", err)
	}
	list := q.List()
	var ids []string
	for _, question := range list {
		ids = append(ids, question.ID)
	}
	if got := strings.Join(ids, ","); got != "urgent,kind,risk,where" {
		t.Fatalf("order = %s", got)
	}
	if list[0].Noul == nil || string(list[0].Noul.True) != `"blocked"` || string(list[0].Noul.False) != `"fine"` {
		t.Fatalf("noul criteria = %+v", list[0].Noul)
	}
	if len(list[1].Options) != 2 || list[1].Options[0].Key != "bug" || list[1].Options[1].Description != nil {
		t.Fatalf("choice options = %+v", list[1].Options)
	}
	if len(list[2].Levels) != 3 || string(list[2].Levels[2]) != `"high"` {
		t.Fatalf("score levels = %+v", list[2].Levels)
	}
	if list[3].Type != Box || list[3].Criteria != nil {
		t.Fatalf("box = %+v", list[3])
	}
	if !q.HasBox() || q.Len() != 4 {
		t.Fatalf("HasBox = %t, Len = %d", q.HasBox(), q.Len())
	}
}

func TestParseQuestionsRejects(t *testing.T) {
	for _, tc := range []struct {
		name, doc, want string
	}{
		{"not json", `nope`, "invalid character"},
		{"version missing", `{"questions": {"a": {"type": "noul"}}}`, "version is missing"},
		{"version 2", `{"version": 2, "questions": {"a": {"type": "noul"}}}`, "version 2 is not supported"},
		{"unknown member", `{"version": 1, "questions": {}, "extra": 1}`, `unknown field "extra"`},
		{"questions missing", `{"version": 1}`, "questions is missing"},
		{"questions not object", `{"version": 1, "questions": []}`, "questions must be an object"},
		{"questions empty", `{"version": 1, "questions": {}}`, "at least one question"},
		{"repeated id", `{"version": 1, "questions": {"a": {"type": "noul"}, "a": {"type": "noul"}}}`, `key "a" appears twice`},
		{"empty id", `{"version": 1, "questions": {" ": {"type": "noul"}}}`, "id must not be empty"},
		{"type missing", `{"version": 1, "questions": {"a": {"instructions": "x"}}}`, "type is missing"},
		{"type unknown", `{"version": 1, "questions": {"a": {"type": "freeform"}}}`, `type "freeform" is unknown`},
		{"question unknown member", `{"version": 1, "questions": {"a": {"type": "noul", "criterias": {}}}}`, `unknown field "criterias"`},
		{"noul criteria keys", `{"version": 1, "questions": {"a": {"type": "noul", "criteria": {"yes": "x"}}}}`, "noul criteria must be an object"},
		{"choice without criteria", `{"version": 1, "questions": {"a": {"type": "choice"}}}`, "a choice needs criteria"},
		{"choice criteria array", `{"version": 1, "questions": {"a": {"type": "choice", "criteria": ["x"]}}}`, "choice criteria must be an object"},
		{"choice criteria empty", `{"version": 1, "questions": {"a": {"type": "choice", "criteria": {}}}}`, "at least one option"},
		{"choice empty key", `{"version": 1, "questions": {"a": {"type": "choice", "criteria": {"": "x"}}}}`, "option key must not be empty"},
		{"score without criteria", `{"version": 1, "questions": {"a": {"type": "score"}}}`, "a score needs criteria"},
		{"score criteria object", `{"version": 1, "questions": {"a": {"type": "score", "criteria": {"x": 1}}}}`, "must be an array"},
		{"score criteria empty", `{"version": 1, "questions": {"a": {"type": "score", "criteria": []}}}`, "at least one level"},
		{"box with criteria", `{"version": 1, "questions": {"a": {"type": "box", "criteria": ["x"]}}}`, "takes no criteria"},
		{"trailing data", `{"version": 1, "questions": {"a": {"type": "noul"}}} {}`, "trailing data"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseQuestions([]byte(tc.doc))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
			var decErr *Error
			if !errors.As(err, &decErr) || decErr.Code != CodeInvalidDocument || decErr.ExitCode() != 2 {
				t.Fatalf("err = %#v, want CodeInvalidDocument with exit 2", err)
			}
		})
	}
}

func TestNewQuestionsCopiesItsInput(t *testing.T) {
	list := []Question{{ID: "a", Type: Noul}}
	q := NewQuestions(list...)
	list[0].ID = "changed"
	if q.List()[0].ID != "a" {
		t.Fatalf("NewQuestions aliased its input")
	}
}
