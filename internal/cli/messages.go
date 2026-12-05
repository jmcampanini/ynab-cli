package cli

import (
	"fmt"
	"strings"
)

// flagMessage is an error whose text names command flags. Its format is a
// literal the code wrote and its values are kept apart, so a caller that
// names arguments rather than flags, such as the MCP server, can rewrite
// the flags in the format and never touch a value: a payee named
// "--costco" stays "--costco".
type flagMessage struct {
	format string
	args   []any
	err    error
}

// flagErrorf is fmt.Errorf for a message that names flags. A flag named
// by a variable goes in as flagName.
func flagErrorf(format string, args ...any) error {
	return &flagMessage{format: format, args: args, err: fmt.Errorf(format, args...)}
}

func (m *flagMessage) Error() string { return m.err.Error() }

func (m *flagMessage) Unwrap() []error { return unwrapAll(m.err) }

// flagName is a flag named by a variable inside a flagMessage; it prints
// as the flag, such as --target-date.
type flagName string

func (f flagName) String() string { return "--" + string(f) }

// commandHint is ynab command lines a message tells the reader to run,
// such as the assigns that reverse a partial month write. It prints them
// joined by " && "; a caller that cannot run commands, such as the MCP
// server, renders each as its own call instead.
type commandHint struct {
	commands [][]string
}

func (h *commandHint) Error() string {
	lines := make([]string, len(h.commands))
	for i, words := range h.commands {
		quoted := make([]string, len(words))
		for j, word := range words {
			quoted[j] = shellQuote(word)
		}
		lines[i] = "ynab " + strings.Join(quoted, " ")
	}
	return strings.Join(lines, " && ")
}

// shellQuote quotes a word for a POSIX shell when it needs it.
func shellQuote(word string) string {
	plain := func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./:=@%+,", r)
	}
	if word != "" && strings.IndexFunc(word, func(r rune) bool { return !plain(r) }) < 0 {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

// unwrapAll returns the errors err wraps, whether one or several.
func unwrapAll(err error) []error {
	// Each layer is looked at on its own, so a type switch, not errors.As.
	switch wrapped := any(err).(type) {
	case interface{ Unwrap() []error }:
		return wrapped.Unwrap()
	case interface{ Unwrap() error }:
		if inner := wrapped.Unwrap(); inner != nil {
			return []error{inner}
		}
	}
	return nil
}

// walkErrors visits err and every error it wraps, outermost first.
func walkErrors(err error, visit func(error)) {
	if err == nil {
		return
	}
	visit(err)
	for _, inner := range unwrapAll(err) {
		walkErrors(inner, visit)
	}
}

// renderMessage is err's text with each flagMessage and commandHint in it
// rendered by the given functions. Each is replaced as the exact text it
// printed, so nothing else in the message, such as a name or a value from
// the API, is rewritten.
func renderMessage(err error, flag func(string) string, commands func(commandHint) string) string {
	text := err.Error()
	walkErrors(err, func(part error) {
		var rendered string
		switch part := any(part).(type) {
		case *flagMessage:
			rendered = part.render(flag)
		case *commandHint:
			rendered = commands(*part)
		default:
			return
		}
		text = strings.Replace(text, part.Error(), rendered, 1)
	})
	return text
}

// render prints the message with each flag in its format, and each
// flagName value, passed through flag.
func (m *flagMessage) render(flag func(string) string) string {
	format := flagMention.ReplaceAllStringFunc(m.format, func(mention string) string {
		return flag(strings.TrimPrefix(mention, "--"))
	})
	args := make([]any, len(m.args))
	for i, arg := range m.args {
		if name, ok := arg.(flagName); ok {
			args[i] = flag(string(name))
			continue
		}
		args[i] = arg
	}
	return fmt.Sprintf(strings.ReplaceAll(format, "%w", "%v"), args...)
}
