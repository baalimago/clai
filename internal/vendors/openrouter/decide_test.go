package openrouter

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

func TestDecideSendsSystemOneAndIgnoresUsageCost(t *testing.T) {
	provider := decisiontest.Serve(t, http.StatusOK, decisiontest.Fixture(t, "decisions-reply.json"))
	route := DecisionRoute()
	wire, ok := route.Match("or:typesafe/jev-1.13")
	if !ok || wire != "typesafe/jev-1.13" {
		t.Fatalf("Match = %q, %t", wire, ok)
	}
	d := route.New(decision.DeciderConfig{Model: wire, Key: "secret", URL: provider.URL + "/api/alpha/decisions"})
	reply, err := d.Decide(context.Background(), decision.Request{Input: "The login page returns 500.", Questions: decisiontest.Questions(t, decisiontest.Triage)})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	got := provider.Only(t)
	if got.Path != "/api/alpha/decisions" || got.Header.Get("Authorization") != "Bearer secret" ||
		!strings.HasPrefix(got.Body, `{"model":"typesafe/jev-1.13","state":"The login page returns 500.","questions":{"urgent":{"type":"noul"`) {
		t.Fatalf("request = %s auth %q body %s", got.Path, got.Header.Get("Authorization"), got.Body)
	}
	line, err := json.Marshal(reply)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	want := `{"type":"decision","version":1,"model":"typesafe/jev-1.13-20260917","answers":{"urgent":{"type":"noul","noul":0.97},"kind":{"type":"refusal"},` +
		`"risk":{"type":"score","score":1.84,"confidence":0.85,"legend":{"0":"low","1":"medium","2":"high"},"probabilities":{"0":0.01,"1":0.14,"2":0.85}}},` +
		`"usage":{"input_tokens":128,"output_tokens":0},"cost_usd":null}`
	if string(line) != want {
		t.Fatalf("reply =\n%s\nwant\n%s", line, want)
	}
	if reply.Usage.CachedInputTokens != 28 {
		t.Fatalf("cached tokens = %d", reply.Usage.CachedInputTokens)
	}
}

func TestDecideAuthFailureExitsOne(t *testing.T) {
	// Measured 2026-11-26 with the account's key.
	provider := decisiontest.Serve(t, http.StatusUnauthorized, `{"error":{"message":"User not found.","code":401}}`)
	_, err := DecisionRoute().New(decision.DeciderConfig{Model: "typesafe/jev-1.14", Key: "k", URL: provider.URL}).Decide(context.Background(), decision.Request{Input: "x", Questions: decisiontest.Questions(t, decisiontest.Triage)})
	var decErr *decision.Error
	if !errors.As(err, &decErr) || decErr.ExitCode() != 1 || !errors.Is(err, claierr.ErrAuthFailed) {
		t.Fatalf("err = %v, want an auth failure exiting 1", err)
	}
}

func TestDecisionRouteTable(t *testing.T) {
	route := DecisionRoute()
	if _, ok := route.Match("or:"); ok {
		t.Fatal("an empty slug matched")
	}
	if _, ok := route.Match("typesafe/jev-1.13"); ok {
		t.Fatal("a slug without or: matched")
	}
	d := route.Defaults("typesafe/jev-1.14")
	if d.File != "openrouter_decision_typesafe_jev-1.14.json" || d.URL != DecisionsURL || d.Price != nil {
		t.Fatalf("defaults = %+v, want no price", d)
	}
	box := decisiontest.Questions(t, `{"version":1,"questions":{"where":{"type":"box","instructions":"x"}}}`)
	png := []decision.Image{{MIME: "image/png"}}
	if err := route.Limits("~typesafe/jev-latest").Validate(box, "", png); err != nil {
		t.Fatalf("box on Jev: %v", err)
	}
	if err := route.Limits("cloudflare/clef-flash").Validate(box, "", png); err == nil || !strings.Contains(err.Error(), "answers no box questions") {
		t.Fatalf("box on Clef err = %v", err)
	}
	long := decisiontest.Questions(t, `{"version":1,"questions":{"`+strings.Repeat("a", 65)+`":{"type":"noul"}}}`)
	if err := route.Limits("liquid/d1.2").Validate(long, "", nil); err == nil || !strings.Contains(err.Error(), "at most 64") {
		t.Fatalf("long key err = %v", err)
	}
}
