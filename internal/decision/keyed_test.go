package decision

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
)

func rawAnswers(t *testing.T, s string) map[string]json.RawMessage {
	t.Helper()
	var out map[string]json.RawMessage
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		t.Fatalf("answers fixture: %v", err)
	}
	return out
}

func TestKeyedAnswersMapsEveryType(t *testing.T) {
	q := mustParse(t, specExample)
	answers, err := KeyedAnswers("jev", rawAnswers(t, `{
		"where": {"type": "box", "box": {"top": 0.1, "bottom": 0.4, "left": 0.6, "right": 0.9}, "confidence": 0.8},
		"risk": {"type": "score", "confidence": 0.9, "probabilities": {"0": 0.1, "1": 0.2, "2": 0.7}},
		"kind": {"type": "refusal", "reason": "not answerable"},
		"urgent": {"type": "noul", "noul": 0.97}}`), q)
	if err != nil {
		t.Fatalf("KeyedAnswers: %v", err)
	}
	if len(answers) != 4 || answers[0].ID != "urgent" || answers[3].ID != "where" {
		t.Fatalf("answers out of document order: %+v", answers)
	}
	if answers[1].Type != AnswerRefusal || answers[1].Reason != "not answerable" {
		t.Fatalf("refusal = %+v", answers[1])
	}
	// No score in the reply: the mean of the probabilities, Σ i·pᵢ.
	if got := answers[2].Score; got < 1.5999 || got > 1.6001 {
		t.Fatalf("score mean = %v, want 1.6", got)
	}
	if answers[3].Box.Right != 0.9 || answers[3].Confidence == nil || *answers[3].Confidence != 0.8 {
		t.Fatalf("box = %+v", answers[3])
	}
}

func TestKeyedAnswersRejectsUnmappableReplies(t *testing.T) {
	q := mustParse(t, specExample)
	valid := map[string]string{
		"urgent": `{"type":"noul","noul":0.5}`,
		"kind":   `{"type":"choice","choice":"bug"}`,
		"risk":   `{"type":"score","score":1}`,
		"where":  `{"type":"box","box":{"top":0,"bottom":1,"left":0,"right":1}}`,
	}
	for _, tc := range []struct {
		name, id, answer, want string
	}{
		{"missing answer", "urgent", "", `no answer to question "urgent"`},
		{"not an object", "urgent", `[1]`, `answer "urgent"`},
		{"type mismatch", "urgent", `{"type":"choice","choice":"bug"}`, `type "choice" answers a noul question`},
		{"noul missing", "urgent", `{"type":"noul"}`, "noul is missing"},
		{"choice missing", "kind", `{"type":"choice"}`, "choice is missing"},
		{"choice not an option", "kind", `{"type":"choice","choice":"chore"}`, `choice "chore" is not an option`},
		{"unknown probability", "kind", `{"type":"choice","choice":"bug","probabilities":{"chore":1}}`, `probability key "chore"`},
		{"score and probabilities missing", "risk", `{"type":"score"}`, "score is missing and the probabilities do not cover every level"},
		{"partial probabilities, no score", "risk", `{"type":"score","probabilities":{"0":0.5}}`, "do not cover every level"},
		{"noul above 1", "urgent", `{"type":"noul","noul":7.5}`, "noul 7.5 is outside [0, 1]"},
		{"noul below 0", "urgent", `{"type":"noul","noul":-0.1}`, "noul -0.1 is outside [0, 1]"},
		{"negative probability", "risk", `{"type":"score","probabilities":{"0":-3,"1":42,"2":0.1}}`, `probability of "0" -3 is outside [0, 1]`},
		{"choice probability above 1", "kind", `{"type":"choice","choice":"bug","probabilities":{"bug":1.5}}`, `probability of "bug" 1.5 is outside [0, 1]`},
		{"confidence above 1", "kind", `{"type":"choice","choice":"bug","confidence":2}`, "confidence 2 is outside [0, 1]"},
		{"score confidence below 0", "risk", `{"type":"score","score":1,"confidence":-1}`, "confidence -1 is outside [0, 1]"},
		{"score outside the levels", "risk", `{"type":"score","score":7}`, "score 7 is outside [0, 2]"},
		{"box edge above 1", "where", `{"type":"box","box":{"top":0,"bottom":1.2,"left":0,"right":1}}`, "box bottom 1.2 is outside [0, 1]"},
		{"box confidence", "where", `{"type":"box","box":{"top":0,"bottom":1,"left":0,"right":1},"confidence":9}`, "confidence 9 is outside [0, 1]"},
		{"box missing", "where", `{"type":"box"}`, "box is missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parts := []string{}
			for id, answer := range valid {
				if id == tc.id {
					answer = tc.answer
				}
				if answer != "" {
					parts = append(parts, `"`+id+`":`+answer)
				}
			}
			_, err := KeyedAnswers("gemini", rawAnswers(t, "{"+strings.Join(parts, ",")+"}"), q)
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.HasPrefix(err.Error(), "gemini: ") {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
			var decErr *Error
			if !errors.As(err, &decErr) || decErr.Code != CodeBadReply || decErr.ExitCode() != 1 {
				t.Fatalf("err = %#v, want CodeBadReply exiting 1", err)
			}
		})
	}
}

func TestScoreIsTheMeanWhenTheProbabilitiesCoverEveryLevel(t *testing.T) {
	q := mustParse(t, `{"version":1,"questions":{"risk":{"type":"score","criteria":["low","medium","high"]}}}`)
	// The provider rounded its score to 1.0; Σ i·pᵢ of its own probabilities is 0.99.
	answers, err := KeyedAnswers("jev", rawAnswers(t, `{"risk":{"type":"score","score":1.0,"probabilities":{"0":0.33,"1":0.33,"2":0.33}}}`), q)
	if err != nil {
		t.Fatalf("KeyedAnswers: %v", err)
	}
	if got := answers[0].Score; got < 0.9899 || got > 0.9901 {
		t.Fatalf("score = %v, want Σ i·pᵢ = 0.99", got)
	}
	// Probabilities for some levels only: the provider's score stands.
	answers, err = KeyedAnswers("jev", rawAnswers(t, `{"risk":{"type":"score","score":1.84,"probabilities":{"1":0.14,"2":0.85}}}`), q)
	if err != nil || answers[0].Score != 1.84 {
		t.Fatalf("partial probabilities: %+v, %v", answers, err)
	}
	if err := unit("x", math.Inf(1)); err == nil {
		t.Fatal("+Inf passed as a unit value")
	}
	if err := unit("x", math.NaN()); err == nil {
		t.Fatal("NaN passed as a unit value")
	}
}

func TestKeyedQuestionsAndSystemOneState(t *testing.T) {
	q := mustParse(t, specExample)
	got, err := json.Marshal(KeyedQuestions(q, VerbatimCriteria))
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	want := `{"urgent":{"type":"noul","instructions":"Is it urgent?","criteria":{"true":"blocked","false":"fine"}},` +
		`"kind":{"type":"choice","instructions":"Which kind?","criteria":{"bug":"a defect","feature":null}},` +
		`"risk":{"type":"score","instructions":"How risky?","criteria":["low","medium","high"]},` +
		`"where":{"type":"box","instructions":"Where?"}}`
	if string(got) != want {
		t.Fatalf("questions =\n%s\nwant\n%s", got, want)
	}

	state, assets, err := SystemOneState("text", nil)
	if err != nil || state != "text" || assets != nil {
		t.Fatalf("text-only state = %v, %v, %v", state, assets, err)
	}
	state, assets, err = SystemOneState("", []Image{{Data: []byte("png"), MIME: "image/png"}, {Data: []byte("jpg"), MIME: "image/jpeg"}})
	if err != nil {
		t.Fatalf("SystemOneState: %v", err)
	}
	refs, _ := state.([]any)
	if len(refs) != 2 || len(assets) != 2 || refs[0] != assets[0].Key || refs[1] != assets[1].Key {
		t.Fatalf("state %v does not reference assets %v", state, assets)
	}
	if img := assets[1].Value.(SystemOneImage); img.Format != "jpeg" || img.Type != "image" || img.DataBase64 != "anBn" {
		t.Fatalf("asset = %+v", img)
	}
	if _, _, err := SystemOneState("x", []Image{{MIME: "image/gif"}}); err == nil || !strings.Contains(err.Error(), "png and jpeg") {
		t.Fatalf("gif err = %v", err)
	}
}

func TestRouterResolves(t *testing.T) {
	routes := []Route{
		{Family: "jev", Pattern: "jev-*", Match: func(m string) (string, bool) { return m, strings.HasPrefix(m, "jev-") }},
		{
			Family: "gemini", Pattern: "gemini*", Match: func(m string) (string, bool) { return m, strings.HasPrefix(m, "gemini") },
			NonDecision: func(w string) bool { return !strings.Contains(w, "decision") },
		},
	}
	router := NewRouter(routes)
	r, err := router.Resolve("jev-latest")
	if err != nil || r.Route.Family != "jev" || r.Wire != "jev-latest" || r.NotDecisionModel() != nil {
		t.Fatalf("jev = %+v, %v", r, err)
	}
	r, err = router.Resolve("gemini-3.8-flash")
	if err != nil {
		t.Fatalf("gemini resolve: %v", err)
	}
	if err := r.NotDecisionModel(); err == nil || !strings.Contains(err.Error(), "gemini serves it, but not as a decision model") {
		t.Fatalf("non-decision err = %v", err)
	}
	for model, want := range map[string]string{
		"chat:gpt-5": "chat models are not decision models",
		"claude-x":   "unknown vendor family; want jev-* or gemini*",
	} {
		_, err := router.Resolve(model)
		var decErr *Error
		if err == nil || !strings.Contains(err.Error(), want) || !errors.As(err, &decErr) || decErr.Code != CodeUnknownModel {
			t.Fatalf("%s: err = %v, want %q", model, err, want)
		}
	}
	if got := NewRouter(routes[:1]).families(); got != "jev-*" {
		t.Fatalf("one family = %q", got)
	}
}
