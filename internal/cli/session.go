package cli

import (
	"context"
	"fmt"

	"github.com/jmcampanini/ynab-cli/internal/config"
	"github.com/jmcampanini/ynab-cli/internal/selection"
	"github.com/jmcampanini/ynab-cli/internal/ynab"
	"github.com/spf13/cobra"
)

// plan resolves the configured plan, reusing the one deps.plan holds when
// the configuration names it by ID.
func (a *app) plan(ctx context.Context, client *ynab.Client, cfg config.Config) (ynab.Plan, error) {
	if fixed := a.deps.plan; fixed != nil && cfg.Plan == fixed.ID {
		return *fixed, nil
	}
	return selection.Plan(ctx, client, cfg)
}

// connect loads the configuration and returns a client for its token.
func (a *app) connect(cmd *cobra.Command) (config.Loaded, *ynab.Client, error) {
	path, err := configPath(cmd)
	if err != nil {
		return config.Loaded{}, nil, err
	}
	loaded, err := config.Load(path, cmd.Root().PersistentFlags())
	if err != nil {
		return config.Loaded{}, nil, err
	}
	if loaded.Config.Token == "" {
		return config.Loaded{}, nil, fmt.Errorf("no token configured: set token in %s or %s", loaded.Path, config.TokenEnv)
	}

	client := &ynab.Client{BaseURL: a.deps.baseURL, Token: loaded.Config.Token, UserAgent: "ynab-cli/" + Version}
	return loaded, client, nil
}
