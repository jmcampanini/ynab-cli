package cli

import (
	"context"

	"github.com/spf13/cobra"
)

// runNote is what a command reports beyond its records to a caller that
// asks through withRunNote, such as the MCP server: the closing summary
// line human output ends with, and the facts behind it as typed values.
type runNote struct {
	summary string
	details any
	// matched is how many records a listing matched before --limit cut
	// them; nil when the command lists nothing.
	matched *int
}

type runNoteKey struct{}

// withRunNote returns a context in which a command records its summary
// line and details into note.
func withRunNote(ctx context.Context, note *runNote) context.Context {
	return context.WithValue(ctx, runNoteKey{}, note)
}

func noteFor(cmd *cobra.Command) *runNote {
	note, _ := cmd.Context().Value(runNoteKey{}).(*runNote)
	return note
}

// noteSummary hands a command's summary line to a caller that asked for
// it, whatever the output format. Without one it does nothing, so the
// CLI's own output is unchanged.
func noteSummary(cmd *cobra.Command, summary string) {
	if note := noteFor(cmd); note != nil {
		note.summary = summary
	}
}

// noteDetails hands a caller the facts behind a command's summary line as
// a typed value, such as a report's totals or the balances a money move
// changed.
func noteDetails(cmd *cobra.Command, details any) {
	if note := noteFor(cmd); note != nil {
		note.details = details
	}
}

// noteMatched hands a caller the number of records a listing matched
// before --limit cut them.
func noteMatched(cmd *cobra.Command, matched int) {
	if note := noteFor(cmd); note != nil {
		note.matched = &matched
	}
}
