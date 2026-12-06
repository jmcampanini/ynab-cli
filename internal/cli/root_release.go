//go:build !fakeapi

package cli

// fakeAPIDependencies returns deps unchanged: only a build with the
// fakeapi tag reads YNAB_BASE_URL and YNAB_NOW.
func fakeAPIDependencies(deps dependencies) (dependencies, error) {
	return deps, nil
}
