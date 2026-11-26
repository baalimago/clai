package gemini

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/baalimago/clai/internal/decision"
)

// DecisionsURL is the Gemini Decisions endpoint
// (https://aistudio.google.com/docs/decisions-api).
const DecisionsURL = "https://generativelanguage.googleapis.com/v1beta/decisions"

// DecisionPricePerInputToken is $0.10 per million input tokens, no output tokens (https://aistudio.google.com/docs/pricing#gemini-decision).
const DecisionPricePerInputToken = 0.10 / 1e6

// DecisionRoute is the gemini* route of clai decide (architecture/decide.md).
// A gemini model whose name lacks "decision" is a chat, image or audio
// model, which the route refuses before sending.
func DecisionRoute() decision.Route {
	return decision.Route{
		Family:  "gemini",
		Pattern: "gemini*",
		KeyEnv:  "GEMINI_API_KEY",
		Match: func(model string) (string, bool) {
			return model, strings.HasPrefix(model, "gemini")
		},
		NonDecision: func(wire string) bool { return !strings.Contains(wire, "decision") },
		Defaults: func(wire string) decision.VendorDefaults {
			return decision.VendorDefaults{
				File:  decision.VendorConfigFile("google", "decision", wire),
				URL:   DecisionsURL,
				Price: &decision.Price{InputUSDPerToken: DecisionPricePerInputToken},
			}
		},
		Limits: func(string) decision.Limits { return DecisionLimits() },
		New: func(cfg decision.DeciderConfig) decision.Decider {
			return decider{cfg: cfg}
		},
	}
}

// DecisionLimits is the gemini row of the route table, from the Decisions
// API reference: 1–1,000 questions, choice 2–255, score 2–255 string levels,
// ids of 1–64 [A-Za-z0-9_-], option keys of 1–128 characters (512 bytes)
// with no edge space, text-only instructions, a 262,144-token context, no box.
func DecisionLimits() decision.Limits {
	return decision.Limits{
		Route:                "gemini",
		MaxQuestions:         1000,
		ChoiceMin:            2,
		ChoiceMax:            255,
		ScoreMin:             2,
		ScoreMax:             255,
		Box:                  decision.BoxUnsupported,
		ImageMIMEs:           []string{"image/png", "image/jpeg", "image/webp"},
		QuestionKey:          decision.KeyRule{Charset: decision.WordCharset, MaxRunes: 64},
		OptionKey:            decision.KeyRule{MaxRunes: 128, MaxBytes: 512, NoEdgeSpace: true},
		InstructionsRequired: true,
		TextOnly:             true,
		RequestTokens:        262144,
	}
}

type decider struct {
	cfg decision.DeciderConfig
}

type inputBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MIMEType string `json:"mime_type,omitempty"`
}

type decisionsUsage struct {
	TotalInputTokens  *int `json:"total_input_tokens"`
	TotalOutputTokens *int `json:"total_output_tokens"`
}

type decisionsReply struct {
	Answers map[string]json.RawMessage `json:"answers"`
	Usage   *decisionsUsage            `json:"usage"`
}

func (d decider) Decide(ctx context.Context, req decision.Request) (decision.Reply, error) {
	header := http.Header{}
	header.Set("x-goog-api-key", d.cfg.Key)
	raw, err := decision.Post{
		Vendor: "gemini",
		URL:    d.cfg.URL,
		Header: header,
		Client: d.cfg.Client,
		Body: decision.OrderedObject{
			{Key: "model", Value: d.cfg.Model},
			{Key: "input", Value: decisionInput(req)},
			{Key: "questions", Value: decision.KeyedQuestions(req.Questions, decisionCriteria)},
		},
	}.Send(ctx)
	if err != nil {
		return decision.Reply{}, err
	}
	var decoded decisionsReply
	if err := decision.DecodeReply("gemini", raw, &decoded); err != nil {
		return decision.Reply{}, err
	}
	answers, err := decision.KeyedAnswers("gemini", decoded.Answers, req.Questions)
	if err != nil {
		return decision.Reply{}, err
	}
	reply := decision.Reply{Model: d.cfg.Model, Answers: answers}
	if u := decoded.Usage; u != nil && u.TotalInputTokens != nil && u.TotalOutputTokens != nil {
		reply.Usage = &decision.Usage{InputTokens: *u.TotalInputTokens, OutputTokens: *u.TotalOutputTokens}
	}
	return reply, nil
}

// decisionInput is the text alone, or a text block and an image block per
// image.
func decisionInput(req decision.Request) any {
	if len(req.Images) == 0 {
		return req.Input
	}
	blocks := make([]inputBlock, 0, len(req.Images)+1)
	if req.Input != "" {
		blocks = append(blocks, inputBlock{Type: "text", Text: req.Input})
	}
	for _, img := range req.Images {
		blocks = append(blocks, inputBlock{Type: "image", Data: base64.StdEncoding.EncodeToString(img.Data), MIMEType: img.MIME})
	}
	return blocks
}

// decisionCriteria renames a noul question's "true" and "false" to Gemini's
// true_description and false_description; it refuses "true" (measured
// 2026-11-26: 400 "Unknown parameter 'true' at 'questions.<id>.criteria'").
func decisionCriteria(q decision.Question) any {
	if q.Type != decision.Noul {
		return decision.VerbatimCriteria(q)
	}
	if q.Noul == nil {
		return nil
	}
	var out decision.OrderedObject
	if q.Noul.True != nil {
		out = append(out, decision.Member{Key: "true_description", Value: q.Noul.True})
	}
	if q.Noul.False != nil {
		out = append(out, decision.Member{Key: "false_description", Value: q.Noul.False})
	}
	if out == nil {
		return nil
	}
	return out
}
