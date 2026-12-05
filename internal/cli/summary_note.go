package cli

import (
	"context"

	"github.com/spf13/cobra"
)

// summaryNoteKey marks a context whose caller wants the closing summary
// line that human output ends with, such as "approved 3 transactions" or
// a list's count and total, while the command prints machine records.
type summaryNoteKey struct{}

// withSummaryNote returns a context in which a command records its summary
// line into note.
func withSummaryNote(ctx context.Context, note *string) context.Context {
	return context.WithValue(ctx, summaryNoteKey{}, note)
}

// noteSummary hands a command's summary line to a caller that asked for it
// through withSummaryNote, whatever the output format. Without one it does
// nothing, so the CLI's own output is unchanged.
func noteSummary(cmd *cobra.Command, summary string) {
	if note, ok := cmd.Context().Value(summaryNoteKey{}).(*string); ok {
		*note = summary
	}
}
