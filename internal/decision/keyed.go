package decision

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/baalimago/clai/internal/diag"
)

// The keyed dialect is the questions document's own shape, which Jev,
// Gemini and OpenRouter speak: questions keyed by id, answers keyed the same.

// KeyedQuestions encodes the questions as the keyed dialect's map, in
// document order. criteria returns what the route sends as a question's
// criteria; nil leaves the key out.
func KeyedQuestions(q Questions, criteria func(Question) any) OrderedObject {
	out := make(OrderedObject, 0, q.Len())
	for _, question := range q.list {
		obj := OrderedObject{{Key: "type", Value: question.Type}}
		if question.Instructions != nil {
			obj = append(obj, Member{Key: "instructions", Value: question.Instructions})
		}
		if c := criteria(question); c != nil {
			obj = append(obj, Member{Key: "criteria", Value: c})
		}
		out = append(out, Member{Key: question.ID, Value: obj})
	}
	return out
}

// VerbatimCriteria sends a question's criteria as written.
func VerbatimCriteria(q Question) any {
	if q.Criteria == nil {
		return nil
	}
	return q.Criteria
}

// SystemOneImage is one image asset of the System One request shape (Jev,
// and OpenRouter, which took it over).
type SystemOneImage struct {
	Type       string `json:"type"`
	Format     string `json:"format"`
	DataBase64 string `json:"data_base64"`
}

// SystemOneState is the System One form of the input: with no image the text
// is the state; with images the state is an array of the text and one
// reference per image, and each reference keys its asset.
func SystemOneState(text string, images []Image) (state any, assets OrderedObject, err error) {
	if len(images) == 0 {
		return text, nil, nil
	}
	parts := make([]any, 0, len(images)+1)
	if text != "" {
		parts = append(parts, text)
	}
	for i, img := range images {
		format, ok := strings.CutPrefix(img.MIME, "image/")
		if !ok || (format != "png" && format != "jpeg") {
			return nil, nil, Fail(CodeUnsupported, fmt.Errorf("image %d is %s; System One takes png and jpeg", i+1, img.MIME))
		}
		sum := sha256.Sum256(img.Data)
		ref := fmt.Sprintf("clai-image-%d-%s", i+1, hex.EncodeToString(sum[:6]))
		parts = append(parts, ref)
		assets = append(assets, Member{Key: ref, Value: SystemOneImage{Type: "image", Format: format, DataBase64: base64.StdEncoding.EncodeToString(img.Data)}})
	}
	return parts, assets, nil
}

// HasBox reports whether a question of q is a box question.
func (q Questions) HasBox() bool {
	return slices.ContainsFunc(q.list, func(question Question) bool { return question.Type == Box })
}

type keyedAnswer struct {
	Type          AnswerType         `json:"type"`
	Noul          *float64           `json:"noul"`
	Choice        *string            `json:"choice"`
	Score         *float64           `json:"score"`
	Box           *Region            `json:"box"`
	Confidence    *float64           `json:"confidence"`
	Probabilities map[string]float64 `json:"probabilities"`
	Reason        string             `json:"reason"`
}

// KeyedAnswers maps a keyed-dialect answers object onto q, in document
// order. A missing answer, an answer of another type than its question (a
// refusal aside) and an answer missing its value fail with CodeBadReply.
func KeyedAnswers(vendor string, answers map[string]json.RawMessage, q Questions) ([]Answer, error) {
	out := make([]Answer, 0, q.Len())
	for _, question := range q.list {
		raw, ok := answers[question.ID]
		if !ok {
			return nil, BadReply(vendor, fmt.Errorf("the reply has no answer to question %q", question.ID))
		}
		var a keyedAnswer
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, BadReply(vendor, diag.Errorf("answer %q: %w", question.ID, err))
		}
		answer, err := keyedAnswerFor(question, a)
		if err != nil {
			return nil, BadReply(vendor, diag.Errorf("answer %q: %w", question.ID, err))
		}
		out = append(out, answer)
	}
	return out, nil
}

func keyedAnswerFor(q Question, a keyedAnswer) (Answer, error) {
	if a.Type == AnswerRefusal {
		return Refusal(q, a.Reason), nil
	}
	if string(a.Type) != string(q.Type) {
		return Answer{}, fmt.Errorf("type %q answers a %s question", a.Type, q.Type)
	}
	switch q.Type {
	case Noul:
		if a.Noul == nil {
			return Answer{}, errors.New("noul is missing")
		}
		return NoulAnswer(q, *a.Noul)
	case Choice:
		if a.Choice == nil {
			return Answer{}, errors.New("choice is missing")
		}
		return ChoiceAnswer(q, *a.Choice, a.Confidence, a.Probabilities)
	case Score:
		return ScoreAnswer(q, a.Score, a.Confidence, a.Probabilities)
	default:
		if a.Box == nil {
			return Answer{}, errors.New("box is missing")
		}
		return BoxAnswer(q, *a.Box, a.Confidence)
	}
}

// unit refuses a value that is not a finite number in [0, 1]: a
// probability, a confidence or a box edge.
func unit(name string, v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1 {
		return fmt.Errorf("%s %v is outside [0, 1]", name, v)
	}
	return nil
}

func confidenceIn(confidence *float64) error {
	if confidence == nil {
		return nil
	}
	return unit("confidence", *confidence)
}

// NoulAnswer is a noul answer: the probability of yes, which must lie in
// [0, 1].
func NoulAnswer(q Question, p float64) (Answer, error) {
	if err := unit("noul", p); err != nil {
		return Answer{}, err
	}
	return Answer{ID: q.ID, Type: AnswerNoul, Noul: p}, nil
}

// Refusal is a provider's refusal to answer q, with its reason when given.
func Refusal(q Question, reason string) Answer {
	return Answer{ID: q.ID, Type: AnswerRefusal, Reason: reason}
}

// BoxAnswer is a box answer; every edge and the confidence lie in [0, 1].
func BoxAnswer(q Question, box Region, confidence *float64) (Answer, error) {
	for _, edge := range []struct {
		name string
		v    float64
	}{{"box top", box.Top}, {"box bottom", box.Bottom}, {"box left", box.Left}, {"box right", box.Right}} {
		if err := unit(edge.name, edge.v); err != nil {
			return Answer{}, err
		}
	}
	if err := confidenceIn(confidence); err != nil {
		return Answer{}, err
	}
	return Answer{ID: q.ID, Type: AnswerBox, Box: box, Confidence: confidence}, nil
}

// ChoiceAnswer is a choice answer whose probabilities follow the options'
// order. A choice or a probability key that is not an option fails, and so
// does a probability or confidence outside [0, 1].
func ChoiceAnswer(q Question, choice string, confidence *float64, probabilities map[string]float64) (Answer, error) {
	keys := make([]string, 0, len(q.Options))
	for _, option := range q.Options {
		keys = append(keys, option.Key)
	}
	if !slices.Contains(keys, choice) {
		return Answer{}, fmt.Errorf("choice %q is not an option", choice)
	}
	ordered, err := orderedProbabilities(keys, probabilities)
	if err != nil {
		return Answer{}, err
	}
	if err := confidenceIn(confidence); err != nil {
		return Answer{}, err
	}
	return Answer{ID: q.ID, Type: AnswerChoice, Choice: choice, Confidence: confidence, Probabilities: ordered}, nil
}

// ScoreAnswer is a score answer keyed by level index. When the
// probabilities cover every level, the score is their Σ i·pᵢ, whatever the
// provider rounded; otherwise it is the provider's score, which must lie
// between the first and the last level. With neither it fails. The legend is
// the document's levels.
func ScoreAnswer(q Question, score, confidence *float64, probabilities map[string]float64) (Answer, error) {
	keys := make([]string, len(q.Levels))
	legend := make([]LegendEntry, len(q.Levels))
	for i, level := range q.Levels {
		keys[i] = strconv.Itoa(i)
		legend[i] = LegendEntry{Key: keys[i], Description: level}
	}
	ordered, err := orderedProbabilities(keys, probabilities)
	if err != nil {
		return Answer{}, err
	}
	if err := confidenceIn(confidence); err != nil {
		return Answer{}, err
	}
	var value float64
	switch {
	case len(ordered) == len(keys):
		for i, p := range ordered {
			value += float64(i) * p.P
		}
		// Float noise below 1e-12 is not part of the mean.
		value = math.Round(value*1e12) / 1e12
	case score != nil:
		value = *score
		top := float64(len(keys) - 1)
		if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > top {
			return Answer{}, fmt.Errorf("score %v is outside [0, %v]", value, top)
		}
	default:
		return Answer{}, errors.New("score is missing and the probabilities do not cover every level")
	}
	return Answer{ID: q.ID, Type: AnswerScore, Score: value, Confidence: confidence, Legend: legend, Probabilities: ordered}, nil
}

func orderedProbabilities(keys []string, probabilities map[string]float64) ([]Probability, error) {
	for key := range probabilities {
		if !slices.Contains(keys, key) {
			return nil, fmt.Errorf("probability key %q is not an outcome of the question", key)
		}
	}
	out := make([]Probability, 0, len(probabilities))
	for _, key := range keys {
		if p, ok := probabilities[key]; ok {
			if err := unit("probability of "+strconv.Quote(key), p); err != nil {
				return nil, err
			}
			out = append(out, Probability{Key: key, P: p})
		}
	}
	return out, nil
}
