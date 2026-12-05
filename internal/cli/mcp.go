package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jmcampanini/ynab-cli/internal/config"
	"github.com/jmcampanini/ynab-cli/internal/selection"
	"github.com/jmcampanini/ynab-cli/internal/ynab"
	"github.com/spf13/cobra"
)

func newMCP(a *app) *cobra.Command {
	var listen string
	var piConfig bool
	command := &cobra.Command{
		Use: "mcp", Short: "Serve the plan to agents as MCP tools over HTTP",
		Long: `Serve the configured plan to AI agents as Model Context Protocol (MCP)
tools. Each tool runs the command it is named for, in process, and
returns that command's records, so transactions_list behaves as 'ynab
transactions list' does. The tools, with what each does to the plan:

` + mcpToolList() + `

The server speaks Streamable HTTP at the path /mcp on --listen, which
defaults to the loopback address below. It is stateless: each POST
carries one request, there are no sessions, and GET answers 405. It
serves MCP 2026-07-28 and, through the initialize handshake, the earlier
revisions back to 2024-11-05. There is no authentication: anyone who can
reach the address can read and change the plan, so keep it on loopback.
A request whose Origin header names a host other than localhost or a
loopback address is refused with 403, so a web page cannot reach the
server through DNS rebinding.

At start the server loads the configuration and resolves the plan with
one request to the plans endpoint; a missing token or plan, or a plan
that matches nothing, fails with exit status 1 before it listens. Every
tool then works on that plan, takes no plan argument, and makes the
requests its command's help lists apart from the plans endpoint. Writes are
always on: allow_writes, YNAB_ALLOW_WRITES, and --allow-writes are
ignored. Every write tool takes dry_run to preview, and every tool
carries MCP annotations (readOnlyHint, destructiveHint, idempotentHint,
openWorldHint) so a client can disable or confirm the writes.

A tool returns its records with the command's summary line, the numbers
behind it where the command reports them, and any warnings it wrote to
stderr. A collection tool returns at most ` + fmt.Sprint(config.DefaultMCPRecordLimit) + ` records unless the call
sets limit or all, with how many matched and the offset of the next
page; limit 0 returns only the counts. A result's text copy stays under
` + fmt.Sprint(mcpTextBudget) + ` bytes: past that it keeps the records that fit and names how to
reach the rest, while the structured result keeps every record. A failed
call returns an error result naming its category. The server
instructions describe these conventions, and each tool's output schema
describes its record fields from 'ynab help output-formats'.

Brief records: unless a call sets full, the listing tools below leave
out the fields listed beside them, which are IDs beside names a record
already gives, a transaction's import details, and a category target's
schedule and progress details. With full, a call gets each record whole,
as the command prints it; the get tools always return every field.

` + mcpBriefList() + `

A tool returns what its command prints, makes the same requests, and
leaves the plan in the same state, apart from four differences. It skips
the plan lookup, as described above. Listing tools return brief records
unless the call sets full. An error message names the tool's arguments
instead of flags, and tool calls instead of ynab command lines. The input
schema refuses some arguments before the command runs, such as a value
of the wrong type, out of range, or not among the choices, with its own
message; the command refuses the same input with its message, except a
limit above ` + fmt.Sprint(maxCount) + `, which the command takes. A collection tool's limit
defaults to ` + fmt.Sprint(config.DefaultMCPRecordLimit) + ` and the command's to ` + fmt.Sprint(config.DefaultRecordLimit) + `, so a call that leaves limit out
matches the command with --limit ` + fmt.Sprint(config.DefaultMCPRecordLimit) + `.

Once listening, the server writes "serving plan NAME on URL" to stderr,
then one line per tool call: the tool, the protocol revision, ok or the
error category, and the duration. It runs until interrupted, then lets
calls in flight finish for up to ` + fmt.Sprint(mcpShutdownGrace) + `, one request's timeout and a
margin, logs each call it had to cut, and exits 0.

Tool exposure: declaring all ` + fmt.Sprint(len(mcpExposedPaths())) + ` tools to a model sends their
schemas with every request, which costs more than most sessions use.
Let the agent find tools when it needs them, through pi's codemode or
deferred exposure or another client's tool search, and declare directly
only ` + strings.Join(mcpDirectTools, ", ") + `, which most
sessions start with. --pi-config prints, without connecting, a pi
mcp.json that does this for the --listen address and hides every tool
that writes, for an agent that should only read; delete its hidden
entries to allow writes. Run 'pi mcp list' to check it. No read tool and
nothing in the server instructions names a tool that writes, so hiding
them leaves no reference to a missing tool.

` + configHelp,
		Example: `  ynab mcp
  ynab mcp --listen 127.0.0.1:9000 --plan Household
  ynab mcp --pi-config`,
		Args: cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, _ []string) error {
			if listen == "" {
				return errors.New("--listen needs an address such as 127.0.0.1:8765")
			}
			if piConfig {
				text, err := mcpPiConfig(listen)
				if err != nil {
					return err
				}
				_, err = cmd.OutOrStdout().Write(text)
				return err
			}
			loaded, client, err := a.connect(cmd)
			if err != nil {
				return err
			}
			plan, err := selection.Plan(cmd.Context(), client, loaded.Config)
			if err != nil {
				return err
			}
			path, err := configPath(cmd)
			if err != nil {
				return err
			}
			server, calls, err := newMCPServer(a.deps, plan, path, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			listener, err := net.Listen("tcp", listen)
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "serving plan %q on http://%s%s\n", plan.Name, listener.Addr(), mcpEndpoint)
			httpServer := &http.Server{
				Handler:           mcpHandler(server),
				ReadHeaderTimeout: 10 * time.Second,
				ReadTimeout:       30 * time.Second,
				IdleTimeout:       2 * time.Minute,
			}
			return serve(cmd.Context(), httpServer, listener, mcpShutdownGrace, calls.cut)
		}),
	}
	command.Flags().StringVar(&listen, "listen", "", "Address to listen on, host:port")
	useCommandDefault(command.Flags().Lookup("listen"))
	// The server ignores --allow-writes, so its help does not offer it.
	command.SetHelpFunc(func(c *cobra.Command, args []string) {
		if flag := c.Root().PersistentFlags().Lookup("allow-writes"); flag != nil {
			hidden := flag.Hidden
			flag.Hidden = true
			defer func() { flag.Hidden = hidden }()
		}
		c.Parent().HelpFunc()(c, args)
	})
	command.Flags().BoolVar(&piConfig, "pi-config", false, "Print a pi mcp.json for the server that hides write tools")
	return command
}

// mcpShutdownGrace is how long a shutdown lets calls in flight finish:
// one API request's timeout and a little more, since a call that is past
// it is waiting on a request that will fail anyway.
const mcpShutdownGrace = ynab.RequestTimeout + 5*time.Second

// serve runs the HTTP server until the context ends, then shuts it down,
// letting calls in flight finish for up to grace before closing every
// connection; cut is told first which calls it is about to stop.
func serve(ctx context.Context, server *http.Server, listener net.Listener, grace time.Duration, cut func()) error {
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), grace)
		defer cancel()
		if err := server.Shutdown(shutdown); !errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		cut()
		return server.Close()
	}
}

// mcpDirectTools are the tools worth declaring to a model directly: the
// ones most sessions start with. Every other tool is found when needed.
var mcpDirectTools = []string{"plans_status", "categories_list", "transactions_list"}

// mcpExposedPaths are the command paths the server exposes, in order.
func mcpExposedPaths() []string {
	var paths []string
	for _, path := range slices.Sorted(maps.Keys(mcpRegistry)) {
		if _, ok := mcpRegistry[path].(mcpExposed); ok {
			paths = append(paths, path)
		}
	}
	return paths
}

// mcpToolList is the help's list of tools, what each does to the plan,
// and the commands they run, drawn from the registry so it cannot drift
// from what the server serves.
func mcpToolList() string {
	var lines []string
	for _, path := range mcpExposedPaths() {
		effect := mcpRegistry[path].(mcpExposed).tool.effect
		lines = append(lines, fmt.Sprintf("  %-23s %-7s ynab %s", mcpToolName(path), effect, path))
	}
	return strings.Join(lines, "\n")
}

// mcpBriefList is the help's list of the fields each listing tool leaves
// out unless the call sets full, drawn from the registry.
func mcpBriefList() string {
	var lines []string
	for _, path := range mcpExposedPaths() {
		brief := mcpRegistry[path].(mcpExposed).tool.brief
		if len(brief) == 0 {
			continue
		}
		line := fmt.Sprintf("  %-19s", mcpToolName(path))
		for i, field := range brief {
			word := field
			if i < len(brief)-1 {
				word += ","
			}
			if len(line)+1+len(word) > 72 {
				lines = append(lines, line)
				line = strings.Repeat(" ", 22) + word
				continue
			}
			line += " " + word
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// clientAddress is the address a client on this machine dials for a
// listen address: one with no host, or every interface, is reached on the
// loopback address.
func clientAddress(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return listen
	}
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

// mcpPiConfig is a pi mcp.json that reaches the server at listen through
// codemode, declares mcpDirectTools directly, and hides every tool that
// writes.
func mcpPiConfig(listen string) ([]byte, error) {
	exposure := map[string]string{}
	for _, name := range mcpDirectTools {
		exposure[name] = "direct"
	}
	for _, path := range mcpExposedPaths() {
		if mcpRegistry[path].(mcpExposed).tool.effect != mcpReads {
			exposure[mcpToolName(path)] = "hidden"
		}
	}
	config := map[string]any{
		"$schema": "https://pi.dev/schemas/mcp.schema.json",
		"mcpServers": map[string]any{
			"ynab": map[string]any{
				"url":          "http://" + clientAddress(listen) + mcpEndpoint,
				"description":  "Read the YNAB plan: what needs attention, the register, categories, and reports",
				"exposure":     "codemode",
				"toolExposure": exposure,
			},
		},
	}
	text, err := json.MarshalIndent(config, "", "  ")
	return append(text, '\n'), err
}
