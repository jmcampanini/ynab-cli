//go:build fakeapi

package cli

import (
	"testing"
	"time"

	"github.com/jmcampanini/ynab-cli/internal/status"
)

func TestFakeAPIBuildReadsBaseURLAndClockFromEnvironment(t *testing.T) {
	deps := defaultDependencies()
	deps.lookupEnv = func(name string) string {
		return map[string]string{"YNAB_BASE_URL": "http://127.0.0.1:8080/v1/", "YNAB_NOW": "2026-09-15T12:00:00-04:00"}[name]
	}

	got, err := fakeAPIDependencies(deps)

	if err != nil {
		t.Fatal(err)
	}
	if got.baseURL != "http://127.0.0.1:8080/v1" {
		t.Errorf("baseURL = %q, want the variable without its trailing slash", got.baseURL)
	}
	if want := time.Date(2026, time.September, 15, 16, 0, 0, 0, time.UTC); !got.now().Equal(want) {
		t.Errorf("now() = %v, want %v", got.now(), want)
	}
}

func TestFakeAPIBuildKeepsDefaultsWithoutVariables(t *testing.T) {
	deps := defaultDependencies()
	deps.lookupEnv = func(string) string { return "" }

	got, err := fakeAPIDependencies(deps)

	if err != nil || got.baseURL != "https://api.ynab.com/v1" {
		t.Errorf("fakeAPIDependencies() = %q, %v; want the production API", got.baseURL, err)
	}
	if time.Since(got.now()) > time.Minute {
		t.Errorf("now() = %v, want the real clock", got.now())
	}
}

func TestFakeAPIBuildRejectsMalformedClock(t *testing.T) {
	deps := defaultDependencies()
	deps.lookupEnv = func(name string) string {
		if name == "YNAB_NOW" {
			return "2026-09-15"
		}
		return ""
	}

	_, err := fakeAPIDependencies(deps)

	if err == nil || status.Code(err) != status.ExitFailure {
		t.Errorf("fakeAPIDependencies() error = %v (exit %d), want exit 1 naming YNAB_NOW", err, status.Code(err))
	}
}
