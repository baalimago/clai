package decision

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/baalimago/clai/internal/diag"
)

// Charset is the set of characters a key may use.
type Charset int

const (
	// AnyCharset takes any non-empty key.
	AnyCharset Charset = iota
	// WordCharset takes ASCII letters, digits, '_' and '-'.
	WordCharset
)

// KeyRule bounds a question id or a choice option key. A zero bound is no
// bound: the route documents none.
type KeyRule struct {
	Charset  Charset
	MaxRunes int
	MaxBytes int
	// NoEdgeSpace refuses leading or trailing white space and control
	// characters.
	NoEdgeSpace bool
}

// BoxSupport says whether a route answers box questions.
type BoxSupport int

const (
	BoxUnsupported BoxSupport = iota
	// BoxWithImages answers box questions about the request's images.
	BoxWithImages
)

// Limits are one route's documented bounds. A zero maximum is no bound:
// where a provider documents none, the table takes the permissive side.
type Limits struct {
	// Route names the route in every message, such as "jev".
	Route        string
	MaxQuestions int
	ChoiceMin    int
	ChoiceMax    int
	ScoreMin     int
	ScoreMax     int
	Box          BoxSupport
	// ImageMIMEs are the image types the route takes; none takes no image.
	ImageMIMEs  []string
	QuestionKey KeyRule
	OptionKey   KeyRule
	// InstructionsRequired refuses a question without instructions.
	InstructionsRequired bool
	// TextOnly refuses instructions and criteria that are not strings; a
	// choice option's null description is allowed.
	TextOnly bool
	// RequestTokens bounds the input plus every question, QuestionTokens
	// the input plus any one question. Both are checked against a lower
	// bound of the token count (EstimateTokens).
	RequestTokens  int
	QuestionTokens int
}

// BytesPerTokenCeiling is the divisor of EstimateTokens. Text averages
// about four bytes a token, so dividing by eight undercounts: a document the
// check refuses is over the provider's limit, while one near it is left to
// the provider.
const BytesPerTokenCeiling = 8

// EstimateTokens is a lower bound of the tokens n bytes of text take.
func EstimateTokens(n int) int { return n / BytesPerTokenCeiling }

// Validate checks q, the input text and the images against the route's
// limits before anything is sent. A failure is an *Error: CodeUnsupported
// for an image or a box the route cannot take, CodeInvalidDocument for
// everything else.
func (l Limits) Validate(q Questions, input string, images []Image) error {
	if err := l.validateImages(q, images); err != nil {
		return err
	}
	if l.MaxQuestions > 0 && q.Len() > l.MaxQuestions {
		return l.invalid(fmt.Errorf("the document has %d questions; this route takes at most %d", q.Len(), l.MaxQuestions))
	}
	questionBytes := 0
	for _, question := range q.list {
		if err := l.validateQuestion(question); err != nil {
			return l.invalid(diag.Errorf("question %q: %w", question.ID, err))
		}
		size := len(question.Instructions) + len(question.Criteria)
		questionBytes += size
		if l.QuestionTokens > 0 {
			if n := EstimateTokens(len(input) + size); n > l.QuestionTokens {
				return l.invalid(fmt.Errorf("question %q: the input and the question take at least %d tokens; this route takes %d", question.ID, n, l.QuestionTokens))
			}
		}
	}
	if l.RequestTokens > 0 {
		if n := EstimateTokens(len(input) + questionBytes); n > l.RequestTokens {
			return l.invalid(fmt.Errorf("the input and the questions take at least %d tokens; this route takes %d", n, l.RequestTokens))
		}
	}
	return nil
}

func (l Limits) invalid(err error) error {
	return Fail(CodeInvalidDocument, diag.Errorf("questions document for %s: %w", l.Route, err))
}

func (l Limits) validateImages(q Questions, images []Image) error {
	if len(images) > 0 && len(l.ImageMIMEs) == 0 {
		return Fail(CodeUnsupported, fmt.Errorf("%s takes no images, and %d were given with -img or stdin", l.Route, len(images)))
	}
	for i, img := range images {
		if !slices.Contains(l.ImageMIMEs, img.MIME) {
			return Fail(CodeUnsupported, fmt.Errorf("%s takes images of type %s; image %d is %s", l.Route, strings.Join(l.ImageMIMEs, ", "), i+1, img.MIME))
		}
	}
	for _, question := range q.list {
		if question.Type != Box {
			continue
		}
		if l.Box == BoxUnsupported {
			return Fail(CodeUnsupported, fmt.Errorf("%s answers no box questions, and question %q is one", l.Route, question.ID))
		}
		if len(images) == 0 {
			return Fail(CodeUnsupported, fmt.Errorf("box question %q locates something in an image, and no image was given; add one with -img", question.ID))
		}
	}
	return nil
}

func (l Limits) validateQuestion(q Question) error {
	if err := l.QuestionKey.check(q.ID); err != nil {
		return diag.Errorf("id: %w", err)
	}
	if l.InstructionsRequired && q.Instructions == nil {
		return fmt.Errorf("instructions are required on this route")
	}
	if l.TextOnly && q.Instructions != nil && !isString(q.Instructions) {
		return fmt.Errorf("instructions must be a string on this route")
	}
	switch q.Type {
	case Noul:
		if l.TextOnly && q.Noul != nil && (!textOrAbsent(q.Noul.True) || !textOrAbsent(q.Noul.False)) {
			return fmt.Errorf("noul criteria must be strings on this route")
		}
	case Choice:
		if err := bounded("option", len(q.Options), l.ChoiceMin, l.ChoiceMax); err != nil {
			return err
		}
		for _, option := range q.Options {
			if err := l.OptionKey.check(option.Key); err != nil {
				return diag.Errorf("option %q: %w", option.Key, err)
			}
			if l.TextOnly && !textOrAbsent(option.Description) {
				return fmt.Errorf("option %q: the description must be a string on this route", option.Key)
			}
		}
	case Score:
		if err := bounded("level", len(q.Levels), l.ScoreMin, l.ScoreMax); err != nil {
			return err
		}
		for i, level := range q.Levels {
			if l.TextOnly && (!isString(level) || isBlankString(level)) {
				return fmt.Errorf("level %d must be a non-empty string on this route", i)
			}
		}
	}
	return nil
}

func bounded(what string, n, lo, hi int) error {
	noun := what
	if n != 1 {
		noun += "s"
	}
	switch {
	case hi > 0 && (n < lo || n > hi):
		return fmt.Errorf("it has %d %s; this route takes %d to %d", n, noun, lo, hi)
	case n < lo:
		return fmt.Errorf("it has %d %s; this route takes at least %d", n, noun, lo)
	}
	return nil
}

func (r KeyRule) check(key string) error {
	if key == "" {
		return fmt.Errorf("must not be empty")
	}
	if r.MaxRunes > 0 && utf8.RuneCountInString(key) > r.MaxRunes {
		return fmt.Errorf("%q has %d characters; this route takes at most %d", key, utf8.RuneCountInString(key), r.MaxRunes)
	}
	if r.MaxBytes > 0 && len(key) > r.MaxBytes {
		return fmt.Errorf("%q has %d bytes; this route takes at most %d", key, len(key), r.MaxBytes)
	}
	if r.Charset == WordCharset {
		for _, c := range key {
			if !isWordRune(c) {
				return fmt.Errorf("%q holds %q; this route takes ASCII letters, digits, '_' and '-'", key, c)
			}
		}
	}
	if r.NoEdgeSpace {
		first, _ := utf8.DecodeRuneInString(key)
		last, _ := utf8.DecodeLastRuneInString(key)
		if unicode.IsSpace(first) || unicode.IsSpace(last) || strings.IndexFunc(key, unicode.IsControl) >= 0 {
			return fmt.Errorf("%q has a leading or trailing space or a control character, which this route refuses", key)
		}
	}
	return nil
}

func isWordRune(c rune) bool {
	return c == '_' || c == '-' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

func isString(raw json.RawMessage) bool {
	var s string
	return json.Unmarshal(raw, &s) == nil
}

func isBlankString(raw json.RawMessage) bool {
	var s string
	return json.Unmarshal(raw, &s) == nil && strings.TrimSpace(s) == ""
}

func textOrAbsent(raw json.RawMessage) bool {
	return raw == nil || isString(raw)
}
