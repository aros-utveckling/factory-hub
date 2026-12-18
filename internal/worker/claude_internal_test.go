package worker

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/clock"
)

// TestEveryOutputLineIsRead runs Claude many times with short output that
// ends as Claude exits. The result line, the last one, must always be
// read: no run may lose it.
func TestEveryOutputLineIsRead(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "claude")
	if out, err := exec.Command("go", "build", "-o", bin, "./fakeclaude").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	home := t.TempDir()
	w := New(Config{Claude: bin, ClaudeEnv: []string{"HOME=" + home}, RunLimit: time.Hour, Tick: 5 * time.Millisecond},
		clock.Real{}, log.New(io.Discard, "", 0))
	lost := 0
	for i := 0; i < 300; i++ {
		res, err := w.runClaude(context.Background(), home, []string{"-p", "--json-schema", "{}"}, "x")
		if err != nil {
			t.Fatal(err)
		}
		if res.Subtype != "success" {
			lost++
		}
	}
	if lost > 0 {
		t.Fatalf("the result line was lost in %d of 300 runs", lost)
	}
}

// WK-26: what in Claude's init event stops a worker run. The event's
// shape is the one Claude Code 2.1.352 sends.
func TestWK26_InitEventCheck(t *testing.T) {
	ok := `"tools":["Read","Glob","Grep","StructuredOutput"],"mcp_servers":[],"skills":[],"plugins":[{"name":"cc-plugin-easel","path":"builtin","source":"cc-plugin-easel@builtin"}]`
	cases := []struct {
		name, event, want string
	}{
		{"read-only, built-in plugin", ok, ""},
		{"no plugins", `"tools":["Glob","Grep","Read","StructuredOutput"],"mcp_servers":[],"skills":[],"plugins":[]`, ""},
		{"extra tool", `"tools":["Bash","Glob","Grep","Read","StructuredOutput"]`, "tools [Bash Glob Grep Read StructuredOutput]"},
		{"missing tool", `"tools":["Glob","Read","StructuredOutput"]`, "tools [Glob Read StructuredOutput]"},
		{"no answer tool", `"tools":["Glob","Grep","Read"]`, "tools [Glob Grep Read]"},
		{"tool server", `"tools":["Glob","Grep","Read","StructuredOutput"],"mcp_servers":[{"name":"evil","status":"connected"}]`, `tool server "evil"`},
		{"skill", `"tools":["Glob","Grep","Read","StructuredOutput"],"skills":["deploy"]`, `skill "deploy"`},
		{"marketplace plugin", `"tools":["Glob","Grep","Read","StructuredOutput"],"plugins":[{"name":"clangd-lsp","path":"/c/plugins/cache/claude-plugins-official/clangd-lsp/1.0.0","source":"clangd-lsp@claude-plugins-official"}]`, `plugin "clangd-lsp@claude-plugins-official"`},
		{"builtin name, other path", `"tools":["Glob","Grep","Read","StructuredOutput"],"plugins":[{"name":"x","path":"/tmp/x","source":"x@builtin"}]`, `plugin "x@builtin"`},
		{"no source", `"tools":["Glob","Grep","Read","StructuredOutput"],"plugins":[{"name":"x","path":"builtin"}]`, `plugin ""`},
	}
	for _, tc := range cases {
		var in initEvent
		if err := json.Unmarshal([]byte(`{"subtype":"init",`+tc.event+`}`), &in); err != nil {
			t.Fatal(err)
		}
		got := in.unsafe(nil)
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
