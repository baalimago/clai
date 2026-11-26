package decision

import (
	"errors"
	"strings"
	"testing"
)

func mustParse(t *testing.T, doc string) Questions {
	t.Helper()
	q, err := ParseQuestions([]byte(doc))
	if err != nil {
		t.Fatalf("ParseQuestions: %v", err)
	}
	return q
}

func TestLimitsValidate(t *testing.T) {
	png := []Image{{Data: []byte("x"), MIME: "image/png"}}
	strict := Limits{
		Route: "strict", MaxQuestions: 2, ChoiceMin: 2, ChoiceMax: 3, ScoreMin: 2, ScoreMax: 3,
		Box: BoxUnsupported, ImageMIMEs: []string{"image/png"},
		QuestionKey:          KeyRule{Charset: WordCharset, MaxRunes: 5},
		OptionKey:            KeyRule{MaxRunes: 4, MaxBytes: 6, NoEdgeSpace: true},
		InstructionsRequired: true, TextOnly: true,
	}
	for _, tc := range []struct {
		name   string
		limits Limits
		doc    string
		input  string
		images []Image
		code   Code
		want   string
	}{
		{name: "too many questions", limits: strict, doc: `{"version":1,"questions":{"a":{"type":"noul","instructions":"x"},"b":{"type":"noul","instructions":"x"},"c":{"type":"noul","instructions":"x"}}}`, code: CodeInvalidDocument, want: "3 questions; this route takes at most 2"},
		{name: "id charset", limits: strict, doc: `{"version":1,"questions":{"a b":{"type":"noul","instructions":"x"}}}`, code: CodeInvalidDocument, want: "ASCII letters"},
		{name: "id length", limits: strict, doc: `{"version":1,"questions":{"abcdef":{"type":"noul","instructions":"x"}}}`, code: CodeInvalidDocument, want: "at most 5"},
		{name: "instructions required", limits: strict, doc: `{"version":1,"questions":{"a":{"type":"noul"}}}`, code: CodeInvalidDocument, want: "instructions are required"},
		{name: "instructions text", limits: strict, doc: `{"version":1,"questions":{"a":{"type":"noul","instructions":{"x":1}}}}`, code: CodeInvalidDocument, want: "instructions must be a string"},
		{name: "noul criteria text", limits: strict, doc: `{"version":1,"questions":{"a":{"type":"noul","instructions":"x","criteria":{"true":["y"]}}}}`, code: CodeInvalidDocument, want: "noul criteria must be strings"},
		{name: "too few options", limits: strict, doc: `{"version":1,"questions":{"a":{"type":"choice","instructions":"x","criteria":{"y":"z"}}}}`, code: CodeInvalidDocument, want: "it has 1 option; this route takes 2 to 3"},
		{name: "option runes", limits: strict, doc: `{"version":1,"questions":{"a":{"type":"choice","instructions":"x","criteria":{"yyyyy":"z","w":"v"}}}}`, code: CodeInvalidDocument, want: "at most 4"},
		{name: "option bytes", limits: strict, doc: `{"version":1,"questions":{"a":{"type":"choice","instructions":"x","criteria":{"éééé":"z","w":"v"}}}}`, code: CodeInvalidDocument, want: "bytes"},
		{name: "option edge space", limits: strict, doc: `{"version":1,"questions":{"a":{"type":"choice","instructions":"x","criteria":{" y":"z","w":"v"}}}}`, code: CodeInvalidDocument, want: "leading or trailing space"},
		{name: "option description text", limits: strict, doc: `{"version":1,"questions":{"a":{"type":"choice","instructions":"x","criteria":{"y":{"z":1},"w":"v"}}}}`, code: CodeInvalidDocument, want: "description must be a string"},
		{name: "too many levels", limits: strict, doc: `{"version":1,"questions":{"a":{"type":"score","instructions":"x","criteria":["1","2","3","4"]}}}`, code: CodeInvalidDocument, want: "it has 4 levels; this route takes 2 to 3"},
		{name: "blank level", limits: strict, doc: `{"version":1,"questions":{"a":{"type":"score","instructions":"x","criteria":["1"," "]}}}`, code: CodeInvalidDocument, want: "level 1 must be a non-empty string"},
		{name: "box unsupported", limits: strict, doc: `{"version":1,"questions":{"a":{"type":"box","instructions":"x"}}}`, images: png, code: CodeUnsupported, want: "answers no box questions"},
		{name: "box without image", limits: Limits{Route: "boxy", Box: BoxWithImages}, doc: `{"version":1,"questions":{"a":{"type":"box"}}}`, code: CodeUnsupported, want: "no image was given"},
		{name: "no images", limits: Limits{Route: "text"}, doc: `{"version":1,"questions":{"a":{"type":"noul"}}}`, images: png, code: CodeUnsupported, want: "text takes no images"},
		{name: "image type", limits: strict, doc: `{"version":1,"questions":{"a":{"type":"noul","instructions":"x"}}}`, images: []Image{{MIME: "image/gif"}}, code: CodeUnsupported, want: "image 1 is image/gif"},
		{name: "request tokens", limits: Limits{Route: "small", RequestTokens: 10}, doc: `{"version":1,"questions":{"a":{"type":"noul"}}}`, input: strings.Repeat("x", 200), code: CodeInvalidDocument, want: "at least 25 tokens; this route takes 10"},
		{name: "question tokens", limits: Limits{Route: "small", QuestionTokens: 3}, doc: `{"version":1,"questions":{"a":{"type":"noul","instructions":"` + strings.Repeat("y", 40) + `"}}}`, code: CodeInvalidDocument, want: `question "a": the input and the question take at least 5 tokens`},
		{name: "at least, no maximum", limits: Limits{Route: "open", ScoreMin: 2}, doc: `{"version":1,"questions":{"a":{"type":"score","criteria":["1"]}}}`, code: CodeInvalidDocument, want: "it has 1 level; this route takes at least 2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.limits.Validate(mustParse(t, tc.doc), tc.input, tc.images)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
			var decErr *Error
			if !errors.As(err, &decErr) || decErr.Code != tc.code || decErr.ExitCode() != 2 {
				t.Fatalf("err = %#v, want %s exiting 2", err, tc.code)
			}
		})
	}
}

func TestLimitsValidateAcceptsWithinBounds(t *testing.T) {
	limits := Limits{Route: "jev-like", ChoiceMin: 1, ChoiceMax: 255, ScoreMin: 1, ScoreMax: 10, Box: BoxWithImages, ImageMIMEs: []string{"image/png"}, RequestTokens: 100, QuestionTokens: 50}
	q := mustParse(t, specExample)
	if err := limits.Validate(q, "short input", []Image{{MIME: "image/png"}}); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if got := EstimateTokens(800); got != 100 {
		t.Fatalf("EstimateTokens(800) = %d", got)
	}
}
