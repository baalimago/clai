// Package decision is the seam of `clai decide`: a questions document goes in,
// typed answers with probabilities come out. It holds the types, the Decider
// interface, the questions document v1, the per-route limits and the router;
// the adapters live in their vendor packages and the production route table
// in decision/route. See architecture/decide.md.
package decision

import (
	"context"
	"encoding/json"
	"fmt"
)

// Decider asks one decision model one questions document.
type Decider interface {
	// Decide sends req and maps the provider's answers onto req.Questions,
	// in document order. A failure before the request left is an *Error
	// whose code exits 2; a transport, HTTP or reply failure exits 1.
	Decide(ctx context.Context, req Request) (Reply, error)
}

// Image is one input image: its bytes and their sniffed MIME type.
type Image struct {
	Data []byte
	MIME string
}

// Request is one decision: the input the questions refer to, and the
// questions. Model is the model as the provider names it.
type Request struct {
	Model     string
	Input     string
	Images    []Image
	Questions Questions
}

// Usage is what the provider counted. CachedInputTokens and CacheWriteTokens
// are part of InputTokens.
type Usage struct {
	InputTokens       int
	OutputTokens      int
	CachedInputTokens int
	CacheWriteTokens  int
}

// Reply is a decision's result. Model is the model that answered, and
// Answers follow the questions document's order. Usage is nil when the
// provider reported none; CostUSD is nil when the model is unpriced.
type Reply struct {
	Model   string
	Answers []Answer
	Usage   *Usage
	CostUSD *float64
}

// AnswerType is the type of one answer: a question's type, or a refusal.
type AnswerType string

const (
	AnswerNoul    AnswerType = "noul"
	AnswerChoice  AnswerType = "choice"
	AnswerScore   AnswerType = "score"
	AnswerBox     AnswerType = "box"
	AnswerRefusal AnswerType = "refusal"
)

// Probability is one outcome's probability: a choice's key, or a score
// level's index.
type Probability struct {
	Key string
	P   float64
}

// LegendEntry names a score level: its index and its criterion as written
// in the questions document.
type LegendEntry struct {
	Key         string
	Description json.RawMessage
}

// Region is a located box, each edge a fraction of the image's height (top,
// bottom) or width (left, right) from the top-left corner.
type Region struct {
	Top    float64 `json:"top"`
	Bottom float64 `json:"bottom"`
	Left   float64 `json:"left"`
	Right  float64 `json:"right"`
}

// Answer is one question's answer. Which fields hold a value depends on
// Type; MarshalJSON writes exactly the reply v1 shape of that type.
type Answer struct {
	ID            string
	Type          AnswerType
	Noul          float64
	Choice        string
	Score         float64
	Box           Region
	Confidence    *float64
	Probabilities []Probability
	Legend        []LegendEntry
	Reason        string
}

func (a Answer) MarshalJSON() ([]byte, error) {
	obj := OrderedObject{{Key: "type", Value: a.Type}}
	switch a.Type {
	case AnswerNoul:
		obj = append(obj, Member{Key: "noul", Value: a.Noul})
	case AnswerChoice:
		obj = append(obj,
			Member{Key: "choice", Value: a.Choice},
			Member{Key: "confidence", Value: a.Confidence},
			Member{Key: "probabilities", Value: probabilityObject(a.Probabilities)})
	case AnswerScore:
		legend := make(OrderedObject, 0, len(a.Legend))
		for _, entry := range a.Legend {
			legend = append(legend, Member{Key: entry.Key, Value: entry.Description})
		}
		obj = append(obj,
			Member{Key: "score", Value: a.Score},
			Member{Key: "confidence", Value: a.Confidence},
			Member{Key: "legend", Value: legend},
			Member{Key: "probabilities", Value: probabilityObject(a.Probabilities)})
	case AnswerBox:
		obj = append(obj,
			Member{Key: "box", Value: a.Box},
			Member{Key: "confidence", Value: a.Confidence})
	case AnswerRefusal:
		if a.Reason != "" {
			obj = append(obj, Member{Key: "reason", Value: a.Reason})
		}
	default:
		return nil, fmt.Errorf("decision: encode answer %q: unknown answer type %q", a.ID, a.Type)
	}
	return obj.MarshalJSON()
}

func probabilityObject(probabilities []Probability) OrderedObject {
	obj := make(OrderedObject, 0, len(probabilities))
	for _, p := range probabilities {
		obj = append(obj, Member{Key: p.Key, Value: p.P})
	}
	return obj
}

// ReplyVersion is the version of the reply document clai writes.
const ReplyVersion = 1

// MarshalJSON writes the reply v1 document: type, version, model, the
// answers keyed by question id in document order, usage and cost_usd, the
// last two null when unknown.
func (r Reply) MarshalJSON() ([]byte, error) {
	answers := make(OrderedObject, 0, len(r.Answers))
	for _, a := range r.Answers {
		answers = append(answers, Member{Key: a.ID, Value: a})
	}
	var usage any
	if r.Usage != nil {
		usage = OrderedObject{
			{Key: "input_tokens", Value: r.Usage.InputTokens},
			{Key: "output_tokens", Value: r.Usage.OutputTokens},
		}
	}
	return OrderedObject{
		{Key: "type", Value: "decision"},
		{Key: "version", Value: ReplyVersion},
		{Key: "model", Value: r.Model},
		{Key: "answers", Value: answers},
		{Key: "usage", Value: usage},
		{Key: "cost_usd", Value: r.CostUSD},
	}.MarshalJSON()
}
