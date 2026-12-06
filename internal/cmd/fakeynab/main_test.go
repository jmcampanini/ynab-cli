package main

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

func TestRunPrintsOneReadyLineThenServesUntilCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	reader, writer := io.Pipe()
	done := make(chan int)
	go func() {
		done <- run(ctx, []string{"--listen", "127.0.0.1:0", "--now", "2026-09-15T12:00:00Z"}, writer, io.Discard)
		_ = writer.Close()
	}()

	line, err := bufio.NewReader(reader).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^listening on http://127\.0\.0\.1:[1-9][0-9]*\n$`).MatchString(line) {
		t.Fatalf("ready line = %q", line)
	}
	response, err := http.Get(strings.TrimSpace(strings.TrimPrefix(line, "listening on ")) + "/_fake/health")
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Errorf("health = %d, want 200", response.StatusCode)
	}

	cancel()
	if code := <-done; code != 0 {
		t.Errorf("run() = %d after cancel, want 0", code)
	}
}

func TestRunRejectsAMalformedClock(t *testing.T) {
	var stderr strings.Builder
	code := run(t.Context(), []string{"--now", "2026-09-15"}, io.Discard, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "--now") {
		t.Errorf("run() = %d, %q; want 2 naming --now", code, stderr.String())
	}
}
