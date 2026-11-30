package decision

import (
	"context"
	"encoding/json"
	"net/http"
)

// System One is the wire shape TypeSafe defined for Jev (POST /v1/systemone)
// and OpenRouter took over verbatim (POST /api/alpha/decisions): the keyed
// questions as written, the input as `state`, images as `assets`.

type systemOneUsage struct {
	InputTokens        *int `json:"input_tokens"`
	OutputTokens       *int `json:"output_tokens"`
	InputTokensDetails *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_tokens_details"`
}

type systemOneReply struct {
	Model   string                     `json:"model"`
	Answers map[string]json.RawMessage `json:"answers"`
	Usage   *systemOneUsage            `json:"usage"`
}

// SystemOneDecide sends req in the System One shape to post.URL, with
// post.Header, and maps the reply. A route that needs a header for images
// or box questions sets it in post.Header before the call.
func SystemOneDecide(ctx context.Context, post Post, req Request) (Reply, error) {
	state, assets, err := SystemOneState(req.Input, req.Images)
	if err != nil {
		return Reply{}, err
	}
	body := OrderedObject{
		{Key: "model", Value: req.Model},
		{Key: "state", Value: state},
		{Key: "questions", Value: KeyedQuestions(req.Questions, VerbatimCriteria)},
	}
	if len(assets) > 0 {
		body = append(body, Member{Key: "assets", Value: assets})
	}
	post.Body = body
	raw, err := post.Send(ctx)
	if err != nil {
		return Reply{}, err
	}
	var decoded systemOneReply
	if err := DecodeReply(post.Vendor, raw, &decoded); err != nil {
		return Reply{}, err
	}
	answers, err := KeyedAnswers(post.Vendor, decoded.Answers, req.Questions)
	if err != nil {
		return Reply{}, err
	}
	model := decoded.Model
	if model == "" {
		model = req.Model
	}
	return Reply{Model: model, Answers: answers, Usage: decoded.Usage.usage()}, nil
}

func (u *systemOneUsage) usage() *Usage {
	if u == nil || u.InputTokens == nil || u.OutputTokens == nil {
		return nil
	}
	out := &Usage{InputTokens: *u.InputTokens, OutputTokens: *u.OutputTokens}
	if u.InputTokensDetails != nil {
		out.CachedInputTokens = u.InputTokensDetails.CachedTokens
	}
	return out
}

// BearerHeader is the Authorization header of a bearer key.
func BearerHeader(key string) http.Header {
	h := http.Header{}
	h.Set("Authorization", "Bearer "+key)
	return h
}
