package harness_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/harness"
)

// Codex cancels an MCP call it would have to ask about when it cannot ask, as
// under `codex exec`, and deja's tool is not read-only, so the wiring approves
// it — unless the reader has already said how that tool is approved.
func TestTOMLMCPSpecApprovesDejaTool(t *testing.T) {
	const server = "[mcp_servers.deja]\ncommand = \"/old/deja\"\nargs = [\"mcp\"]\n"
	const approve = `approval_mode = "approve"`
	for _, tc := range []struct {
		name    string
		seed    string
		approve bool
		// want is in the config after Wire; header says Wire added the approval
		// in a [mcp_servers.deja.tools.deja] table of its own.
		want   string
		header bool
	}{
		{name: "no config yet", approve: true, want: approve, header: true},
		{name: "server without tools", seed: server, approve: true, want: approve, header: true},
		{name: "tables after the server", seed: server + "\n[tui]\nalt_screen = true\n", approve: true, want: "args = [\"mcp\"]\n\n[mcp_servers.deja.tools.deja]\n" + approve + "\n\n[tui]", header: true},
		{name: "approval of their own", seed: server + "\n[mcp_servers.deja.tools.deja]\napproval_mode = \"prompt\"\n", approve: true, want: `approval_mode = "prompt"`},
		{name: "quoted keys of their own", seed: server + "\n[mcp_servers.deja.tools.'deja']\n'approval_mode' = 'auto'\n", approve: true, want: `'approval_mode' = 'auto'`},
		{name: "dotted key of their own", seed: "[mcp_servers.deja]\ncommand = \"/old/deja\"\ntools.deja.approval_mode = \"auto\"\n", approve: true, want: `tools.deja.approval_mode = "auto"`},
		{name: "inline tools table", seed: "[mcp_servers.deja]\ncommand = \"/old/deja\"\ntools = { deja = { enabled = true } }\n", approve: true, want: "tools = { deja = { enabled = true } }"},
		{name: "inline tool table", seed: server + "\n[mcp_servers.deja.tools]\ndeja = { enabled = true }\n", approve: true, want: "deja = { enabled = true }"},
		{name: "tool table without approval", seed: server + "\n[mcp_servers.deja.tools.deja]\nenabled = true\n", approve: true, want: approve + "\nenabled = true", header: true},
		{name: "another tool approved", seed: server + "\n[mcp_servers.deja.tools.other]\napproval_mode = \"prompt\"\n", approve: true, want: approve, header: true},
		{name: "not asked to approve", seed: server},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			if tc.seed != "" {
				if err := os.WriteFile(path, []byte(tc.seed), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			spec := &harness.TOMLMCPSpec{
				HarnessName:     "codex",
				Path:            path,
				BlockHeader:     "[mcp_servers.deja]",
				Block:           "[mcp_servers.deja]\ncommand = \"/new/deja\"\nargs = [\"mcp\"]\n",
				ApproveDejaTool: tc.approve,
			}
			read := func() string {
				t.Helper()
				b, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				return string(b)
			}
			if _, err := spec.Wire(); err != nil {
				t.Fatal(err)
			}
			got := read()
			// header is also the one case where Wire adds an approval_mode.
			added, want := strings.Count(got, "approval_mode")-strings.Count(tc.seed, "approval_mode"), 0
			if tc.header {
				want = 1
			}
			if added != want || !strings.Contains(got, tc.want) {
				t.Fatalf("Wire wrote:\n%s\nwant %d approval_mode added and %q kept", got, want, tc.want)
			}
			if tc.header && strings.Count(got, "[mcp_servers.deja.tools.deja]") != 1 {
				t.Fatalf("Wire wrote:\n%s\nwant one [mcp_servers.deja.tools.deja] table", got)
			}
			if !tc.approve && strings.Contains(got, ".tools") {
				t.Fatalf("Wire approved a tool it was not asked to:\n%s", got)
			}
			// The result is still TOML the wiring can read back, and a second
			// install changes nothing.
			if p, err := spec.Probe(); err != nil || !p.Wired {
				t.Fatalf("Probe after Wire = (%+v, %v)\n%s", p, err, got)
			}
			if w, err := spec.Wire(); err != nil || w.Action != harness.ActionUnchanged {
				t.Fatalf("second Wire = (%+v, %v), want unchanged\n%s", w, err, read())
			}
			// Uninstall takes the server with every table under it, as before.
			if _, err := spec.Unwire(); err != nil {
				t.Fatal(err)
			}
			if got := read(); strings.Contains(got, "mcp_servers.deja") || strings.Contains(got, "approval_mode") {
				t.Fatalf("Unwire left:\n%s", got)
			}
		})
	}
}
