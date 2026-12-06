// fakeynab serves a stateful fake of the YNAB API for tests and
// experiments. See package fakeynab for the endpoints and behavior.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jmcampanini/ynab-cli/internal/fakeynab"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// run serves until ctx ends. It prints the ready line once the listener
// is bound, so a caller can wait for it before sending requests.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("fakeynab", flag.ContinueOnError)
	flags.SetOutput(stderr)
	listen := flags.String("listen", "127.0.0.1:0", "Address to listen on; port 0 picks a free port")
	nowText := flags.String("now", "", "Clock as RFC 3339, such as 2026-09-15T12:00:00Z; default the real clock at start")
	rateLimit := flags.Int("rate-limit", 0, "Requests per token before answering 429; 0 disables")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "fakeynab: unexpected argument %q\n", flags.Arg(0))
		return 2
	}
	var now time.Time
	if *nowText != "" {
		parsed, err := time.Parse(time.RFC3339, *nowText)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "fakeynab: invalid --now %q: use RFC 3339 such as 2026-09-15T12:00:00Z\n", *nowText)
			return 2
		}
		now = parsed
	}

	listener, err := net.Listen("tcp", *listen)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "fakeynab: %v\n", err)
		return 1
	}
	server := &http.Server{
		Handler:           fakeynab.New(fakeynab.Options{Now: now, RateLimit: *rateLimit}),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()

	if _, err := fmt.Fprintf(stdout, "listening on http://%s\n", listener.Addr()); err != nil {
		return 1
	}
	if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		_, _ = fmt.Fprintf(stderr, "fakeynab: %v\n", err)
		return 1
	}
	return 0
}
