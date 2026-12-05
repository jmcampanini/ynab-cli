package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jmcampanini/ynab-cli/internal/config"
	"github.com/jmcampanini/ynab-cli/internal/ynab"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// mcpEndpoint is the path that serves MCP; every other path is 404.
const mcpEndpoint = "/mcp"

// outputFormatsURI is the resource that serves the output-formats help
// topic, the reference for every record field.
const outputFormatsURI = "ynab://help/output-formats"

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
	return specs, nil
}

// mcpServer serves the tools for one plan, fixed when it starts.
type mcpServer struct {
	deps dependencies
	// fixed is the flags every call passes: the plan by ID and the
	// configuration file the server was started with.
	fixed []string
	log   *callLog
}

// newMCPServer builds the MCP server for a resolved plan.
func newMCPServer(deps dependencies, plan ynab.Plan, configPath string, log io.Writer) (*mcp.Server, error) {
	specs, err := mcpSpecs(deps)
	if err != nil {
		return nil, err
	}
	deps.plan = &plan
	s := &mcpServer{deps: deps, fixed: []string{"--plan=" + plan.ID}, log: &callLog{w: log}}
	if configPath != "" {
		s.fixed = append(s.fixed, "--config="+configPath)
	}
	server := mcp.NewServer(
		&mcp.Implementation{Name: "ynab", Title: "YNAB", Version: Version},
		&mcp.ServerOptions{
			Instructions: mcpInstructions(plan),
			// The tool and resource lists never change while the server
			// runs, and it sends no log messages.
			Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}, Resources: &mcp.ResourceCapabilities{}},
		},
	)
	for _, spec := range specs {
		server.AddTool(spec.tool, s.handler(spec))
	}
	server.AddResource(&mcp.Resource{
		URI: outputFormatsURI, Name: "output-formats", Title: "Record fields",
		Description: "Every record shape the tools return, field by field, from 'ynab help output-formats'",
		MIMEType:    "text/plain",
	}, func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: outputFormatsURI, MIMEType: "text/plain", Text: outputFormatsTopic().Long}}}, nil
	})
	return server, nil
}

func (s *mcpServer) handler(spec mcpSpec) mcp.ToolHandler {
	return func(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		start := time.Now()
		call, err := spec.commandLine(request.Params.Arguments, s.fixed)
		if err != nil {
			result := errorResult(errInvalidArguments + ": " + err.Error())
			s.log.call(request, start, result)
			return result, nil
		}
		result := spec.result(call, execute(ctx, s.deps, call.args))
		s.log.call(request, start, result)
		return result, nil
	}
}

// callLog writes one line per tool call; calls run concurrently.
type callLog struct {
	mu sync.Mutex
	w  io.Writer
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
	return fmt.Sprintf(`YNAB tools for the plan %q%s: read the register and plan status, approve and record transactions, assign money to categories, and report spending.

Every tool works on this plan (ID %s) and takes no plan argument.

Conventions:
- Amounts are decimal currency units; outflows are negative and inflows positive.
- Accounts, categories, and payees are named by ID or exact name, matched ignoring case. A category may also be "Group: Name". A name that matches nothing fails and lists the closest names.
- Dates are YYYY-MM-DD, today, or yesterday. Months are YYYY-MM, YYYY-MM-01, or current, the calendar month in UTC.
- Write tools apply at once and cannot be undone. Every write tool takes dry_run, which returns the records as the write would leave them, marked dry_run, and changes nothing. Annotations say which tools only read.

Results:
- structuredContent is {summary, hasMore, notices, records}, and the text content is the same object as JSON.
- records are in the shapes 'ynab help output-formats' documents; the resource %s serves that topic.
- summary is the command's closing line: counts and totals over every match even when records stop at limit, or what a write did or would do.
- Collection tools return at most limit records (default %d). hasMore true means more matched: page with offset, raise limit, set all, or narrow the filters.
- notices carry warnings such as [future-refill-funding]; read each one.

Errors are results with isError set, and their text starts with a category:
- %s: the arguments do not fit the tool's schema or rules; fix them and call again. Nothing was sent.
- %s: the request was understood but refused, such as a name that matches nothing, an invalid date or amount, or a write that would overdraw its source; the message says what to change.
- %s: the YNAB API failed, refused the request, or could not be reached; the message says whether to retry, and rate limits say to wait.
A write that fails partway lists what it applied before the failure.`,
		plan.Name, currency, plan.ID, outputFormatsURI, config.DefaultMCPRecordLimit, errInvalidArguments, errRejected, errAPI)
}

// mcpHandler serves the MCP endpoint statelessly: every POST carries one
// request, there are no sessions, and GET answers 405.
func mcpHandler(server *mcp.Server) http.Handler {
	mux := http.NewServeMux()
	mux.Handle(mcpEndpoint, loopbackOriginsOnly(mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true},
	)))
	return mux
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
