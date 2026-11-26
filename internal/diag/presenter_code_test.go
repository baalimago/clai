package diag_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/baalimago/clai/internal/diag"
	"github.com/baalimago/clai/internal/jsonl"
	"github.com/baalimago/clai/pkg/diagnostic"
)

type codedErr struct{ code string }

func (e codedErr) Error() string     { return "refused" }
func (e codedErr) ErrorCode() string { return e.code }

func TestJSONErrorRecordCarriesTheCode(t *testing.T) {
	out := &destination{}
	presenter := diag.NewJSONPresenter(jsonl.NewEncoder(out), diagnostic.LevelInfo)
	if err := presenter.ReportError(context.Background(), fmt.Errorf("decide: %w", codedErr{code: "invalid_document"})); err != nil {
		t.Fatalf("report: %v", err)
	}
	if err := presenter.ReportError(context.Background(), errors.New("plain")); err != nil {
		t.Fatalf("report: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) != 2 ||
		!strings.HasPrefix(lines[0], `{"type":"error","message":"decide: refused","code":"invalid_document","causes":`) ||
		strings.Contains(lines[1], `"code"`) {
		t.Fatalf("records = %q", lines)
	}
}
