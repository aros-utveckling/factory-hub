package worker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
)

// GuardArg is the first argument that makes factory-worker act as the
// guard around one Claude process or one box.
const GuardArg = "claude-guard"

// Guard starts argv and makes sure it and its children die with the
// worker. The worker starts the guard in a new process group with a
// parent-death signal; the guard kills that whole group when the signal
// comes, so nothing is left even when the worker is killed with SIGKILL.
//
// With "--box <name>" first, argv is a podman run of that box. Killing
// podman leaves the box running, so the guard removes the box by name
// before it ends (WK-34).
func Guard(argv []string) {
	runtime.LockOSThread() // the parent-death signal belongs to this thread
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	boxName := ""
	if len(argv) > 2 && argv[0] == "--box" {
		boxName, argv = argv[1], argv[2:]
	}
	if os.Getppid() == 1 || len(argv) == 0 {
		os.Exit(1) // the worker is already gone
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "guard:", err)
		os.Exit(127)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-sigs:
		if boxName != "" {
			cmd.Process.Kill()
			rm := exec.Command(argv[0], "rm", "-f", "-t", "0", boxName)
			rm.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			rm.Run()
		}
		syscall.Kill(-syscall.Getpgrp(), syscall.SIGKILL)
	case err := <-done:
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			// A child killed by a signal exits as 128 plus the signal, as a
			// shell shows it, so the worker can tell (see signalOf).
			if ws, ok := exit.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
				os.Exit(128 + int(ws.Signal()))
			}
			os.Exit(exit.ExitCode())
		}
		if err != nil {
			os.Exit(1)
		}
	}
}

// Usage is the share used of the account's limits, from Claude's
// rate_limit_event. It is undocumented and may vanish (WK-20).
type Usage struct {
	FiveHour      float64   `json:"five_hour"`
	Week          float64   `json:"week"`
	FiveReset     time.Time `json:"five_reset"`
	WeekReset     time.Time `json:"week_reset"`
	Status        string    `json:"status"`
	ResetsAt      time.Time `json:"resets_at"`
	OverageStatus string    `json:"overage_status"`
	UsingOverage  bool      `json:"using_overage"`
	ReadAt        time.Time `json:"read_at"`
	// Complete is true when both windows were reported. Usage with a
	// window missing counts as unknown (WK-20).
	Complete bool `json:"-"`
}

// claudeResult is what one Claude run gave.
type claudeResult struct {
	Output   json.RawMessage
	IsError  bool
	Subtype  string
	Text     string
	APIError int
	Usage    *Usage
	// Stopped says why the worker stopped Claude: "time limit",
	// "stopped", "lease lost", "extra usage" or "unsafe". Empty when
	// Claude ended by itself.
	Stopped string
	// Unsafe says what the init event showed that a worker run may not
	// have (WK-26).
	Unsafe   string
	ExitCode int
	// Signal names the signal that killed Claude or its guard, when one
	// did. A signal the worker did not send means someone else stopped
	// Claude, which is not the task's fault.
	Signal string
	Stderr string
	// WantTools are the tools the run must have; nil means runTools.
	WantTools []string
}

// limitMessages start the result text when Claude stops on a usage limit
// of the subscription. They are a fallback for a run whose rate limit
// event is missing; the rejected status is the main sign.
var limitMessages = []string{
	"Claude AI usage limit reached",
	"You've hit your limit",
	"You've reached your usage limit",
	"5-hour limit reached",
	"Weekly limit reached",
	"Opus weekly limit reached",
	"Session limit reached",
}

// Limited reports whether Claude stopped on a usage limit. A context,
// output or turn limit is not one.
func (r claudeResult) Limited() bool {
	if r.Usage != nil && r.Usage.Status == "rejected" {
		return true
	}
	if !r.IsError {
		return false
	}
	text := strings.TrimSpace(r.Text)
	for _, m := range limitMessages {
		if strings.HasPrefix(text, m) {
			return true
		}
	}
	return false
}

// offPlugins are Claude Code's built-in plugins, turned off for worker
// runs where Claude allows it. A built-in plugin that still loads is
// allowed; the run check below decides from what Claude says it can do.
var offPlugins = []string{"cc-plugin-agents-md", "cc-plugin-telemetry", "cc-plugin-privacy", "cc-plugin-plugin-authoring",
	"cc-plugin-flag-gate", "cc-plugin-flag", "cc-plugin-verbs", "cc-plugin-easel", "cc-plugin-you-should-know"}

// runTools are exactly the tools a worker run has (WK-16, WK-29): the
// three read-only ones from --tools, and StructuredOutput, which
// --json-schema adds to return the answer.
var runTools = []string{"Glob", "Grep", "Read", "StructuredOutput"}

// initEvent is the part of Claude's init event the run check reads.
type initEvent struct {
	Subtype    string   `json:"subtype"`
	Model      string   `json:"model"`
	Tools      []string `json:"tools"`
	McpServers []struct {
		Name string `json:"name"`
	} `json:"mcp_servers"`
	Plugins []struct {
		Name   string `json:"name"`
		Path   string `json:"path"`
		Source string `json:"source"`
	} `json:"plugins"`
	Skills []string `json:"skills"`
}

// unsafe says what in the init event a worker run may not have, or "".
// The tools must be exactly the read-only ones, with no tool servers and
// no skills. A plugin may load only if it is built into Claude Code: the
// init event names that source as name@builtin. Managed settings do not
// show in the event, so a plugin they turn on is refused too.
func (in initEvent) unsafe(want []string) string {
	if want == nil {
		want = runTools
	}
	tools := append([]string(nil), in.Tools...)
	sort.Strings(tools)
	if !slices.Equal(tools, want) {
		return fmt.Sprintf("Claude has tools %v; a worker run must have exactly %v", tools, want)
	}
	for _, s := range in.McpServers {
		return fmt.Sprintf("Claude has tool server %q; a worker run may have none", s.Name)
	}
	for _, s := range in.Skills {
		return fmt.Sprintf("Claude has skill %q; a worker run may have none", s)
	}
	for _, p := range in.Plugins {
		if !strings.HasSuffix(p.Source, "@builtin") || p.Path != "builtin" {
			return fmt.Sprintf("Claude loaded plugin %q (from %s); a worker run allows only plugins built into Claude Code", p.Source, p.Path)
		}
	}
	return ""
}

func pluginSettings() string {
	off := map[string]bool{}
	for _, p := range offPlugins {
		off[p+"@builtin"] = false
	}
	return string(mustJSON(map[string]any{"enabledPlugins": off}))
}

// loginSigns and temporarySigns are parts of Claude's error text. They
// decide only between failure and give back, never whether a usage limit
// was reached.
var (
	loginSigns     = []string{"/login", "oauth token has expired", "token has expired", "invalid api key", "authentication_error", "not logged in", "invalid bearer token"}
	temporarySigns = []string{"overloaded", "api error: 5", "rate_limit_error", "connection error", "request timed out", "econnrefused", "econnreset",
		"enotfound", "etimedout", "eai_again", "fetch failed", "socket hang up", "network error", "internal server error", "service unavailable", "bad gateway"}
)

// trouble says why a failed run is not the task's fault: "login" when
// Claude's login expired or is invalid, "temporary" for no network, a
// server error, overload or a rate limit that is not a usage limit
// (WK-27). Empty for any other ending. Check Limited first.
func (r claudeResult) trouble() string {
	if !r.IsError && r.Subtype == "success" {
		return ""
	}
	text := strings.ToLower(r.Text + " " + r.Stderr)
	switch {
	case r.APIError == 401 || r.APIError == 403 || containsAny(text, loginSigns):
		return "login"
	case r.APIError == 429 || r.APIError >= 500 || containsAny(text, temporarySigns):
		return "temporary"
	}
	return ""
}

func containsAny(s string, parts []string) bool {
	for _, p := range parts {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

// claudeArgs is the exact command line for a run. session is the run's
// session UUID; resume continues it instead of starting it. Every kind gets
// the same read-only tools (WK-16, WK-29); only the schema and role differ.
func (w *Worker) claudeArgs(session string, resume bool, project, kind string) []string {
	spec := specOf(kind)
	a := []string{"-p", "--output-format", "stream-json", "--verbose",
		"--restricted", "--safe-mode", "--disable-slash-commands", "--settings", pluginSettings(),
		"--tools", "Read,Glob,Grep", "--strict-mcp-config", "--permission-prompts", "none",
		"--json-schema", spec.schema, "--append-system-prompt", spec.role(project)}
	if resume {
		a = append(a, "--resume", session)
	} else {
		a = append(a, "--session-id", session)
	}
	if w.cfg.Model != "" {
		a = append(a, "--model", w.cfg.Model)
	}
	return a
}

// runClaude runs Claude in dir with the prompt on stdin. It stops Claude
// and its children when ctx ends, when the run time limit passes (WK-11)
// or when extra usage starts (WK-22).
func (w *Worker) runClaude(ctx context.Context, dir string, args []string, prompt string) (claudeResult, error) {
	argv := append(append([]string{}, w.cfg.Guard...), append([]string{w.cfg.Claude}, args...)...)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = w.cfg.ClaudeEnv
	cmd.Stdin = strings.NewReader(prompt)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
	// The pipe is the worker's own, not StdoutPipe: Wait would close that
	// as soon as Claude exits, and lines not yet read would be lost.
	stdout, pw, err := os.Pipe()
	if err != nil {
		return claudeResult{}, err
	}
	defer stdout.Close()
	cmd.Stdout = pw

	started := make(chan error, 1)
	exited := make(chan error, 1)
	go func() {
		// Start and wait on one locked thread: the parent-death signal is
		// tied to the thread that started the process.
		runtime.LockOSThread()
		if err := cmd.Start(); err != nil {
			started <- err
			return
		}
		started <- nil
		exited <- cmd.Wait()
	}()
	err = <-started
	pw.Close()
	if err != nil {
		return claudeResult{}, fmt.Errorf("start claude: %w", err)
	}
	kill := func() { syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }

	var res claudeResult
	events := make(chan map[string]json.RawMessage)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 1<<20), 64<<20)
		for sc.Scan() {
			var e map[string]json.RawMessage
			if json.Unmarshal(sc.Bytes(), &e) == nil {
				events <- e
			}
		}
	}()

	deadline := w.clk.Now().Add(w.cfg.RunLimit)
	tick := time.NewTicker(w.cfg.Tick)
	defer tick.Stop()
	for {
		select {
		case e := <-events:
			w.readEvent(e, &res)
			if res.Usage != nil && res.Usage.UsingOverage && res.Stopped == "" {
				res.Stopped = "extra usage"
				kill()
			}
			if res.Unsafe != "" && res.Stopped == "" {
				res.Stopped = "unsafe"
				kill()
			}
		case <-readDone:
			readDone = nil
		case err := <-exited:
			// Read to the end. A child Claude left behind may hold the
			// pipe open; after a grace period the group is killed.
			grace := time.After(2 * time.Second)
			for readDone != nil {
				select {
				case e := <-events:
					w.readEvent(e, &res)
				case <-readDone:
					readDone = nil
				case <-grace:
					kill()
				}
			}
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				res.ExitCode = exit.ExitCode()
				res.Signal = signalOf(exit, len(w.cfg.Guard) > 0)
			}
			res.Stderr = lastLines(stderr.String(), 5)
			return res, nil
		case <-tick.C:
			if res.Stopped != "" {
				continue
			}
			if ctx.Err() != nil {
				res.Stopped = "stopped"
				if errors.Is(context.Cause(ctx), errLeaseLost) {
					res.Stopped = "lease lost"
				}
				kill()
			} else if !w.clk.Now().Before(deadline) {
				res.Stopped = "time limit"
				kill()
			}
		}
	}
}

func (w *Worker) readEvent(e map[string]json.RawMessage, res *claudeResult) {
	var typ string
	json.Unmarshal(e["type"], &typ)
	switch typ {
	case "system":
		var init initEvent
		if json.Unmarshal(mustJSON(e), &init) != nil || init.Subtype != "init" {
			return
		}
		names := []string{}
		for _, p := range init.Plugins {
			names = append(names, p.Source)
		}
		w.logf("Claude started: model %s, tools %v, %d tool servers, plugins %v, %d skills",
			init.Model, init.Tools, len(init.McpServers), names, len(init.Skills))
		if res.Unsafe == "" {
			res.Unsafe = init.unsafe(res.WantTools)
		}
	case "rate_limit_event":
		var info struct {
			Status         string `json:"status"`
			ResetsAt       int64  `json:"resetsAt"`
			OverageStatus  string `json:"overageStatus"`
			IsUsingOverage bool   `json:"isUsingOverage"`
			Windows        map[string]struct {
				Utilization float64 `json:"utilization"`
				ResetsAt    int64   `json:"resetsAt"`
			} `json:"unifiedWindows"`
			Scopes map[string]map[string]struct {
				AtLimit bool `json:"at_limit"`
			} `json:"usageScopes"`
		}
		if json.Unmarshal(e["rate_limit_info"], &info) != nil {
			return
		}
		u := &Usage{Status: info.Status, OverageStatus: info.OverageStatus, UsingOverage: info.IsUsingOverage, ReadAt: w.clk.Now()}
		if info.ResetsAt > 0 {
			u.ResetsAt = time.Unix(info.ResetsAt, 0)
		}
		five, okFive := info.Windows["five_hour"]
		week, okWeek := info.Windows["seven_day"]
		if okFive {
			u.FiveHour, u.FiveReset = five.Utilization, time.Unix(five.ResetsAt, 0)
		}
		if okWeek {
			u.Week, u.WeekReset = week.Utilization, time.Unix(week.ResetsAt, 0)
		}
		u.Complete = okFive && okWeek
		for group, scopes := range info.Scopes {
			for name, sc := range scopes {
				if sc.AtLimit {
					w.logf("usage scope %s/%s is at its limit; ignored", group, name)
				}
			}
		}
		if okFive || okWeek || u.Status == "rejected" || u.UsingOverage {
			res.Usage = u
		}
	case "result":
		var r struct {
			Subtype   string          `json:"subtype"`
			IsError   bool            `json:"is_error"`
			Result    string          `json:"result"`
			APIError  *int            `json:"api_error_status"`
			Structure json.RawMessage `json:"structured_output"`
		}
		if json.Unmarshal(mustJSON(e), &r) != nil {
			return
		}
		res.Subtype, res.IsError, res.Text, res.Output = r.Subtype, r.IsError, r.Result, r.Structure
		if r.APIError != nil {
			res.APIError = *r.APIError
		}
	}
}

// signalOf names the signal that ended a process, or "". Through the
// guard, Claude's own death by a signal shows as exit 128 plus it.
func signalOf(exit *exec.ExitError, guarded bool) string {
	if ws, ok := exit.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return ws.Signal().String()
	}
	if code := exit.ExitCode(); guarded && code > 128 && code <= 128+64 {
		return syscall.Signal(code - 128).String()
	}
	return ""
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " | ")
}
