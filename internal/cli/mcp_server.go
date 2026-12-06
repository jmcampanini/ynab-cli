package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jmcampanini/ynab-cli/internal/ynab"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// mcpEndpoint is the path that serves MCP; every other path is 404.
const mcpEndpoint = "/mcp"

// mcpSpecs compiles every exposed command into its tool, in name order.
func mcpSpecs(deps dependencies) ([]mcpSpec, error) {
	root := newRoot(deps)
	var specs []mcpSpec
	for _, path := range slices.Sorted(maps.Keys(mcpRegistry)) {
		exposed, ok := mcpRegistry[path].(mcpExposed)
		if !ok {
			continue
		}
		cmd, _, err := root.Find(strings.Fields(path))
		if err != nil {
			return nil, err
		}
		spec, err := newMCPSpec(cmd, exposed.tool)
		if err != nil {
			return nil, err
		}
		specs = append(specs, spec)
	}
	catalog := mcpCatalog{}
	for i := range specs {
		specs[i].catalog = catalog
		catalog[strings.Join(specs[i].path, " ")] = specs[i]
	}
	return specs, nil
}

// mcpServer serves the tools for one plan, fixed when it starts.
type mcpServer struct {
	deps dependencies
	// fixed is the flags every call passes: the plan by ID and the
	// configuration file the server was started with.
	fixed []string
	log   *callLog
	// running holds the calls in progress and when each started, so a
	// shutdown can name the calls it cut.
	mu      sync.Mutex
	running map[*mcp.CallToolRequest]time.Time
}

// cut logs each call still running, which a shutdown is about to stop
// with its outcome unknown.
func (s *mcpServer) cut() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for request, start := range s.running {
		s.log.write(fmt.Sprintf("shutdown cut %s after %s; a write it made may or may not have been applied", request.Params.Name, time.Since(start).Round(time.Millisecond)))
	}
}

// newMCPServer builds the MCP server for a resolved plan.
func newMCPServer(deps dependencies, plan ynab.Plan, configPath string, log io.Writer) (*mcp.Server, *mcpServer, error) {
	specs, err := mcpSpecs(deps)
	if err != nil {
		return nil, nil, err
	}
	// Commands reuse only what resolving the plan gives them and what
	// never changes: the ID, name, first month, and currency. Anything a
	// command prints about the plan itself is read fresh.
	deps.plan = &ynab.Plan{ID: plan.ID, Name: plan.Name, FirstMonth: plan.FirstMonth, CurrencyFormat: plan.CurrencyFormat}
	s := &mcpServer{deps: deps, fixed: []string{"--plan=" + plan.ID}, log: &callLog{w: log}, running: map[*mcp.CallToolRequest]time.Time{}}
	if configPath != "" {
		s.fixed = append(s.fixed, "--config="+configPath)
	}
	server := mcp.NewServer(
		&mcp.Implementation{Name: "ynab", Title: "YNAB", Version: Version},
		&mcp.ServerOptions{
			Instructions: mcpInstructions(plan),
			// The tool list never changes while the server runs, and it
			// sends no log messages.
			Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}},
		},
	)
	for _, spec := range specs {
		server.AddTool(spec.tool, s.handler(spec))
	}
	return server, s, nil
}

func (s *mcpServer) handler(spec mcpSpec) mcp.ToolHandler {
	return func(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		start := time.Now()
		s.mu.Lock()
		s.running[request] = start
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			delete(s.running, request)
			s.mu.Unlock()
		}()
		call, err := spec.commandLine(request.Params.Arguments, s.fixed)
		if err != nil {
			result := errorResult(errInvalidArguments + ": " + err.Error())
			s.log.call(request, start, result)
			return result, nil
		}
		run := execute(ctx, s.deps, call.args)
		result := spec.result(call, run)
		s.log.call(request, start, result)
		var panicked *commandPanic
		if errors.As(run.err, &panicked) {
			s.log.write(fmt.Sprintf("%s panicked: %v\n%s", request.Params.Name, panicked.value, panicked.stack))
		}
		return result, nil
	}
}

// callLog writes one line per tool call; calls run concurrently.
type callLog struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *callLog) write(text string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, _ = fmt.Fprintln(l.w, strings.TrimRight(text, "\n"))
}

func (l *callLog) call(request *mcp.CallToolRequest, start time.Time, result *mcp.CallToolResult) {
	outcome := "ok"
	if result.IsError {
		text := result.Content[0].(*mcp.TextContent).Text
		outcome, _, _ = strings.Cut(text, ":")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	_, _ = fmt.Fprintf(l.w, "%s %s %s %s\n", request.Params.Name, request.ProtocolVersion(), outcome, time.Since(start).Round(time.Millisecond))
}

// mcpInstructions tell an agent the plan the tools work on and the
// conventions every tool shares. The first line stands alone, since some
// clients show only that line.
func mcpInstructions(plan ynab.Plan) string {
	currency := ""
	if plan.CurrencyFormat != nil {
		currency = ", " + plan.CurrencyFormat.ISOCode
	}
	return fmt.Sprintf(`YNAB tools for the plan %q%s: see what needs attention, search the register, record and change transactions, move money between categories, and report spending.

Every tool works on this plan (ID %s) and takes no plan argument. Start with plans_status; categories_list, accounts_list, and payees_list give exact names.

Conventions:
- Amounts are decimal currency units; outflows are negative.
- Accounts, categories, and payees are named by ID or exact name, ignoring case; a category may also be "Group: Name". A name that matches nothing fails and lists the closest names, except a payee name given to a write that records a transaction, which creates the payee.
- Dates are YYYY-MM-DD, today, or yesterday. Months are YYYY-MM, YYYY-MM-01, or current, the calendar month in UTC.
- Listing tools return brief records, leaving out IDs beside names a record already gives, a transaction's import details, and a category target's schedule and progress details; each tool's full argument lists the fields, and setting it returns each record whole.
- Writes apply at once and cannot be undone. dry_run returns the records a write would leave, marked dry_run, and changes nothing.

Results: summary, details (the summary's numbers), matched and returned counts, hasMore, nextOffset, notices, and records, as each outputSchema describes. Read every notice. When hasMore is true, call again with offset set to nextOffset. The text content is the same object as JSON, kept under %d bytes; when it leaves records or entries out, a notice says how to reach them.

Errors set isError, and their text starts with a category:
- %s: fix the arguments and call again; nothing was sent.
- %s: the request was refused, such as a name that matches nothing or a write its checks stopped; the message says what changed (usually nothing) and what to do instead.
- %s: the YNAB API failed or refused the request; the message says whether to retry. When it says the outcome is unknown, a write may have been applied: read the records it would change with a get or list tool before retrying.
- %s: the server failed while running the tool; a write may have been applied, so read before retrying.
A write that fails partway lists what it applied; a month write also gives the tool calls that reverse it.`,
		plan.Name, currency, plan.ID, mcpTextBudget, errInvalidArguments, errRejected, errAPI, errInternal)
}

// mcpHandler serves the MCP endpoint statelessly: every POST carries one
// request, there are no sessions, and GET answers 405. allowedHosts are
// the extra Host headers a request on a loopback listener may carry, such
// as the name a reverse proxy forwards.
func mcpHandler(server *mcp.Server, allowedHosts []string) http.Handler {
	mux := http.NewServeMux()
	mux.Handle(mcpEndpoint, knownHostsOnly(allowedHosts, loopbackOriginsOnly(unsupportedVersionAsJSONRPC(mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return server },
		// knownHostsOnly replaces the SDK's own check, which allows no
		// extra hosts.
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, DisableLocalhostProtection: true},
	)))))
	return mux
}

// knownHostsOnly refuses a request that arrived on a loopback listener
// with a Host header that is neither a loopback name nor one of allowed,
// against DNS rebinding, as the SDK does for loopback alone. A request on
// a listener with another address is not checked: whoever reaches that
// address names it however their network resolves it.
func knownHostsOnly(allowed []string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		local, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
		if !ok || local == nil || !loopbackHost(local.String()) || loopbackHost(r.Host) || hostAllowed(r.Host, allowed) {
			next.ServeHTTP(w, r)
			return
		}
		http.Error(w, fmt.Sprintf("Forbidden: invalid Host header %q; start the server with --allow-host to answer to it", r.Host), http.StatusForbidden)
	})
}

// loopbackHost reports whether a host, with or without a port, is
// localhost or a loopback address.
func loopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// hostAllowed reports whether a Host header matches an allowed host: the
// same name and port, or the same name when the allowed host has no port.
func hostAllowed(hostport string, allowed []string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	for _, entry := range allowed {
		if strings.EqualFold(entry, hostport) || strings.EqualFold(strings.Trim(entry, "[]"), strings.Trim(host, "[]")) {
			return true
		}
	}
	return false
}

// checkAllowedHost refuses an --allow-host value that is not a host name
// or address with an optional port, such as a URL or a wildcard.
func checkAllowedHost(entry string) error {
	host := entry
	if h, port, err := net.SplitHostPort(entry); err == nil {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			host = ""
		} else {
			host = h
		}
	}
	plain := func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(".-:[]", r)
	}
	if host == "" || strings.IndexFunc(host, func(r rune) bool { return !plain(r) }) >= 0 {
		return flagErrorf("--allow-host %q is not a host; give a name or address such as laptop.example.net, with an optional :port", entry)
	}
	return nil
}

// unsupportedVersionAsJSONRPC answers a request whose
// MCP-Protocol-Version header names a revision the server does not speak
// with the JSON-RPC UnsupportedProtocolVersionError (-32022) and the
// revisions it does, as the 2026-07-28 transport asks. The SDK answers
// such a header, when it sorts before 2026-07-28, with a plain-text 400.
func unsupportedVersionAsJSONRPC(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		version := r.Header.Get("MCP-Protocol-Version")
		supported := mcp.SupportedProtocolVersions()
		if r.Method != http.MethodPost || version == "" || slices.Contains(supported, version) {
			next.ServeHTTP(w, r)
			return
		}
		var request struct {
			ID json.RawMessage `json:"id"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&request)
		if len(request.ID) == 0 {
			request.ID = json.RawMessage("null")
		}
		body, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      request.ID,
			"error": map[string]any{
				"code":    mcp.CodeUnsupportedProtocolVersion,
				"message": fmt.Sprintf("unsupported protocol version %q", version),
				"data":    map[string]any{"supported": supported, "requested": version},
			},
		})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(body)
	})
}

// loopbackOriginsOnly refuses a request whose Origin header names anything
// but localhost or a loopback address, as the transport requires against
// DNS rebinding. A request without Origin, such as one from an agent
// harness rather than a browser, passes.
func loopbackOriginsOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin == "" || loopbackOrigin(origin) {
			next.ServeHTTP(w, r)
			return
		}
		body, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"error":   map[string]any{"code": -32600, "message": fmt.Sprintf("origin %q is not allowed; this server accepts only localhost and loopback origins", origin)},
		})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write(body)
	})
}

func loopbackOrigin(origin string) bool {
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Host == "" {
		return false
	}
	host := parsed.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
