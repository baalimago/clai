package openai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/baalimago/clai/internal/decision"
	"github.com/baalimago/clai/internal/diag"
)

// DecisionsURL is the OpenAI Decisions endpoint
// (https://developers.openai.com/api/docs/guides/decisions).
const DecisionsURL = "https://api.openai.com/v1/decisions"

// decisionsPrice is gpt-6-luna short-context input, cached input and 30m cache write; no output billed (https://developers.openai.com/api/docs/pricing).
func decisionsPrice() *decision.Price {
	return &decision.Price{InputUSDPerToken: 0.10 / 1e6, InputCachedUSDPerToken: 0.01 / 1e6, InputCacheWriteUSDPerToken: 0.125 / 1e6}
}

// DecisionRoute is the gpt* route of clai decide (architecture/decide.md).
// An OpenAI image model is not a decision model and is refused before
// sending; any other gpt* model is sent.
func DecisionRoute() decision.Route {
	return decision.Route{
		Family:  "openai",
		Pattern: "gpt*",
		KeyEnv:  "OPENAI_API_KEY",
		Match: func(model string) (string, bool) {
			return model, strings.HasPrefix(model, "gpt")
		},
		NonDecision: IsImageModel,
		Defaults: func(wire string) decision.VendorDefaults {
			return decision.VendorDefaults{File: decision.VendorConfigFile("openai", "decision", wire), URL: DecisionsURL, Price: decisionsPrice()}
		},
		Limits: func(string) decision.Limits { return DecisionLimits() },
		New: func(cfg decision.DeciderConfig) decision.Decider {
			return decider{cfg: cfg}
		},
	}
}

// DecisionLimits is the openai row of the route table, from the Decisions
// guide: 1–400 questions, score 2–10 levels, text instructions on every
// question, no box. Choice counts, names and token bounds are undocumented,
// so the route takes any.
func DecisionLimits() decision.Limits {
	return decision.Limits{
		Route:                "openai",
		MaxQuestions:         400,
		ChoiceMin:            1,
		ScoreMin:             2,
		ScoreMax:             10,
		Box:                  decision.BoxUnsupported,
		ImageMIMEs:           []string{"image/png", "image/jpeg", "image/webp", "image/gif"},
		InstructionsRequired: true,
		TextOnly:             true,
	}
}

type decider struct {
	cfg decision.DeciderConfig
}

type contentPart struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	ImageURL string `json:"image_url,omitempty"`
}

type inputMessage struct {
	Role    string        `json:"role"`
	Content []contentPart `json:"content"`
}

type labeled struct {
	Value       string          `json:"value,omitempty"`
	Label       string          `json:"label,omitempty"`
	Description json.RawMessage `json:"description,omitempty"`
}

type decisionsQuestion struct {
	Name         string          `json:"name"`
	Type         string          `json:"type"`
	Instructions json.RawMessage `json:"instructions"`
	Choices      []labeled       `json:"choices,omitempty"`
	Levels       []labeled       `json:"levels,omitempty"`
}

type outcome struct {
	Value       json.RawMessage `json:"value"`
	Probability float64         `json:"probability"`
}

type decisionsAnswer struct {
	Type          string    `json:"type"`
	Name          string    `json:"name"`
	Probability   *float64  `json:"probability"`
	Choice        *string   `json:"choice"`
	Score         *float64  `json:"score"`
	Confidence    *float64  `json:"confidence"`
	Probabilities []outcome `json:"probabilities"`
	Reason        string    `json:"reason"`
}

type decisionsReply struct {
	Model   string            `json:"model"`
	Answers []decisionsAnswer `json:"answers"`
	Usage   *struct {
		InputTokens        *int `json:"input_tokens"`
		OutputTokens       *int `json:"output_tokens"`
		InputTokensDetails struct {
			CachedTokens     int `json:"cached_tokens"`
			CacheWriteTokens int `json:"cache_write_tokens"`
		} `json:"input_tokens_details"`
	} `json:"usage"`
}

func (d decider) Decide(ctx context.Context, req decision.Request) (decision.Reply, error) {
	questions, err := decisionsQuestions(req.Questions)
	if err != nil {
		return decision.Reply{}, err
	}
	raw, err := decision.Post{
		Vendor:      "openai",
		URL:         d.cfg.URL,
		Header:      decision.BearerHeader(d.cfg.Key),
		Client:      d.cfg.Client,
		DecodeError: decodeError,
		Body: decision.OrderedObject{
			{Key: "model", Value: d.cfg.Model},
			{Key: "input", Value: decisionsInput(req)},
			{Key: "questions", Value: questions},
		},
	}.Send(ctx)
	if err != nil {
		return decision.Reply{}, err
	}
	var decoded decisionsReply
	if err := decision.DecodeReply("openai", raw, &decoded); err != nil {
		return decision.Reply{}, err
	}
	answers, err := decisionsAnswers(decoded.Answers, req.Questions)
	if err != nil {
		return decision.Reply{}, decision.BadReply("openai", err)
	}
	reply := decision.Reply{Model: decoded.Model, Answers: answers}
	if reply.Model == "" {
		reply.Model = d.cfg.Model
	}
	if u := decoded.Usage; u != nil && u.InputTokens != nil {
		reply.Usage = &decision.Usage{
			InputTokens:       *u.InputTokens,
			CachedInputTokens: u.InputTokensDetails.CachedTokens,
			CacheWriteTokens:  u.InputTokensDetails.CacheWriteTokens,
		}
		if u.OutputTokens != nil {
			reply.Usage.OutputTokens = *u.OutputTokens
		}
	}
	return reply, nil
}

// decisionsInput is the text alone, or one user message of the text and an
// input_image data URL per image.
func decisionsInput(req decision.Request) any {
	if len(req.Images) == 0 {
		return req.Input
	}
	parts := make([]contentPart, 0, len(req.Images)+1)
	if req.Input != "" {
		parts = append(parts, contentPart{Type: "input_text", Text: req.Input})
	}
	for _, img := range req.Images {
		parts = append(parts, contentPart{Type: "input_image", ImageURL: "data:" + img.MIME + ";base64," + base64.StdEncoding.EncodeToString(img.Data)})
	}
	return []inputMessage{{Role: "user", Content: parts}}
}

// decisionsQuestions translates the keyed document into the questions array:
// noul becomes predicate, with its criteria appended to the instructions;
// a choice's options become choices; a score's levels become levels
// labelled by index, the level text being the description.
func decisionsQuestions(q decision.Questions) ([]decisionsQuestion, error) {
	out := make([]decisionsQuestion, 0, q.Len())
	for _, question := range q.List() {
		dq := decisionsQuestion{Name: question.ID, Type: string(question.Type), Instructions: question.Instructions}
		switch question.Type {
		case decision.Noul:
			dq.Type = "predicate"
			instructions, err := predicateInstructions(question)
			if err != nil {
				return nil, err
			}
			dq.Instructions = instructions
		case decision.Choice:
			for _, option := range question.Options {
				dq.Choices = append(dq.Choices, labeled{Value: option.Key, Description: option.Description})
			}
		case decision.Score:
			for i, level := range question.Levels {
				dq.Levels = append(dq.Levels, labeled{Label: strconv.Itoa(i), Description: level})
			}
		default:
			return nil, decision.Fail(decision.CodeUnsupported, fmt.Errorf("openai: question %q: %s questions are not supported", question.ID, question.Type))
		}
		out = append(out, dq)
	}
	return out, nil
}

func predicateInstructions(q decision.Question) (json.RawMessage, error) {
	if q.Noul == nil {
		return q.Instructions, nil
	}
	var text string
	if err := json.Unmarshal(q.Instructions, &text); err != nil {
		return nil, decision.Fail(decision.CodeInvalidDocument, diag.Errorf("openai: question %q: instructions must be a string: %w", q.ID, err))
	}
	for _, c := range []struct {
		label string
		raw   json.RawMessage
	}{{"True when", q.Noul.True}, {"False when", q.Noul.False}} {
		var s string
		if c.raw == nil || json.Unmarshal(c.raw, &s) != nil {
			continue
		}
		text += "\n" + c.label + ": " + s
	}
	b, err := json.Marshal(text)
	if err != nil {
		return nil, decision.Fail(decision.CodeInvalidDocument, diag.Errorf("openai: question %q: encode instructions: %w", q.ID, err))
	}
	return b, nil
}

func decisionsAnswers(answers []decisionsAnswer, q decision.Questions) ([]decision.Answer, error) {
	byName := make(map[string]decisionsAnswer, len(answers))
	for _, a := range answers {
		byName[a.Name] = a
	}
	out := make([]decision.Answer, 0, q.Len())
	for _, question := range q.List() {
		a, ok := byName[question.ID]
		if !ok {
			return nil, fmt.Errorf("the reply has no answer to question %q", question.ID)
		}
		answer, err := decisionsAnswerFor(question, a)
		if err != nil {
			return nil, diag.Errorf("answer %q: %w", question.ID, err)
		}
		out = append(out, answer)
	}
	return out, nil
}

func decisionsAnswerFor(q decision.Question, a decisionsAnswer) (decision.Answer, error) {
	switch {
	case a.Type == "refusal":
		return decision.Refusal(q, a.Reason), nil
	case a.Type == "predicate" && q.Type == decision.Noul:
		if a.Probability == nil {
			return decision.Answer{}, fmt.Errorf("probability is missing")
		}
		return decision.NoulAnswer(q, *a.Probability)
	case a.Type == "choice" && q.Type == decision.Choice:
		if a.Choice == nil {
			return decision.Answer{}, fmt.Errorf("choice is missing")
		}
		probabilities, err := outcomeMap(a.Probabilities)
		if err != nil {
			return decision.Answer{}, err
		}
		return decision.ChoiceAnswer(q, *a.Choice, a.Confidence, probabilities)
	case a.Type == "score" && q.Type == decision.Score:
		probabilities, err := outcomeMap(a.Probabilities)
		if err != nil {
			return decision.Answer{}, err
		}
		return decision.ScoreAnswer(q, a.Score, a.Confidence, probabilities)
	}
	return decision.Answer{}, fmt.Errorf("type %q answers a %s question", a.Type, q.Type)
}

// outcomeMap keys each outcome by its value: a choice's string, or a score
// level's index.
func outcomeMap(outcomes []outcome) (map[string]float64, error) {
	out := make(map[string]float64, len(outcomes))
	for _, o := range outcomes {
		var key string
		if err := json.Unmarshal(o.Value, &key); err != nil {
			var index int
			if err := json.Unmarshal(o.Value, &index); err != nil {
				return nil, fmt.Errorf("probability value %s is neither a choice nor a level index", o.Value)
			}
			key = strconv.Itoa(index)
		}
		out[key] = o.Probability
	}
	return out, nil
}
