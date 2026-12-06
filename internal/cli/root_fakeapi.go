//go:build fakeapi

package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/jmcampanini/ynab-cli/internal/status"
)

// fakeAPIDependencies points a fakeapi build at a fake API: YNAB_BASE_URL
// replaces the API root and YNAB_NOW, in RFC 3339, fixes the clock that
// resolves "current", "today", and "yesterday". The clock is read in UTC,
// as the fake reads its own, so both agree on what today is whatever
// offset YNAB_NOW carries.
func fakeAPIDependencies(deps dependencies) (dependencies, error) {
	if base := deps.lookupEnv("YNAB_BASE_URL"); base != "" {
		deps.baseURL = strings.TrimSuffix(base, "/")
	}
	if text := deps.lookupEnv("YNAB_NOW"); text != "" {
		now, err := time.Parse(time.RFC3339, text)
		if err != nil {
			return deps, status.CommandFailure(fmt.Errorf("invalid YNAB_NOW %q: use RFC 3339 such as 2026-09-15T12:00:00Z", text))
		}
		now = now.UTC()
		deps.now = func() time.Time { return now }
	}
	return deps, nil
}
