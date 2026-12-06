package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// initializeBody is an initialize request any MCP server answers.
const initializeBody = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"remote-test","version":"1"}}}`

// postInitialize sends initialize to url with the given Host and Origin
// headers, either of which may be empty, and returns the status and body.
func postInitialize(t *testing.T, url, host, origin string) (int, string) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, strings.NewReader(initializeBody))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	if host != "" {
		request.Host = host
	}
	if origin != "" {
		request.Header.Set("Origin", origin)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(body)
}

func testMCPServer() *mcp.Server {
	return mcp.NewServer(&mcp.Implementation{Name: "remote-test", Version: "1"}, nil)
}

// TestALoopbackListenerAnswersOnlyHostsItKnows covers the reverse proxy
// shape: on a loopback listener, a foreign Host is refused unless
// --allow-host names it, and a non-loopback Origin is refused even for a
// named host.
func TestALoopbackListenerAnswersOnlyHostsItKnows(t *testing.T) {
	strict := httptest.NewServer(mcpHandler(testMCPServer(), nil))
	t.Cleanup(strict.Close)
	proxied := httptest.NewServer(mcpHandler(testMCPServer(), []string{"laptop.example.net", "other.example.net:8443"}))
	t.Cleanup(proxied.Close)

	cases := []struct {
		name, url, host, origin string
		want                    int
	}{
		{"loopback Host", strict.URL + mcpEndpoint, "", "", http.StatusOK},
		{"localhost Host", strict.URL + mcpEndpoint, "localhost:8765", "", http.StatusOK},
		{"foreign Host by default", strict.URL + mcpEndpoint, "laptop.example.net", "", http.StatusForbidden},
		{"named Host", proxied.URL + mcpEndpoint, "laptop.example.net", "", http.StatusOK},
		{"named Host in another case, with a port", proxied.URL + mcpEndpoint, "LAPTOP.example.net:443", "", http.StatusOK},
		{"named Host and port", proxied.URL + mcpEndpoint, "other.example.net:8443", "", http.StatusOK},
		{"named Host on another port", proxied.URL + mcpEndpoint, "other.example.net:9000", "", http.StatusForbidden},
		{"unnamed Host beside named ones", proxied.URL + mcpEndpoint, "evil.example.net", "", http.StatusForbidden},
		{"named Host with its own Origin", proxied.URL + mcpEndpoint, "laptop.example.net", "https://laptop.example.net", http.StatusForbidden},
		{"named Host with a loopback Origin", proxied.URL + mcpEndpoint, "laptop.example.net", "http://localhost:3000", http.StatusOK},
		{"loopback Host with a foreign Origin", strict.URL + mcpEndpoint, "", "https://evil.example.net", http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, body := postInitialize(t, tc.url, tc.host, tc.origin)
			if status != tc.want {
				t.Fatalf("status %d, want %d: %s", status, tc.want, body)
			}
		})
	}
	if _, body := postInitialize(t, strict.URL+mcpEndpoint, "laptop.example.net", ""); !strings.Contains(body, `invalid Host header "laptop.example.net"; start the server with --allow-host to answer to it`) {
		t.Errorf("a refused Host says %q, want it to name --allow-host", body)
	}
}

// TestANonLoopbackListenerAnswersAnyHost covers the direct shape: a
// listener on a non-loopback address answers whatever name its network
// gives it, and still refuses a non-loopback Origin. It listens on one
// of the machine's own non-loopback addresses and skips when there is
// none.
func TestANonLoopbackListenerAnswersAnyHost(t *testing.T) {
	address := nonLoopbackAddress(t)
	listener, err := net.Listen("tcp", net.JoinHostPort(address, "0"))
	if err != nil {
		t.Skipf("cannot listen on %s: %v", address, err)
	}
	server := &http.Server{Handler: mcpHandler(testMCPServer(), nil), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	url := "http://" + listener.Addr().String() + mcpEndpoint

	for _, tc := range []struct {
		name, host, origin string
		want               int
	}{
		{"by address", "", "", http.StatusOK},
		{"by a name", "laptop.example.net:8765", "", http.StatusOK},
		{"with a foreign Origin", "laptop.example.net:8765", "http://laptop.example.net:8765", http.StatusForbidden},
		{"with a loopback Origin", "", "http://127.0.0.1:3000", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if status, body := postInitialize(t, url, tc.host, tc.origin); status != tc.want {
				t.Fatalf("status %d, want %d: %s", status, tc.want, body)
			}
		})
	}
}

// nonLoopbackAddress is one of the machine's own unicast addresses that
// is not loopback, preferring IPv4.
func nonLoopbackAddress(t *testing.T) string {
	t.Helper()
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		t.Skipf("no interface addresses: %v", err)
	}
	var v6 string
	for _, address := range addresses {
		network, ok := address.(*net.IPNet)
		if !ok || network.IP.IsLoopback() || !network.IP.IsGlobalUnicast() {
			continue
		}
		if network.IP.To4() != nil {
			return network.IP.String()
		}
		if v6 == "" {
			v6 = network.IP.String()
		}
	}
	if v6 == "" {
		t.Skip("the machine has no non-loopback address")
	}
	return v6
}

// TestTheServerListensOnANonLoopbackAddress runs 'ynab mcp' itself on a
// non-loopback address and calls a tool through it by that address.
func TestTheServerListensOnANonLoopbackAddress(t *testing.T) {
	address := nonLoopbackAddress(t)
	f := newMCPFixture(t, "")
	root := newRoot(f.deps)
	var stderr syncBuffer
	root.SetArgs([]string{"mcp", "--listen", net.JoinHostPort(address, "0")})
	root.SetOut(io.Discard)
	root.SetErr(&stderr)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- root.ExecuteContext(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("ynab mcp exited with %v", err)
		}
	})
	var url string
	for deadline := time.Now().Add(5 * time.Second); url == ""; time.Sleep(10 * time.Millisecond) {
		if _, rest, ok := strings.Cut(stderr.String(), `serving plan "Household" on `); ok {
			url, _, _ = strings.Cut(rest, "\n")
		}
		if time.Now().After(deadline) {
			t.Fatalf("ynab mcp did not start: %s", stderr.String())
		}
	}
	if !strings.Contains(url, address) {
		t.Fatalf("the server reports %s, want an address of %s", url, address)
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "remote-test", Version: "1"}, nil).
		Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: url}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close() }()
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "plans_get", Arguments: json.RawMessage(`{}`)})
	if err != nil || result.IsError {
		t.Fatalf("plans_get over %s = %v, %v", url, result, err)
	}
}

// TestPiConfigForEachShape checks the URL --pi-config writes and what it
// says on stderr for loopback, a direct non-loopback address, every
// interface, and a proxy named with --allow-host, with and without
// --pi-url, and that it refuses a --pi-url or --allow-host that is not
// one.
func TestPiConfigForEachShape(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "missing"))
	t.Setenv("YNAB_TOKEN", "")
	deps := dependencies{
		baseURL:    "http://127.0.0.1:1/v1",
		isTerminal: func(io.Writer) bool { return false },
		lookupEnv:  func(string) string { return "" },
		now:        time.Now,
	}
	hidden := "the write tools are hidden; ynab mcp --pi-config --pi-writes prints the same file with them available\n"
	for _, tc := range []struct {
		args            []string
		wantURL, stderr string
		wantErr         string
	}{
		{[]string{"--listen", "127.0.0.1:8765"}, "http://127.0.0.1:8765/mcp", hidden, ""},
		{[]string{"--listen", "100.64.0.5:8765"}, "http://100.64.0.5:8765/mcp", hidden, ""},
		{[]string{"--listen", "0.0.0.0:8765"}, "http://127.0.0.1:8765/mcp",
			hidden + "the URL is http://127.0.0.1:8765/mcp; for a client on another machine, give --pi-url with the URL it uses\n", ""},
		{[]string{"--listen", "127.0.0.1:8765", "--allow-host", "laptop.example.net"}, "http://127.0.0.1:8765/mcp",
			hidden + "the URL is http://127.0.0.1:8765/mcp; for a client on another machine, give --pi-url with the URL it uses\n", ""},
		{[]string{"--allow-host", "laptop.example.net", "--pi-url", "https://laptop.example.net"}, "https://laptop.example.net/mcp", hidden, ""},
		{[]string{"--pi-url", "http://laptop.example.net:8765/mcp", "--pi-writes"}, "http://laptop.example.net:8765/mcp", "", ""},
		{[]string{"--pi-url", "laptop.example.net"}, "", "", `--pi-url "laptop.example.net" is not an http:// or https:// URL such as https://laptop.example.net/mcp`},
		{[]string{"--allow-host", "*"}, "", "", `--allow-host "*" is not a host; give a name or address such as laptop.example.net, with an optional :port`},
		{[]string{"--allow-host", "https://laptop.example.net"}, "", "", `--allow-host "https://laptop.example.net" is not a host; give a name or address such as laptop.example.net, with an optional :port`},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			root := newRoot(deps)
			var stdout, stderr bytes.Buffer
			root.SetArgs(append([]string{"mcp", "--pi-config"}, tc.args...))
			root.SetOut(&stdout)
			root.SetErr(&stderr)
			err := root.Execute()
			if tc.wantErr != "" {
				if err == nil || err.Error() != tc.wantErr || stdout.Len() != 0 {
					t.Fatalf("err %v, stdout %q; want the refusal %q", err, stdout.String(), tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var config struct {
				Servers map[string]struct {
					URL string `json:"url"`
				} `json:"mcpServers"`
			}
			if err := json.Unmarshal(stdout.Bytes(), &config); err != nil {
				t.Fatal(err)
			}
			if got := config.Servers["ynab"].URL; got != tc.wantURL {
				t.Errorf("url = %q, want %q", got, tc.wantURL)
			}
			if stderr.String() != tc.stderr {
				t.Errorf("stderr = %q, want %q", stderr.String(), tc.stderr)
			}
		})
	}
}
