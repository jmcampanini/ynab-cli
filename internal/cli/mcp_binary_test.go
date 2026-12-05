package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jmcampanini/ynab-cli/internal/fakeynab"
	"github.com/jmcampanini/ynab-cli/internal/status"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestTheBuiltBinaryMatchesTheSuite builds ynab with the fakeapi tag, as
// mise run build-fake-cli does, and runs it as a subprocess: ynab mcp as
// a server, and each command line, each against a fake of its own. For
// one case per tool it checks that the built server returns the same text
// as the in-process server the differential suite checks, and the built
// command prints and exits as the in-process command does, with the same
// requests and end state. -short skips it.
func TestTheBuiltBinaryMatchesTheSuite(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	binary := buildFakeAPIBinary(t)
	f := newDiffFixture(t, "")
	now := f.deps.now().Format(time.RFC3339)

	serverFake := fakeynab.New(fakeynab.Options{Now: f.deps.now()})
	serverAPI := httptest.NewServer(serverFake)
	t.Cleanup(serverAPI.Close)
	commandFake := fakeynab.New(fakeynab.Options{Now: f.deps.now()})
	commandAPI := httptest.NewServer(commandFake)
	t.Cleanup(commandAPI.Close)
	env := func(api string) []string {
		return []string{
			"HOME=" + t.TempDir(), "XDG_CONFIG_HOME=" + filepath.Join(t.TempDir(), "missing"),
			"YNAB_TOKEN=fake-token", "YNAB_PLAN=Household", "YNAB_BASE_URL=" + api + "/v1", "YNAB_NOW=" + now,
		}
	}
	session := startBinaryServer(t, binary, env(serverAPI.URL))

	seen := map[string]bool{}
	for _, c := range diffCases {
		if seen[c.tool] || c.cli == nil || c.cliError != "" {
			continue
		}
		seen[c.tool] = true
		t.Run(c.tool+" "+c.args, func(t *testing.T) {
			for _, fake := range []*fakeynab.Server{f.fake, f.cliFake, serverFake, commandFake} {
				fake.Reset()
			}
			want := f.call(t, c.tool, c.args)
			got, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: c.tool, Arguments: json.RawMessage(c.args)})
			if err != nil {
				t.Fatal(err)
			}
			if got.IsError != want.IsError || resultText(t, got) != resultText(t, want) {
				t.Errorf("the built server returned isError %t\n%s\nthe in-process server isError %t\n%s", got.IsError, resultText(t, got), want.IsError, resultText(t, want))
			}
			sameFake(t, "server", f.fakeURL, serverAPI.URL)

			args := f.cliArgs(c)
			inProcess, _ := f.runCLI(args)
			wantStderr := inProcess.stderr
			if inProcess.err != nil {
				wantStderr += "ynab: " + strings.NewReplacer("\r", `\r`, "\n", `\n`).Replace(inProcess.err.Error()) + "\n"
			}
			command := exec.CommandContext(t.Context(), binary, args...)
			command.Env = env(commandAPI.URL)
			var stdout, stderr bytes.Buffer
			command.Stdout, command.Stderr = &stdout, &stderr
			code := 0
			if err := command.Run(); err != nil {
				var exit *exec.ExitError
				if !errors.As(err, &exit) {
					t.Fatal(err)
				}
				code = exit.ExitCode()
			}
			if stdout.String() != inProcess.stdout || stderr.String() != wantStderr || code != status.Code(inProcess.err) {
				t.Errorf("the built ynab %s exited %d with\nstdout %s\nstderr %s\nthe in-process command exited %d with\nstdout %s\nstderr %s",
					strings.Join(args, " "), code, stdout.String(), stderr.String(), status.Code(inProcess.err), inProcess.stdout, wantStderr)
			}
			sameFake(t, "command", f.cliURL, commandAPI.URL)
		})
	}
	if got, want := len(seen), len(exposedToolNames()); got != want {
		t.Errorf("the pass ran %d tools, the server exposes %d", got, want)
	}
}

// sameFake checks that two fakes logged the same requests and hold the
// same state.
func sameFake(t *testing.T, who, want, got string) {
	t.Helper()
	if a, b := fetch(t, got+"/_fake/requests"), fetch(t, want+"/_fake/requests"); !bytes.Equal(a, b) {
		t.Errorf("the built %s made the requests\n%s\nthe in-process one\n%s", who, a, b)
	}
	if !bytes.Equal(fetch(t, got+"/_fake/state"), fetch(t, want+"/_fake/state")) {
		t.Errorf("the built %s left the fake in another state", who)
	}
}

// buildFakeAPIBinary builds the module's ynab with the fakeapi tag into a
// temporary directory.
func buildFakeAPIBinary(t *testing.T) string {
	t.Helper()
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go tool to build the binary")
	}
	binary := filepath.Join(t.TempDir(), "ynab-fake")
	build := exec.CommandContext(t.Context(), goTool, "build", "-tags", "fakeapi", "-o", binary, ".")
	build.Dir = filepath.Join("..", "..")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, output)
	}
	return binary
}

// startBinaryServer runs the built ynab mcp on a free loopback port and
// connects a client. Cleanup interrupts it and checks that it exits 0.
func startBinaryServer(t *testing.T, binary string, env []string) *mcp.ClientSession {
	t.Helper()
	server := exec.Command(binary, "mcp", "--listen", "127.0.0.1:0")
	server.Env = env
	stderr, err := server.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewReader(stderr)
	first, err := lines.ReadString('\n')
	_, url, ok := strings.Cut(strings.TrimSpace(first), `serving plan "Household" on `)
	if err != nil || !ok {
		_ = server.Process.Kill()
		_ = server.Wait()
		t.Fatalf("ynab mcp did not start: %q %v", first, err)
	}
	rest := make(chan string, 1)
	go func() {
		text, _ := io.ReadAll(lines)
		rest <- string(text)
	}()
	client := mcp.NewClient(&mcp.Implementation{Name: "binary-test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: url}, nil)
	if err != nil {
		_ = server.Process.Kill()
		_ = server.Wait()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = session.Close()
		if err := server.Process.Signal(syscall.SIGINT); err != nil {
			t.Error(err)
		}
		err := server.Wait()
		log := <-rest
		if err != nil {
			t.Errorf("the built ynab mcp exited with %v; stderr:\n%s", err, log)
		}
		if calls := slices.DeleteFunc(strings.Split(strings.TrimSpace(log), "\n"), func(line string) bool { return line == "" }); len(calls) == 0 {
			t.Errorf("the built ynab mcp logged no calls")
		}
	})
	return session
}
