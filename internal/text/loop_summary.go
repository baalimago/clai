package text

import (
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/baalimago/clai/internal/diag"
	"github.com/baalimago/clai/internal/models"
)

// LoopEnd classifies how a whole loop run ended.
type LoopEnd uint8

const (
	LoopEndAchieved LoopEnd = iota
	LoopEndBlocked
	LoopEndExhausted
	// LoopEndStopped means the run ended on an error or a cancellation.
	LoopEndStopped
)

func (e LoopEnd) String() string {
	switch e {
	case LoopEndAchieved:
		return "achieved"
	case LoopEndBlocked:
		return "blocked"
	case LoopEndExhausted:
		return "exhausted"
	case LoopEndStopped:
		return "stopped"
	default:
		return "unknown"
	}
}

// LoopSummary is the end-of-run report of a loop: how it ended, what it cost
// and which tools it used, summed over every iteration.
type LoopSummary struct {
	End           LoopEnd
	Iterations    int
	MaxIterations int // 0 means unbounded
	Duration      time.Duration
	// ChatID is the conversation the last iteration saved; empty when it saved
	// none. The loop summary prints no chat row, so this is what a -ro loop
	// names on stderr (reportReplyOnlyChat).
	ChatID string
	RunTally
}

// loopToolsLine renders calls in order, folding consecutive repeats:
// "go ✗ · cat ×2 · apply_patch · go".
func loopToolsLine(calls []RunToolCall) string {
	var parts []string
	for i := 0; i < len(calls); {
		j := i + 1
		for j < len(calls) && calls[j] == calls[i] {
			j++
		}
		part := calls[i].Name
		if calls[i].Failed {
			part += " ✗"
		}
		if n := j - i; n > 1 {
			part += " ×" + strconv.Itoa(n)
		}
		parts = append(parts, part)
		i = j
	}
	return clipRunes(strings.Join(parts, summarySeparator), models.LoopPhaseSummaryRunes)
}

// Lines renders the summary as one title row and indented detail rows.
func (s LoopSummary) Lines() []string {
	return append([]string{"▸ " + s.message()}, s.detailLines()...)
}

func (s LoopSummary) message() string {
	bound := "∞"
	if s.MaxIterations > 0 {
		bound = strconv.Itoa(s.MaxIterations)
	}
	return fmt.Sprintf("loop %v after %d/%s iterations in %v", s.End, s.Iterations, bound, s.Duration.Truncate(time.Second))
}

// facts is the summary as the facts of its JSON diagnostic record;
// max_iterations 0 means unbounded.
func (s LoopSummary) facts() []slog.Attr {
	return append([]slog.Attr{
		slog.String("end", s.End.String()),
		slog.Int("iterations", s.Iterations),
		slog.Int("max_iterations", s.MaxIterations),
	}, s.tallyFacts(s.Duration)...)
}

// ReportLoopSummary prints the end-of-run summary. A terminal session prints
// it below the loop's output; raw, structured and redirected output send it
// to stderr so stdout stays machine-readable.
func (q *Querier[C]) ReportLoopSummary(summary LoopSummary) error {
	settleErr := q.settleRunTally(&summary.RunTally)
	if q.json.active() {
		q.reportSummaryRecord(summary.message(), summary.facts())
		return settleErr
	}
	if err := q.reportSummary(summary.Lines()); err != nil {
		return errors.Join(settleErr, diag.Errorf("print loop summary: %w", err))
	}
	// The loop summary has no chat row, so a -ro loop names the conversation
	// it saved on stderr, as a plain -ro query does. -json carries the id in
	// its chat record, so it returns above.
	return errors.Join(settleErr, q.reportReplyOnlyChat(summary.ChatID))
}
