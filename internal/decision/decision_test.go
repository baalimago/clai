package decision

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestReplyMarshalsTheV1Shape(t *testing.T) {
	q := mustParse(t, specExample)
	list := q.List()
	choice, err := ChoiceAnswer(list[1], "bug", new(0.9), map[string]float64{"feature": 0.1, "bug": 0.9})
	if err != nil {
		t.Fatalf("ChoiceAnswer: %v", err)
	}
	score, err := ScoreAnswer(list[2], new(1.9), nil, map[string]float64{"2": 0.9, "1": 0.1})
	if err != nil {
		t.Fatalf("ScoreAnswer: %v", err)
	}
	noul, err := NoulAnswer(list[0], 0.97)
	if err != nil {
		t.Fatalf("NoulAnswer: %v", err)
	}
	box, err := BoxAnswer(list[3], Region{Top: 0.1, Bottom: 0.4, Left: 0.6, Right: 0.9}, nil)
	if err != nil {
		t.Fatalf("BoxAnswer: %v", err)
	}
	reply := Reply{
		Model: "jev-1.14.0",
		Answers: []Answer{
			noul,
			choice,
			score,
			box,
		},
		Usage:   &Usage{InputTokens: 400, OutputTokens: 61, CachedInputTokens: 3},
		CostUSD: new(0.0000168),
	}
	got, err := json.Marshal(reply)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	want := `{"type":"decision","version":1,"model":"jev-1.14.0","answers":{` +
		`"urgent":{"type":"noul","noul":0.97},` +
		`"kind":{"type":"choice","choice":"bug","confidence":0.9,"probabilities":{"bug":0.9,"feature":0.1}},` +
		`"risk":{"type":"score","score":1.9,"confidence":null,"legend":{"0":"low","1":"medium","2":"high"},"probabilities":{"1":0.1,"2":0.9}},` +
		`"where":{"type":"box","box":{"top":0.1,"bottom":0.4,"left":0.6,"right":0.9},"confidence":null}},` +
		`"usage":{"input_tokens":400,"output_tokens":61},"cost_usd":0.0000168}`
	if string(got) != want {
		t.Fatalf("reply =\n%s\nwant\n%s", got, want)
	}
}

func TestReplyUnknownUsageAndCostAreNull(t *testing.T) {
	got, err := json.Marshal(Reply{Model: "m", Answers: []Answer{Refusal(Question{ID: "a"}, ""), Refusal(Question{ID: "b"}, "unsafe")}})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	want := `{"type":"decision","version":1,"model":"m","answers":{"a":{"type":"refusal"},"b":{"type":"refusal","reason":"unsafe"}},"usage":null,"cost_usd":null}`
	if string(got) != want {
		t.Fatalf("reply = %s", got)
	}
}

func TestAnswerOfUnknownTypeFailsToEncode(t *testing.T) {
	if _, err := json.Marshal(Answer{ID: "a", Type: "guess"}); err == nil || !strings.Contains(err.Error(), `unknown answer type "guess"`) {
		t.Fatalf("err = %v", err)
	}
	if _, err := (OrderedObject{{Key: "f", Value: func() {}}}).MarshalJSON(); err == nil {
		t.Fatal("an unencodable member encoded")
	}
}

func TestCodeExitStatus(t *testing.T) {
	for code, want := range map[Code]int{
		CodeInvalidDocument: 2, CodeInvalidInput: 2, CodeUnknownModel: 2, CodeMissingKey: 2,
		CodeUnsupported: 2, CodeConfig: 2, CodeRequestFailed: 1, CodeBadReply: 1,
	} {
		err := Fail(code, errors.New("boom"))
		var decErr *Error
		if !errors.As(err, &decErr) || decErr.ExitCode() != want || decErr.ErrorCode() != string(code) || err.Error() != "boom" {
			t.Fatalf("%s: exit %d, code %q, text %q", code, decErr.ExitCode(), decErr.ErrorCode(), err.Error())
		}
		if errors.Unwrap(err).Error() != "boom" {
			t.Fatalf("%s does not unwrap", code)
		}
	}
}

func TestPriceCostUSD(t *testing.T) {
	usage := &Usage{InputTokens: 1000, OutputTokens: 10, CachedInputTokens: 200, CacheWriteTokens: 100}
	for _, tc := range []struct {
		name  string
		price *Price
		usage *Usage
		want  *float64
	}{
		{name: "no price", usage: usage},
		{name: "all zero is unpriced", price: &Price{}, usage: usage},
		{name: "no usage", price: &Price{InputUSDPerToken: 1e-6}},
		{name: "input only", price: &Price{InputUSDPerToken: 1e-6}, usage: usage, want: new(0.001)},
		{name: "every rate", price: &Price{InputUSDPerToken: 1e-6, InputCachedUSDPerToken: 1e-7, InputCacheWriteUSDPerToken: 2e-6, OutputUSDPerToken: 1e-5}, usage: usage, want: new(700e-6 + 20e-6 + 200e-6 + 100e-6)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.price.CostUSD(tc.usage)
			switch {
			case tc.want == nil && got != nil:
				t.Fatalf("cost = %v, want null", *got)
			case tc.want != nil && (got == nil || *got != *tc.want):
				t.Fatalf("cost = %v, want %v", got, *tc.want)
			}
		})
	}
}
