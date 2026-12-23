package worker_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/clock"
	"github.com/aros-utveckling/factory-hub/internal/images"
	"github.com/aros-utveckling/factory-hub/internal/store"
	"github.com/aros-utveckling/factory-hub/internal/web"
	"github.com/aros-utveckling/factory-hub/internal/worker"
)

// The worker is tested against the real hub code over HTTP, with a fake
// claude program that spends no usage. The worker package itself never
// imports the hub's packages; only these tests do.

var bins struct{ worker, fakeClaude, fakePodman string }

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "factory-worker-test")
	if err != nil {
		panic(err)
	}
	bins.worker = filepath.Join(dir, "factory-worker")
	bins.fakeClaude = filepath.Join(dir, "claude")
	bins.fakePodman = filepath.Join(dir, "podman")
	for out, pkg := range map[string]string{bins.worker: "../../cmd/factory-worker", bins.fakeClaude: "./fakeclaude", bins.fakePodman: "./fakepodman"} {
		// Static, as both also run inside boxes.
		cmd := exec.Command("go", "build", "-o", out, pkg)
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if b, err := cmd.CombinedOutput(); err != nil {
			panic(fmt.Sprintf("build %s: %v\n%s", pkg, err, b))
		}
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// run is one scripted fake Claude run (see fakeclaude).
type run struct {
	SleepMS    int      `json:"sleep_ms,omitempty"`
	Hang       bool     `json:"hang,omitempty"`
	WaitFile   string   `json:"wait_file,omitempty"`
	Plugins    []string `json:"plugins,omitempty"` // sources, like name@builtin
	Tools      []string `json:"tools,omitempty"`
	McpServers []string `json:"mcp_servers,omitempty"`
	Skills     []string `json:"skills,omitempty"`
	PaddingKB  int      `json:"padding_kb,omitempty"`
	APIError   int      `json:"api_error,omitempty"`
	SpawnChild bool     `json:"spawn_child,omitempty"`
	Usage      *usage   `json:"usage,omitempty"`
	Output     any      `json:"output,omitempty"`
	ReadFile   string   `json:"read_file,omitempty"`
	IsError    bool     `json:"is_error,omitempty"`
	Subtype    string   `json:"subtype,omitempty"`
	Result     string   `json:"result,omitempty"`
	Sh         string   `json:"sh,omitempty"`
	Hog        bool     `json:"hog,omitempty"`
	ReadImages bool     `json:"read_images,omitempty"`
}

type usage struct {
	FiveHour      float64 `json:"five_hour"`
	Week          float64 `json:"week"`
	FiveReset     int64   `json:"five_reset"`
	WeekReset     int64   `json:"week_reset"`
	Status        string  `json:"status"`
	OverageStatus string  `json:"overage_status"`
	UsingOverage  bool    `json:"using_overage"`
	OmitWeek      bool    `json:"omit_week,omitempty"`
}

type draft = worker.Draft
type wtest = worker.Test

var goodDraft = draft{Title: "Boots", Text: "The game boots to its menu.", Priority: 4,
	Tests: []wtest{{Title: "Start", How: "Start the game", Expected: "The menu shows", Kind: "automatic"}}}

func answer(reply string, drafts ...draft) map[string]any {
	if drafts == nil {
		drafts = []draft{}
	}
	return map[string]any{"reply": reply, "summary": "answered", "drafts": drafts}
}

// okUsage is usage well under the caps, resetting later than any test.
func (e *env) okUsage() *usage {
	now := e.clk.Now()
	return &usage{FiveHour: 0.1, Week: 0.2, FiveReset: now.Add(4 * time.Hour).Unix(), WeekReset: now.Add(5 * 24 * time.Hour).Unix(),
		Status: "allowed", OverageStatus: "rejected"}
}

// env is one hub with a project, a worker, an open session and a repo.
type env struct {
	t     *testing.T
	clk   *clock.Fake
	st    *store.Store
	hub   *web.Server
	addr  string
	httpS *http.Server

	pid, wid, sid int64
	token         string
	repo          string // the project's repo, a local git repo
	home          string // fake Claude's HOME: its script and log
	dir           string // the worker's folder
	log           *syncBuf
	browser       *http.Client // the human, signed in; see human()
	imgDir        string       // the hub's image folder
	dataDir       string       // the hub's database folder
}

func newEnv(t *testing.T, runs ...run) *env {
	t.Helper()
	e := &env{t: t, clk: clock.NewFake(time.Now().UTC().Truncate(time.Second)), log: &syncBuf{}}
	e.dataDir = t.TempDir()
	st, err := store.Open(e.dataDir, e.clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.st.Close() }) // the store of the day; restart swaps it
	e.st = st
	imgs, err := images.NewDefault(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e.imgDir = imgs.Dir()
	e.hub = web.New(web.Config{AuthURL: newStubHomeauth(t), ServiceKey: stubKey, ServiceSecret: stubSecret, InsecureCookies: true, Images: imgs}, st)
	e.addr = "127.0.0.1:0"
	e.up()
	t.Cleanup(e.down)

	e.repo = gitRepo(t, map[string]string{"README.md": "hello from the repo\n"})
	e.pid, err = st.CreateProject(store.Project{Name: "game", RepoURL: e.repo, BaseBranch: "main", TestApproach: "unit tests"})
	if err != nil {
		t.Fatal(err)
	}
	e.wid, e.token = e.newWorker("W")
	if e.sid, err = st.OpenSession(e.pid, e.wid); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertUser(1, "me@example.com"); err != nil {
		t.Fatal(err)
	}
	e.home = t.TempDir()
	e.dir = t.TempDir()
	e.script(runs...)
	return e
}

func (e *env) newWorker(name string) (int64, string) {
	e.t.Helper()
	id, token, err := e.st.CreateWorker(name)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.st.SetWorkerAccess(id, nil, []int64{e.pid}); err != nil {
		e.t.Fatal(err)
	}
	return id, token
}

// script sets what the fake Claude does on each call; the last run repeats.
func (e *env) script(runs ...run) { e.scriptIn(e.home, "", runs...) }

func (e *env) scriptIn(home, auth string, runs ...run) { e.scriptAccount(home, auth, "", runs...) }

// scriptAccount also sets the email `claude auth status` reports.
func (e *env) scriptAccount(home, auth, email string, runs ...run) {
	e.t.Helper()
	b, _ := json.Marshal(map[string]any{"auth_method": auth, "email": email, "runs": runs})
	if err := os.WriteFile(filepath.Join(home, "fake-claude.json"), b, 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) up() {
	e.t.Helper()
	ln, err := net.Listen("tcp", e.addr)
	if err != nil {
		e.t.Fatal(err)
	}
	e.addr = ln.Addr().String()
	e.httpS = &http.Server{Handler: e.hub.Handler()}
	go e.httpS.Serve(ln)
}

func (e *env) down() { e.httpS.Close() }

func (e *env) url() string { return "http://" + e.addr }

func (e *env) send(text string) {
	e.t.Helper()
	if _, err := e.st.SendMessage(e.sid, store.UserActor(1), text); err != nil {
		e.t.Fatal(err)
	}
}

// vars is the worker's environment.
func (e *env) vars(extra ...string) map[string]string {
	m := map[string]string{
		worker.EnvHubURL: e.url(), worker.EnvToken: e.token, worker.EnvDir: e.dir,
		worker.EnvClaude: bins.fakeClaude, "HOME": e.home, "PATH": os.Getenv("PATH"),
		worker.EnvClaudeConfigDir: e.home,
	}
	for i := 0; i+1 < len(extra); i += 2 {
		m[extra[i]] = extra[i+1]
	}
	return m
}

func (e *env) config(extra ...string) worker.Config {
	e.t.Helper()
	m := e.vars(extra...)
	cfg, err := worker.ConfigFromEnv(func(k string) string { return m[k] })
	if err != nil {
		e.t.Fatal(err)
	}
	cfg.Tick = 5 * time.Millisecond
	cfg.ClaimWait = 1
	cfg.StopGrace = time.Second
	return cfg
}

// start runs a worker in this process; the returned func stops it and
// waits until it has returned.
func (e *env) start(cfg worker.Config) func() {
	e.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	w := worker.New(cfg, e.clk, newLogger(e.log))
	go func() { done <- w.Run(ctx) }()
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		select {
		case err := <-done:
			if err != nil {
				e.t.Errorf("worker: %v", err)
			}
		case <-time.After(30 * time.Second):
			e.t.Fatal("worker did not stop within 30 seconds")
		}
	}
	e.t.Cleanup(stop)
	return stop
}

// call is one logged fake Claude call.
type call struct {
	Args  []string `json:"args"`
	Stdin string   `json:"stdin"`
	Env   []string `json:"env"`
	Cwd   string   `json:"cwd"`
}

func (c call) arg(name string) string {
	for i, a := range c.Args {
		if a == name && i+1 < len(c.Args) {
			return c.Args[i+1]
		}
	}
	return ""
}

func (c call) has(name string) bool {
	for _, a := range c.Args {
		if a == name {
			return true
		}
	}
	return false
}

func callsIn(home string) []call {
	f, err := os.Open(filepath.Join(home, "fake-claude.log"))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []call
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var c call
		json.Unmarshal(sc.Bytes(), &c)
		out = append(out, c)
	}
	return out
}

func (e *env) calls() []call { return callsIn(e.home) }

// gate is a file a fake Claude run can wait for; release creates it.
func (e *env) gate() string { return filepath.Join(e.home, "go") }

func (e *env) release() {
	e.t.Helper()
	if err := os.WriteFile(e.gate(), nil, 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) claudeStarted() bool { return len(e.calls()) > 0 }

func (e *env) claudePID() int { return readPID(e.t, filepath.Join(e.home, "fake-claude.pid")) }

// waitFor polls cond in real time.
func (e *env) waitFor(what string, d time.Duration, cond func() bool) {
	e.t.Helper()
	end := time.Now().Add(d)
	for !cond() {
		if time.Now().After(end) {
			e.t.Fatalf("timed out waiting for %s\nworker log:\n%s", what, e.log.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// advanceUntil moves the fake clock in steps until cond holds, and fails
// when that takes longer than limit on the fake clock.
func (e *env) advanceUntil(what string, step, limit time.Duration, cond func() bool) time.Duration {
	e.t.Helper()
	var moved time.Duration
	var over time.Time // when the fake limit was reached; the worker gets 10 real seconds more, as under -race
	for !cond() {
		if moved > limit {
			if over.IsZero() {
				over = time.Now()
			}
			if time.Since(over) > 10*time.Second {
				e.t.Fatalf("%s did not happen within %s\nworker log:\n%s", what, limit, e.log.String())
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}
		e.clk.Advance(step)
		moved += step
		time.Sleep(15 * time.Millisecond)
	}
	return moved
}

// lastTask is the session's newest write task; zero when there is none.
func (e *env) lastTask() store.Task {
	ts, _ := e.st.Tasks(e.pid)
	var last store.Task
	for _, t := range ts {
		if t.ID > last.ID {
			last = t
		}
	}
	return last
}

func (e *env) runs(taskID int64) []store.Run {
	rs, _ := e.st.Runs(taskID)
	return rs
}

// lastRun is the newest run of the newest task; zero when there is none.
func (e *env) lastRun() store.Run {
	var last store.Run
	for _, r := range e.runs(e.lastTask().ID) {
		if r.ID > last.ID {
			last = r
		}
	}
	return last
}

// replies are the worker's messages in the session.
func (e *env) replies() []string {
	e.t.Helper()
	ms, err := e.st.Messages(e.sid)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for _, m := range ms {
		if m.Author == "worker" {
			out = append(out, m.Text)
		}
	}
	return out
}

func (e *env) taskState() string { return e.lastTask().State }

func gitRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	for name, text := range files {
		p := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "first")
	return dir
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "protocol.file.allow=always"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// proc is the worker program running as its own process.
type proc struct {
	cmd *exec.Cmd
	out *syncBuf
}

func (e *env) startBinary(extra ...string) *proc {
	e.t.Helper()
	var env []string
	for k, v := range e.vars(extra...) {
		env = append(env, k+"="+v)
	}
	p := &proc{cmd: exec.Command(bins.worker), out: &syncBuf{}}
	p.cmd.Env = env
	p.cmd.Stdout, p.cmd.Stderr = p.out, p.out
	if err := p.cmd.Start(); err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() {
		if p.cmd.ProcessState == nil {
			p.cmd.Process.Kill()
			p.cmd.Wait()
		}
	})
	return p
}

// alive tells whether a process exists and is not a zombie.
func alive(pid int) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	s := string(b)
	i := strings.LastIndex(s, ")")
	return i < 0 || i+2 >= len(s) || s[i+2] != 'Z'
}

func readPID(t *testing.T, path string) int {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return n
}

type syncBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func newLogger(w io.Writer) *log.Logger { return log.New(w, "", log.LstdFlags|log.Lmicroseconds) }

// restart stops the hub, closes its store and starts a new hub on the same
// database folder and image folder path. The new hub listens on a new
// address, and the human has to sign in again. Stop the worker first.
func (e *env) restart() {
	e.t.Helper()
	e.down()
	if err := e.st.Close(); err != nil {
		e.t.Fatal(err)
	}
	st, err := store.Open(e.dataDir, e.clk)
	if err != nil {
		e.t.Fatal(err)
	}
	e.st = st // the cleanup closes this one
	imgs := images.New(e.imgDir)
	e.hub = web.New(web.Config{AuthURL: newStubHomeauth(e.t), ServiceKey: stubKey, ServiceSecret: stubSecret, InsecureCookies: true, Images: imgs}, st)
	e.addr = "127.0.0.1:0"
	e.up()
	e.browser = nil
}
