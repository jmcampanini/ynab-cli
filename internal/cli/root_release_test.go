//go:build !fakeapi

package cli

import (
	"testing"
	"time"
)

func TestReleaseBuildIgnoresFakeAPIVariables(t *testing.T) {
	deps := defaultDependencies()
	deps.lookupEnv = func(name string) string {
		return map[string]string{"YNAB_BASE_URL": "http://127.0.0.1:8080/v1", "YNAB_NOW": "2001-01-01T00:00:00Z"}[name]
	}

	got, err := fakeAPIDependencies(deps)

	if err != nil || got.baseURL != "https://api.ynab.com/v1" {
		t.Errorf("fakeAPIDependencies() = %q, %v; want the production API", got.baseURL, err)
	}
	if time.Since(got.now()) > time.Minute {
		t.Errorf("now() = %v, want the real clock", got.now())
	}
}
