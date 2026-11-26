package openai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/baalimago/clai/internal/decision"
	"github.com/baalimago/clai/internal/decision/decisiontest"
	"github.com/baalimago/clai/pkg/claierr"
)

func TestDecideTranslatesToTheArrayDialectAndMapsTheLiveReply(t *testing.T) {
	provider := decisiontest.Serve(t, http.StatusOK, decisiontest.Fixture(t, "decisions-reply.json"))
	d := DecisionRoute().New(decision.DeciderConfig{Model: "gpt-6-luna", Key: "secret", URL: provider.URL + "/v1/decisions"})
	reply, err := d.Decide(context.Background(), decision.Request{Input: "The login page returns 500.", Questions: decisiontest.Questions(t, decisiontest.Triage)})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	got := provider.Only(t)
	if got.Path != "/v1/decisions" || got.Header.Get("Authorization") != "Bearer secret" {
		t.Fatalf("request = %s, auth %q", got.Path, got.Header.Get("Authorization"))
	}
	want := `{"model":"gpt-6-luna","input":"The login page returns 500.","questions":[` +
		`{"name":"urgent","type":"predicate","instructions":"Is this urgent?\nTrue when: Customers are blocked now\nFalse when: Nobody is blocked"},` +
		`{"name":"kind","type":"choice","instructions":"What kind of report is this?","choices":[{"value":"bug","description":"A defect"},{"value":"feature","description":"A request for something new"}]},` +
		`{"name":"risk","type":"score","instructions":"How risky is it?","levels":[{"label":"0","description":"low"},{"label":"1","description":"medium"},{"label":"2","description":"high"}]}]}`
	if got.Body != want {
		t.Fatalf("body =\n%s\nwant\n%s", got.Body, want)
	}
	line, err := json.Marshal(reply)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	wantReply := `{"type":"decision","version":1,"model":"gpt-6-luna","answers":{"urgent":{"type":"noul","noul":1},` +
		`"kind":{"type":"choice","choice":"bug","confidence":1,"probabilities":{"bug":1,"feature":0}},` +
		`"risk":{"type":"score","score":1.95,"confidence":0.93,"legend":{"0":"low","1":"medium","2":"high"},"probabilities":{"0":0,"1":0.05,"2":0.95}}},` +
		`"usage":{"input_tokens":396,"output_tokens":0},"cost_usd":null}`
	if string(line) != wantReply {
		t.Fatalf("reply =\n%s\nwant\n%s", line, wantReply)
	}
}

func TestDecideSendsImagesAsOneUserMessageAndMapsRefusals(t *testing.T) {
	provider := decisiontest.Serve(t, http.StatusOK, `{"answers":[{"type":"refusal","name":"corner"}],"usage":{"input_tokens":417,"input_tokens_details":{"cached_tokens":100,"cache_write_tokens":50}}}`)
	d := DecisionRoute().New(decision.DeciderConfig{Model: "gpt-6-luna", Key: "k", URL: provider.URL})
	q := decisiontest.Questions(t, `{"version":1,"questions":{"corner":{"type":"choice","instructions":"Which corner?","criteria":{"top_left":null,"top_right":"upper right"}}}}`)
	reply, err := d.Decide(context.Background(), decision.Request{Images: []decision.Image{{Data: []byte("png"), MIME: "image/png"}}, Questions: q})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	body := provider.Only(t).Body
	if !strings.Contains(body, `"input":[{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,cG5n"}]}]`) ||
		!strings.Contains(body, `"choices":[{"value":"top_left"},{"value":"top_right","description":"upper right"}]`) {
		t.Fatalf("body = %s", body)
	}
	if reply.Model != "gpt-6-luna" || reply.Answers[0].Type != decision.AnswerRefusal {
		t.Fatalf("reply = %+v", reply)
	}
	if u := reply.Usage; u == nil || *u != (decision.Usage{InputTokens: 417, CachedInputTokens: 100, CacheWriteTokens: 50}) {
		t.Fatalf("usage = %+v", reply.Usage)
	}
}

func TestDecideRejectsUnmappableReplies(t *testing.T) {
	q := decisiontest.Questions(t, decisiontest.Triage)
	for name, body := range map[string]string{
		"missing answer":       `{"answers":[]}`,
		"predicate no value":   `{"answers":[{"type":"predicate","name":"urgent"},{"type":"choice","name":"kind","choice":"bug"},{"type":"score","name":"risk","score":1}]}`,
		"wrong type":           `{"answers":[{"type":"score","name":"urgent","score":1},{"type":"choice","name":"kind","choice":"bug"},{"type":"score","name":"risk","score":1}]}`,
		"choice no value":      `{"answers":[{"type":"predicate","name":"urgent","probability":1},{"type":"choice","name":"kind"},{"type":"score","name":"risk","score":1}]}`,
		"bad outcome value":    `{"answers":[{"type":"predicate","name":"urgent","probability":1},{"type":"choice","name":"kind","choice":"bug","probabilities":[{"value":true,"probability":1}]},{"type":"score","name":"risk","score":1}]}`,
		"bad score outcome":    `{"answers":[{"type":"predicate","name":"urgent","probability":1},{"type":"choice","name":"kind","choice":"bug"},{"type":"score","name":"risk","probabilities":[{"value":[1],"probability":1}]}]}`,
		"unparseable envelope": `[]`,
	} {
		t.Run(name, func(t *testing.T) {
			provider := decisiontest.Serve(t, http.StatusOK, body)
			_, err := DecisionRoute().New(decision.DeciderConfig{Model: "gpt-6-luna", Key: "k", URL: provider.URL}).Decide(context.Background(), decision.Request{Input: "x", Questions: q})
			var decErr *decision.Error
			if !errors.As(err, &decErr) || decErr.Code != decision.CodeBadReply {
				t.Fatalf("err = %v, want CodeBadReply", err)
			}
		})
	}
}

func TestDecideDecodesTheProviderError(t *testing.T) {
	provider := decisiontest.Serve(t, http.StatusTooManyRequests, decisiontest.Fixture(t, "insufficient_quota_429.json"))
	_, err := DecisionRoute().New(decision.DeciderConfig{Model: "gpt-6-luna", Key: "k", URL: provider.URL}).Decide(context.Background(), decision.Request{Input: "x", Questions: decisiontest.Questions(t, decisiontest.Triage)})
	var decErr *decision.Error
	if !errors.As(err, &decErr) || decErr.Code != decision.CodeRequestFailed || !errors.Is(err, claierr.ErrLikelyInsufficientCredits) {
		t.Fatalf("err = %v, want a request failure decoded as insufficient credits", err)
	}
}

func TestDecisionsQuestionsRefusesWhatTheRouteCannotSay(t *testing.T) {
	box := decisiontest.Questions(t, `{"version":1,"questions":{"a":{"type":"box","instructions":"x"}}}`)
	if _, err := decisionsQuestions(box); err == nil || !strings.Contains(err.Error(), "box questions are not supported") {
		t.Fatalf("box err = %v", err)
	}
	notText := decision.NewQuestions(decision.Question{ID: "a", Type: decision.Noul, Instructions: json.RawMessage(`{"x":1}`), Noul: &decision.NoulCriteria{True: json.RawMessage(`"t"`)}})
	if _, err := decisionsQuestions(notText); err == nil || !strings.Contains(err.Error(), "instructions must be a string") {
		t.Fatalf("object instructions err = %v", err)
	}
}

func TestDecisionRouteTable(t *testing.T) {
	route := DecisionRoute()
	if _, ok := route.Match("gpt-6-luna"); !ok || route.NonDecision("gpt-6-luna") {
		t.Fatal("gpt-6-luna is not routed as a decision model")
	}
	if !route.NonDecision("gpt-image-1") {
		t.Fatal("gpt-image-1 routed as a decision model")
	}
	d := route.Defaults("gpt-6-luna")
	if d.File != "openai_decision_gpt-6-luna.json" || d.URL != DecisionsURL || *d.Price != (decision.Price{InputUSDPerToken: 1e-7, InputCachedUSDPerToken: 1e-8, InputCacheWriteUSDPerToken: 1.25e-7}) {
		t.Fatalf("defaults = %+v, price %+v", d, d.Price)
	}
	l := route.Limits("gpt-6-luna")
	if l.MaxQuestions != 400 || l.ScoreMin != 2 || l.ScoreMax != 10 || !l.InstructionsRequired || !l.TextOnly || l.Box != decision.BoxUnsupported {
		t.Fatalf("limits = %+v", l)
	}
	one := decisiontest.Questions(t, `{"version":1,"questions":{"a":{"type":"score","instructions":"x","criteria":["only"]}}}`)
	if err := l.Validate(one, "x", nil); err == nil || !strings.Contains(err.Error(), "2 to 10") {
		t.Fatalf("one level err = %v", err)
	}
}
