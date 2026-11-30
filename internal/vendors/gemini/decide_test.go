package gemini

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

func TestDecideSendsTheDecisionsShapeAndMapsTheLiveReply(t *testing.T) {
	provider := decisiontest.Serve(t, http.StatusOK, decisiontest.Fixture(t, "decisions-reply.json"))
	d := DecisionRoute().New(decision.DeciderConfig{Model: "gemini-decision-1", Key: "secret", URL: provider.URL + "/v1beta/decisions"})
	reply, err := d.Decide(context.Background(), decision.Request{Input: "The login page returns 500.", Questions: decisiontest.Questions(t, decisiontest.Triage)})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	got := provider.Only(t)
	if got.Path != "/v1beta/decisions" || got.Header.Get("x-goog-api-key") != "secret" || got.Header.Get("Authorization") != "" {
		t.Fatalf("request = %s, key %q", got.Path, got.Header.Get("x-goog-api-key"))
	}
	want := `{"model":"gemini-decision-1","input":"The login page returns 500.","questions":{` +
		`"urgent":{"type":"noul","instructions":"Is this urgent?","criteria":{"true_description":"Customers are blocked now","false_description":"Nobody is blocked"}},` +
		`"kind":{"type":"choice","instructions":"What kind of report is this?","criteria":{"bug":"A defect","feature":"A request for something new"}},` +
		`"risk":{"type":"score","instructions":"How risky is it?","criteria":["low","medium","high"]}}}`
	if got.Body != want {
		t.Fatalf("body =\n%s\nwant\n%s", got.Body, want)
	}
	line, err := json.Marshal(reply)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	wantReply := `{"type":"decision","version":1,"model":"gemini-decision-1","answers":{"urgent":{"type":"noul","noul":0.9727653298065321},` +
		`"kind":{"type":"choice","choice":"bug","confidence":0.995258960330016,"probabilities":{"bug":0.995258960330016,"feature":0.004741039669983836}},` +
		`"risk":{"type":"score","score":1.884872800319,"confidence":0.8912386194048604,"legend":{"0":"low","1":"medium","2":"high"},"probabilities":{"0":0.006365819085866465,"1":0.10239556150927318,"2":0.8912386194048604}}},` +
		`"usage":{"input_tokens":235,"output_tokens":0},"cost_usd":null}`
	if string(line) != wantReply {
		t.Fatalf("reply =\n%s\nwant\n%s", line, wantReply)
	}
}

func TestDecideSendsImageBlocks(t *testing.T) {
	provider := decisiontest.Serve(t, http.StatusOK, `{"answers":{"red":{"type":"noul","noul":0.9,"confidence":0.9}}}`)
	d := DecisionRoute().New(decision.DeciderConfig{Model: "gemini-decision-1", Key: "k", URL: provider.URL})
	q := decisiontest.Questions(t, `{"version":1,"questions":{"red":{"type":"noul","instructions":"Red?","criteria":{"false":"No red"}}}}`)
	reply, err := d.Decide(context.Background(), decision.Request{Input: "A test image.", Images: []decision.Image{{Data: []byte("png"), MIME: "image/png"}}, Questions: q})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	body := provider.Only(t).Body
	if !strings.Contains(body, `"input":[{"type":"text","text":"A test image."},{"type":"image","data":"cG5n","mime_type":"image/png"}]`) ||
		!strings.Contains(body, `"criteria":{"false_description":"No red"}`) {
		t.Fatalf("body = %s", body)
	}
	if reply.Usage != nil {
		t.Fatalf("usage = %+v, want none when the reply has none", reply.Usage)
	}
	noCriteria := decisionCriteria(decision.Question{Type: decision.Noul, Noul: &decision.NoulCriteria{}})
	if noCriteria != nil {
		t.Fatalf("empty noul criteria = %v, want none", noCriteria)
	}
}

func TestDecideSafetyBlockExitsOne(t *testing.T) {
	provider := decisiontest.Serve(t, http.StatusBadRequest, `{"error":{"code":"safety","message":"Request blocked due to safety violations (harmful content). Please modify your input and retry."}}`)
	d := DecisionRoute().New(decision.DeciderConfig{Model: "gemini-decision-1", Key: "k", URL: provider.URL})
	_, err := d.Decide(context.Background(), decision.Request{Input: "x", Questions: decisiontest.Questions(t, decisiontest.Triage)})
	var decErr *decision.Error
	if !errors.As(err, &decErr) || decErr.Code != decision.CodeRequestFailed || !strings.Contains(err.Error(), "safety violations") {
		t.Fatalf("err = %v", err)
	}
}

func TestDecisionRouteTable(t *testing.T) {
	route := DecisionRoute()
	if _, ok := route.Match("gemini-decision-1"); !ok || route.NonDecision("gemini-decision-1") {
		t.Fatal("gemini-decision-1 is not routed as a decision model")
	}
	if !route.NonDecision("gemini-3.8-flash") {
		t.Fatal("gemini-3.8-flash routed as a decision model")
	}
	d := route.Defaults("gemini-decision-1")
	if d.File != "google_decision_gemini-decision-1.json" || d.URL != DecisionsURL || d.Price.InputUSDPerToken != 1e-7 || d.Price.OutputUSDPerToken != 0 {
		t.Fatalf("defaults = %+v", d)
	}
	l := route.Limits("gemini-decision-1")
	for _, tc := range []struct{ doc, want string }{
		{`{"version":1,"questions":{"a":{"type":"score","instructions":"x","criteria":["only"]}}}`, "this route takes 2 to 255"},
		{`{"version":1,"questions":{"a":{"type":"choice","instructions":"x","criteria":{"y":"z"}}}}`, "this route takes 2 to 255"},
		{`{"version":1,"questions":{"a.b":{"type":"noul","instructions":"x"}}}`, "ASCII letters"},
		{`{"version":1,"questions":{"a":{"type":"noul"}}}`, "instructions are required"},
		{`{"version":1,"questions":{"a":{"type":"box","instructions":"x"}}}`, "answers no box questions"},
	} {
		if err := l.Validate(decisiontest.Questions(t, tc.doc), "x", nil); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.doc, err, tc.want)
		}
	}
	if err := l.Validate(decisiontest.Questions(t, decisiontest.Triage), "x", nil); err != nil {
		t.Fatalf("triage: %v", err)
	}
}
