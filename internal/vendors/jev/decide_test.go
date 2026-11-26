package jev

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/baalimago/clai/internal/decision"
	"github.com/baalimago/clai/internal/decision/decisiontest"
)

func TestDecideSendsSystemOneAndMapsTheLiveReply(t *testing.T) {
	provider := decisiontest.Serve(t, http.StatusOK, decisiontest.Fixture(t, "systemone-reply.json"))
	route := DecisionRoute()
	d := route.New(decision.DeciderConfig{Model: "jev-latest", Key: "secret", URL: provider.URL + "/v1/systemone"})
	reply, err := d.Decide(context.Background(), decision.Request{Input: "The login page returns 500.", Questions: decisiontest.Questions(t, decisiontest.Triage)})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	got := provider.Only(t)
	if got.Method != http.MethodPost || got.Path != "/v1/systemone" || got.Header.Get("Authorization") != "Bearer secret" {
		t.Fatalf("request = %s %s auth %q", got.Method, got.Path, got.Header.Get("Authorization"))
	}
	if got.Header.Get(imagesHeader) != "" {
		t.Fatalf("a text-only request sent %s", imagesHeader)
	}
	if !strings.HasPrefix(got.Body, `{"model":"jev-latest","state":"The login page returns 500.","questions":{"urgent":{"type":"noul","instructions":"Is this urgent?","criteria":{"true":`) {
		t.Fatalf("body = %s", got.Body)
	}
	line, err := json.Marshal(reply)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	want := `{"type":"decision","version":1,"model":"jev-1.14.0","answers":{"urgent":{"type":"noul","noul":0.97},` +
		`"kind":{"type":"choice","choice":"bug","confidence":1,"probabilities":{"bug":1,"feature":0}},` +
		`"risk":{"type":"score","score":1.99,"confidence":0.98,"legend":{"0":"low","1":"medium","2":"high"},"probabilities":{"0":0,"1":0.01,"2":0.99}}},` +
		`"usage":{"input_tokens":400,"output_tokens":61},"cost_usd":null}`
	if string(line) != want {
		t.Fatalf("reply =\n%s\nwant\n%s", line, want)
	}
}

func TestDecideSendsImagesAsAssetsBehindTheHeader(t *testing.T) {
	provider := decisiontest.Serve(t, http.StatusOK, `{"model":"jev-1.14.0","answers":{"where":{"type":"box","box":{"top":0.1,"bottom":0.4,"left":0.6,"right":0.9},"confidence":0.9}},"usage":{"input_tokens":1031,"output_tokens":36}}`)
	d := DecisionRoute().New(decision.DeciderConfig{Model: "jev-latest", Key: "k", URL: provider.URL})
	q := decisiontest.Questions(t, `{"version":1,"questions":{"where":{"type":"box","instructions":"Where is the red square?"}}}`)
	reply, err := d.Decide(context.Background(), decision.Request{Images: []decision.Image{{Data: []byte("png"), MIME: "image/png"}}, Questions: q})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	got := provider.Only(t)
	if got.Header.Get(imagesHeader) != "true" {
		t.Fatalf("%s = %q, want true", imagesHeader, got.Header.Get(imagesHeader))
	}
	var body struct {
		State  []string                           `json:"state"`
		Assets map[string]decision.SystemOneImage `json:"assets"`
	}
	if err := json.Unmarshal([]byte(got.Body), &body); err != nil {
		t.Fatalf("body %s: %v", got.Body, err)
	}
	if len(body.State) != 1 || body.Assets[body.State[0]].Format != "png" || body.Assets[body.State[0]].DataBase64 != "cG5n" {
		t.Fatalf("state %v, assets %v", body.State, body.Assets)
	}
	if reply.Answers[0].Type != decision.AnswerBox || reply.Answers[0].Box.Left != 0.6 {
		t.Fatalf("answer = %+v", reply.Answers[0])
	}
}

func TestDecideHTTPErrorExitsOne(t *testing.T) {
	provider := decisiontest.Serve(t, http.StatusBadRequest, `{"detail":{"error_type":"api_usage_error","message":"Invalid image dimensions."}}`)
	d := DecisionRoute().New(decision.DeciderConfig{Model: "jev-latest", Key: "k", URL: provider.URL})
	_, err := d.Decide(context.Background(), decision.Request{Input: "x", Questions: decisiontest.Questions(t, decisiontest.Triage)})
	var decErr *decision.Error
	if !errors.As(err, &decErr) || decErr.ExitCode() != 1 || !strings.Contains(err.Error(), "Invalid image dimensions.") {
		t.Fatalf("err = %v", err)
	}
}

func TestDecisionRouteTable(t *testing.T) {
	route := DecisionRoute()
	if wire, ok := route.Match("jev-latest"); !ok || wire != "jev-latest" {
		t.Fatalf("Match(jev-latest) = %q, %t", wire, ok)
	}
	if _, ok := route.Match("gpt-jev"); ok {
		t.Fatal("gpt-jev matched the jev family")
	}
	d := route.Defaults("jev-1.14.0")
	if d.File != "typesafe_jev_jev-1.14.0.json" || d.URL != SystemOneURL || d.Price == nil || d.Price.InputUSDPerToken != 4.2e-8 || d.Price.OutputUSDPerToken != 0 {
		t.Fatalf("defaults = %+v, price %+v", d, d.Price)
	}
	d.Price.InputUSDPerToken = 1
	if Default.Price.InputUSDPerToken != 4.2e-8 {
		t.Fatal("Defaults aliased the vendor default's price")
	}
	l := route.Limits("jev-latest")
	if l.ChoiceMin != 1 || l.ChoiceMax != 255 || l.ScoreMin != 1 || l.ScoreMax != 10 || l.Box != decision.BoxWithImages || l.RequestTokens != 65536 || l.QuestionTokens != 32768 || l.MaxQuestions != 0 {
		t.Fatalf("limits = %+v", l)
	}
	// Jev takes one score level, which OpenAI and Gemini refuse.
	one := decisiontest.Questions(t, `{"version":1,"questions":{"a":{"type":"score","criteria":["only"]}}}`)
	if err := l.Validate(one, "x", nil); err != nil {
		t.Fatalf("one level: %v", err)
	}
}

func TestDefaultSeedsThePrice(t *testing.T) {
	b, err := json.Marshal(Default)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if !strings.Contains(string(b), `"price":{"input_usd_per_token":4.2e-8,"input_cached_usd_per_token":0,"output_usd_per_token":0}`) {
		t.Fatalf("vendor config default = %s", b)
	}
}
