// Command fakeclaude stands in for the claude program in worker tests. It
// spends no usage. It reads its script from $HOME/fake-claude.json, logs
// each call to $HOME/fake-claude.log, and writes its PID (and its child's)
// to $HOME so tests can check that they die. In a box, where HOME is
// empty, it uses the folder it is in instead.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type script struct {
	AuthMethod string `json:"auth_method"`
	Email      string `json:"email"` // "none" leaves the email out
	Runs       []run  `json:"runs"`
}

type run struct {
	SleepMS    int             `json:"sleep_ms"`
	Hang       bool            `json:"hang"`
	WaitFile   string          `json:"wait_file"`   // wait until this file exists
	Plugins    []string        `json:"plugins"`     // loaded plugins in the init event, as sources (name@marketplace)
	Tools      []string        `json:"tools"`       // the init event's tools; default Read, Glob, Grep
	McpServers []string        `json:"mcp_servers"` // the init event's tool servers
	Skills     []string        `json:"skills"`      // the init event's skills
	PaddingKB  int             `json:"padding_kb"`  // assistant text written just before the result
	APIError   int             `json:"api_error"`   // api_error_status in the result
	SpawnChild bool            `json:"spawn_child"`
	Usage      *usage          `json:"usage"`
	Output     json.RawMessage `json:"output"`
	ReadFile   string          `json:"read_file"` // put this file's text in output.reply
	IsError    bool            `json:"is_error"`
	Subtype    string          `json:"subtype"`
	Result     string          `json:"result"`
	ExitCode   int             `json:"exit_code"`
	// Sh is a shell command run in the working directory before the
	// answer, as Claude's work; its output goes to sh-<n>.out.
	Sh string `json:"sh"`
	// ReadImages makes the run look for the images named in the prompt,
	// read each one that lies inside its working folder, and write what it
	// found to images-<n>.json.
	ReadImages bool `json:"read_images"`
	// Hog makes this process take memory until the kernel kills it.
	Hog bool `json:"hog"`
}

type usage struct {
	FiveHour      float64 `json:"five_hour"`
	Week          float64 `json:"week"`
	FiveReset     int64   `json:"five_reset"`
	WeekReset     int64   `json:"week_reset"`
	Status        string  `json:"status"`
	OverageStatus string  `json:"overage_status"`
	UsingOverage  bool    `json:"using_overage"`
	OmitWeek      bool    `json:"omit_week"`
}

func main() {
	home := os.Getenv("HOME")
	if _, err := os.Stat(filepath.Join(home, "fake-claude.json")); err != nil {
		if exe, err := os.Executable(); err == nil {
			home = filepath.Dir(exe)
		}
	}
	var sc script
	if b, err := os.ReadFile(filepath.Join(home, "fake-claude.json")); err == nil {
		json.Unmarshal(b, &sc)
	}
	args := os.Args[1:]
	if len(args) == 1 && args[0] == "--version" {
		fmt.Println("2.1.352 (Claude Code)")
		return
	}
	if len(args) >= 2 && args[0] == "auth" && args[1] == "status" {
		m := sc.AuthMethod
		if m == "" {
			m = "claude.ai"
		}
		st := map[string]any{"loggedIn": true, "authMethod": m, "email": "someone@example.com"}
		switch sc.Email {
		case "":
		case "none":
			delete(st, "email")
		default:
			st["email"] = sc.Email
		}
		b, _ := json.Marshal(st)
		fmt.Println(string(b))
		return
	}

	stdin, _ := io.ReadAll(os.Stdin)
	cwd, _ := os.Getwd()
	logPath := filepath.Join(home, "fake-claude.log")
	prev, _ := os.ReadFile(logPath)
	n := strings.Count(string(prev), "\n")
	entry, _ := json.Marshal(map[string]any{"args": args, "stdin": string(stdin), "env": os.Environ(), "cwd": cwd})
	f, _ := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	f.Write(append(entry, '\n'))
	f.Close()
	os.WriteFile(filepath.Join(home, "fake-claude.pid"), []byte(fmt.Sprint(os.Getpid())), 0o644)

	r := run{Output: json.RawMessage(`{"reply":"ok","summary":"ok","drafts":[]}`)}
	if len(sc.Runs) > 0 {
		r = sc.Runs[min(n, len(sc.Runs)-1)]
	}
	if r.SpawnChild {
		c := exec.Command("sleep", "1000")
		if c.Start() == nil {
			os.WriteFile(filepath.Join(home, "fake-claude-child.pid"), []byte(fmt.Sprint(c.Process.Pid)), 0o644)
		}
	}

	session := ""
	for i, a := range args {
		if (a == "--session-id" || a == "--resume") && i+1 < len(args) {
			session = args[i+1]
		}
	}
	emit := func(v any) { b, _ := json.Marshal(v); os.Stdout.Write(append(b, '\n')) }
	// The init event has the shape Claude Code 2.1.352 sends.
	plugins := []map[string]string{}
	for _, src := range r.Plugins {
		name, market, _ := strings.Cut(src, "@")
		path := "/claude/plugins/cache/" + market + "/" + name
		if market == "builtin" {
			path = "builtin"
		}
		plugins = append(plugins, map[string]string{"name": name, "path": path, "source": src})
	}
	tools := r.Tools
	if tools == nil {
		tools = []string{"Glob", "Grep", "Read"}
		for i, a := range args {
			if a == "--tools" && i+1 < len(args) {
				tools = strings.Split(args[i+1], ",")
			}
		}
		// Like Claude Code 2.1.352: --json-schema adds the tool that
		// returns the answer.
		if slices.Contains(args, "--json-schema") {
			tools = append(tools, "StructuredOutput")
		}
	}
	servers := []map[string]string{}
	for _, s := range r.McpServers {
		servers = append(servers, map[string]string{"name": s, "status": "connected"})
	}
	skills := r.Skills
	if skills == nil {
		skills = []string{}
	}
	emit(map[string]any{"type": "system", "subtype": "init", "session_id": session, "tools": tools,
		"mcp_servers": servers, "plugins": plugins, "skills": skills, "model": "fake"})
	if u := r.Usage; u != nil {
		windows := map[string]any{
			"five_hour": map[string]any{"utilization": u.FiveHour, "resetsAt": u.FiveReset, "status": u.Status},
			"seven_day": map[string]any{"utilization": u.Week, "resetsAt": u.WeekReset, "status": "allowed"},
		}
		if u.OmitWeek {
			delete(windows, "seven_day")
		}
		emit(map[string]any{"type": "rate_limit_event", "rate_limit_info": map[string]any{
			"status": u.Status, "isUsingOverage": u.UsingOverage, "overageStatus": u.OverageStatus,
			"unifiedWindows": windows,
			"usageScopes":    map[string]any{"others": map[string]any{"abc123": map[string]any{"utilization": 1, "at_limit": true}}},
		}})
	}
	if r.ReadImages {
		readImages(home, n, string(stdin), cwd, addDirs(args))
	}
	var shOut []byte
	if r.Sh != "" {
		c := exec.Command("sh", "-c", r.Sh)
		out, _ := c.CombinedOutput()
		os.WriteFile(filepath.Join(home, fmt.Sprintf("sh-%d.out", n)), out, 0o644)
		shOut = out
	}
	if r.Hang {
		for {
			time.Sleep(time.Hour)
		}
	}
	var hog [][]byte
	for r.Hog {
		b := make([]byte, 64<<20)
		for i := range b {
			b[i] = byte(i)
		}
		hog = append(hog, b)
	}
	time.Sleep(time.Duration(r.SleepMS) * time.Millisecond)
	for r.WaitFile != "" {
		if _, err := os.Stat(r.WaitFile); err == nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	out := r.Output
	if bytes.Contains(out, []byte("{{sh}}")) {
		// The command's output, escaped to sit inside a JSON string.
		q, _ := json.Marshal(string(shOut))
		out = bytes.ReplaceAll(out, []byte("{{sh}}"), q[1:len(q)-1])
	}
	if r.ReadFile != "" {
		text := "could not read " + r.ReadFile
		if b, err := os.ReadFile(r.ReadFile); err == nil {
			text = string(b)
		}
		b, _ := json.Marshal(map[string]any{"reply": text, "summary": "read a file", "drafts": []any{}})
		out = b
	}
	for i := 0; i < r.PaddingKB; i++ {
		emit(map[string]any{"type": "assistant", "message": map[string]any{"content": []map[string]string{{"type": "text", "text": strings.Repeat("x", 1000)}}}})
	}
	subtype := r.Subtype
	if subtype == "" {
		subtype = "success"
	}
	res := map[string]any{"type": "result", "subtype": subtype, "is_error": r.IsError, "result": r.Result, "session_id": session}
	if r.APIError != 0 {
		res["api_error_status"] = r.APIError
	}
	if len(out) > 0 && string(out) != "null" {
		res["structured_output"] = out
	}
	emit(res)
	os.Exit(r.ExitCode)
}

// imageSeen is what a fake Claude run found out about one image of the prompt.
type imageSeen struct {
	Message int `json:"message"` // 1-based place of its message in the conversation
	// MessageID is the hub's ID of the message, as the line gives it.
	MessageID int64  `json:"message_id"`
	Text      string `json:"text"` // the first line of that message
	// Feedback is the number of the feedback, for an image of the human's
	// send-back feedback; FeedbackText is that feedback's text.
	// Requirement and Version are set for a reference picture of a
	// requirement version, as its line gives them.
	Requirement  int64  `json:"requirement,omitempty"`
	Version      int    `json:"version,omitempty"`
	Feedback     int    `json:"feedback,omitempty"`
	FeedbackText string `json:"feedback_text,omitempty"`
	Path         string `json:"path,omitempty"`
	Name         string `json:"name"`
	SHA256       string `json:"sha256,omitempty"`
	Size         int    `json:"size,omitempty"`
	// Unavailable is why the prompt calls the image unavailable.
	Unavailable string `json:"unavailable,omitempty"`
	// Error is why a listed file could not be read; Outside says that it
	// lies outside the working folder and the --add-dir folders, so it was
	// not read.
	Error   string `json:"error,omitempty"`
	Outside bool   `json:"outside,omitempty"`
	// Mode and DirMode are the permissions of the file and its folder.
	Mode    int `json:"mode,omitempty"`
	DirMode int `json:"dir_mode,omitempty"`
}

// addDirs are the folders given with --add-dir: every argument after it up
// to the next flag.
func addDirs(args []string) []string {
	var dirs []string
	for i := 0; i < len(args); i++ {
		if args[i] != "--add-dir" {
			continue
		}
		for i+1 < len(args) && !strings.HasPrefix(args[i+1], "--") {
			i++
			dirs = append(dirs, args[i])
		}
	}
	return dirs
}

// readImages reads the prompt's "- Image N of message M: <path or
// unavailable> (original name "x")" lines, the same lines "of R41 version 2"
// under a requirement's version, and the same lines "of feedback
// F" under the human's send-back feedback. Like Claude's restricted file
// tools, it reads only inside its working folder and the --add-dir folders.
func readImages(home string, n int, prompt, cwd string, add []string) {
	var roots []string
	for _, d := range append([]string{cwd}, add...) {
		if r, err := filepath.EvalSymlinks(d); err == nil {
			d = r
		}
		roots = append(roots, d)
	}
	inside := func(real string) bool {
		for _, root := range roots {
			rel, err := filepath.Rel(root, real)
			if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return true
			}
		}
		return false
	}
	seen := []imageSeen{}
	msg, text, wantText := 0, "", false
	inFeedback, fbTexts := false, []string{}
	for _, line := range strings.Split(prompt, "\n") {
		switch {
		case strings.HasPrefix(line, "#") && strings.HasPrefix(strings.TrimLeft(line, "# "), "The human's feedback"):
			inFeedback, fbTexts = true, nil
			continue
		case inFeedback && line == "" && len(fbTexts) > 0, strings.HasPrefix(line, "#"):
			inFeedback = false
			continue
		case strings.HasPrefix(line, "Human (") || strings.HasPrefix(line, "You ("):
			msg++
			wantText = true
			text = ""
			continue
		case wantText:
			text, wantText = line, false
			continue
		case inFeedback && strings.HasPrefix(line, "- ") && !strings.HasPrefix(line, "- Image "):
			fbTexts = append(fbTexts, strings.TrimPrefix(line, "- "))
			continue
		case !strings.HasPrefix(line, "- Image "):
			continue
		}
		_, rest, _ := strings.Cut(line, ": ")
		s := imageSeen{Message: msg, Text: text}
		if strings.Contains(line, " of feedback ") {
			fmt.Sscanf(line, "- Image %d of feedback %d:", new(int), &s.Feedback)
			if s.Feedback >= 1 && s.Feedback <= len(fbTexts) {
				s.FeedbackText = fbTexts[s.Feedback-1]
			}
		} else if strings.Contains(line, " of R") {
			fmt.Sscanf(line, "- Image %d of R%d version %d:", new(int), &s.Requirement, &s.Version)
		} else {
			fmt.Sscanf(line, "- Image %d of message %d:", new(int), &s.MessageID)
		}
		why := ""
		if i := strings.LastIndex(rest, " (original name "); i >= 0 {
			name, after, _ := strings.Cut(rest[i+len(" (original name "):], "): ")
			s.Name, _ = strconv.Unquote(strings.TrimSuffix(name, ")"))
			why = after
			rest = rest[:i]
		}
		if rest == "unavailable" {
			s.Unavailable = strings.TrimSpace(why)
			if s.Unavailable == "" {
				s.Unavailable = "unavailable"
			}
			seen = append(seen, s)
			continue
		}
		s.Path = rest
		real, err := filepath.EvalSymlinks(rest)
		if err == nil && !inside(real) {
			s.Outside = true
			seen = append(seen, s)
			continue
		}
		data, err := os.ReadFile(rest)
		if err != nil {
			s.Error = err.Error()
		} else {
			sum := sha256.Sum256(data)
			s.SHA256, s.Size = hex.EncodeToString(sum[:]), len(data)
			if fi, err := os.Stat(rest); err == nil {
				s.Mode = int(fi.Mode().Perm())
			}
			if fi, err := os.Stat(filepath.Dir(rest)); err == nil {
				s.DirMode = int(fi.Mode().Perm())
			}
		}
		seen = append(seen, s)
	}
	b, _ := json.Marshal(seen)
	os.WriteFile(filepath.Join(home, fmt.Sprintf("images-%d.json", n)), b, 0o644)
}
