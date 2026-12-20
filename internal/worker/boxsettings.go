package worker

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path"
	"regexp"
	"strings"
	"time"
)

// Settings for build runs in a box (reqs/req-worker-build.md).
const (
	// EnvBoxToken is the Claude login for boxes, from "claude setup-token".
	// Only box-init gets it, on its stdin; host runs never see it (WK-36).
	EnvBoxToken = "FACTORY_WORKER_BOX_TOKEN"
	// EnvBoxes is the full path of the box settings file. Without it the
	// worker does not ask for build tasks.
	EnvBoxes = "FACTORY_WORKER_BOXES"
	// EnvPodman is the podman program (default: podman).
	EnvPodman = "FACTORY_WORKER_PODMAN"
)

// claudeHosts are the hosts Claude itself needs in a box, with
// CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC set (WK-32).
var claudeHosts = []string{"api.anthropic.com"}

// BoxSettings is the box settings file. Neither the hub nor a repo can
// change it (WK-32, WK-33, WK-37, WK-43).
type BoxSettings struct {
	Limits   BoxLimits    `json:"limits"`
	Projects []ProjectBox `json:"projects"`
}

// BoxLimits apply to every box (WK-33). Sizes are podman sizes, like 6g.
type BoxLimits struct {
	Memory    string  `json:"memory"`    // all memory, tmpfs included
	CPUs      float64 `json:"cpus"`      // processors
	Processes int     `json:"processes"` // most processes at once
	Workspace string  `json:"workspace"` // the workspace's disk
	Home      string  `json:"home"`      // the box user's home folder
	Tmp       string  `json:"tmp"`       // /tmp
	Shm       string  `json:"shm"`       // shared memory, for browsers
	BundleMB  int     `json:"bundle_mb"` // largest work bundle the worker takes from a box
	SaveEvery string  `json:"save_every"`
	TestLimit string  `json:"test_limit"`
	// The box of a test run (WK-53) has its own memory and processors, as
	// it runs beside a build box. A full snake run peaked at 2.2 GB with
	// 4 processors; with 2, timing tests failed.
	TestMemory   string  `json:"test_memory"`
	TestCPUs     float64 `json:"test_cpus"`
	TestRunLimit string  `json:"test_run_limit"`

	saveEvery, testLimit, testRunLimit time.Duration
}

// ProjectBox is one project's box. The project ID and the repo must
// both match the claim, so the hub can't move these settings to
// another project.
type ProjectBox struct {
	ProjectID int64  `json:"project_id"`
	Repo      string `json:"repo"`
	// Image is the image by digest: name@sha256:... (WK-37).
	Image string `json:"image"`
	// AllowHosts are the hosts the box may reach on port 443, besides
	// Claude's own (WK-32).
	AllowHosts []string `json:"allow_hosts"`
	// AllowPaths are protected paths the human allows work to change
	// (WK-43), as listed by protectedPath.
	AllowPaths []string `json:"allow_paths"`
	// NeverPaths are files and folders, from the repo root, that work
	// must never change, even when AllowPaths covers them (WK-43, RL-28).
	NeverPaths []string `json:"never_paths"`
	// AskPaths may change on an epic branch, and reach the base branch
	// only with the human's approval of that commit (RL-28 to RL-31). A
	// path on both lists counts as never.
	AskPaths []string `json:"ask_paths"`
	// ProtectPaths is the old single list; it counts as never (RL-28).
	ProtectPaths []string `json:"protect_paths"`
	// Tools are checked at start and named in the role prompt with the
	// version their check prints (WK-37).
	Tools []BoxTool `json:"tools"`
	// Notes go to Claude in the role prompt as they are.
	Notes string `json:"notes"`
	// Claude is the claude program in the image (default: claude).
	Claude string `json:"claude"`
	// TestMount is for the worker's own tests only: a host folder mounted
	// at /opt/fake in Claude's box. Never set it on a real worker.
	TestMount string `json:"test_mount"`
}

// BoxTool is a tool in a project's image. Capability, when set, is the
// hub capability that needs it.
type BoxTool struct {
	Name       string `json:"name"`
	Check      string `json:"check"`
	Capability string `json:"capability,omitempty"`
}

var (
	digestRef = regexp.MustCompile(`^[a-z0-9][a-z0-9._/:-]*@sha256:[0-9a-f]{64}$`)
	sizeRe    = regexp.MustCompile(`^[1-9][0-9]*[kmg]$`)
	hostRe    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)
)

// loadBoxSettings reads and checks the box settings file. An empty path
// means no boxes.
func loadBoxSettings(path string) (*BoxSettings, error) {
	if path == "" {
		return nil, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", EnvBoxes, err)
	}
	var s BoxSettings
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("%s: %s is not valid: %w", EnvBoxes, path, err)
	}
	if err := s.check(); err != nil {
		return nil, fmt.Errorf("%s: %s: %w", EnvBoxes, path, err)
	}
	return &s, nil
}

func (s *BoxSettings) check() error {
	l := &s.Limits
	defSize := func(v *string, def, name string) error {
		if *v == "" {
			*v = def
		}
		if !sizeRe.MatchString(*v) {
			return fmt.Errorf("limits.%s %q must be a size like 2g", name, *v)
		}
		return nil
	}
	for _, d := range []struct {
		v         *string
		def, name string
	}{{&l.Memory, "6g", "memory"}, {&l.TestMemory, "4g", "test_memory"}, {&l.Workspace, "2g", "workspace"}, {&l.Home, "1g", "home"}, {&l.Tmp, "1g", "tmp"}, {&l.Shm, "1g", "shm"}} {
		if err := defSize(d.v, d.def, d.name); err != nil {
			return err
		}
	}
	if l.CPUs == 0 {
		l.CPUs = 4
	}
	if l.TestCPUs == 0 {
		l.TestCPUs = 4
	}
	if l.Processes == 0 {
		l.Processes = 1024
	}
	if l.BundleMB == 0 {
		l.BundleMB = 50
	}
	if l.CPUs < 0.5 || l.TestCPUs < 0.5 || l.Processes < 64 || l.BundleMB < 1 {
		return fmt.Errorf("limits: cpus must be at least 0.5, processes at least 64 and bundle_mb at least 1")
	}
	var err error
	if l.saveEvery, err = durationOr(l.SaveEvery, 5*time.Minute); err != nil || l.saveEvery > 5*time.Minute || l.saveEvery < time.Second {
		return fmt.Errorf("limits.save_every %q must be a duration of at most 5m", l.SaveEvery)
	}
	if l.testLimit, err = durationOr(l.TestLimit, 10*time.Minute); err != nil || l.testLimit > 10*time.Minute || l.testLimit < time.Second {
		return fmt.Errorf("limits.test_limit %q must be a duration of at most 10m", l.TestLimit)
	}
	if l.testRunLimit, err = durationOr(l.TestRunLimit, time.Hour); err != nil || l.testRunLimit > 6*time.Hour || l.testRunLimit < time.Second {
		return fmt.Errorf("limits.test_run_limit %q must be a duration of at most 6h", l.TestRunLimit)
	}
	seen := map[int64]bool{}
	for i := range s.Projects {
		p := &s.Projects[i]
		at := fmt.Sprintf("projects[%d]", i)
		if p.ProjectID <= 0 || p.Repo == "" {
			return fmt.Errorf("%s needs project_id and repo", at)
		}
		if seen[p.ProjectID] {
			return fmt.Errorf("%s: project %d is listed twice", at, p.ProjectID)
		}
		seen[p.ProjectID] = true
		if !digestRef.MatchString(p.Image) {
			return fmt.Errorf("%s: image %q must be fixed by digest, like name@sha256:<64 hex>", at, p.Image)
		}
		for j, h := range p.AllowHosts {
			h = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(h), "."))
			if net.ParseIP(h) != nil || !hostRe.MatchString(h) {
				return fmt.Errorf("%s: allow_hosts %q must be a host name, without port or wildcard", at, h)
			}
			p.AllowHosts[j] = h
		}
		for _, a := range p.AllowPaths {
			if strings.TrimSpace(a) == "" {
				return fmt.Errorf("%s: allow_paths has an empty entry", at)
			}
		}
		for _, l := range []struct {
			name  string
			paths []string
		}{{"never_paths", p.NeverPaths}, {"ask_paths", p.AskPaths}, {"protect_paths", p.ProtectPaths}} {
			for j, a := range l.paths {
				c := path.Clean(strings.TrimSpace(a))
				if strings.TrimSpace(a) == "" || c == "." || strings.HasPrefix(c, "/") || c == ".." || strings.HasPrefix(c, "../") {
					return fmt.Errorf("%s: %s %q must be a path inside the repo, like internal/worker", at, l.name, a)
				}
				l.paths[j] = c
			}
		}
		p.NeverPaths = append(p.NeverPaths, p.ProtectPaths...)
		p.ProtectPaths = nil
		for _, t := range p.Tools {
			if t.Name == "" || t.Check == "" {
				return fmt.Errorf("%s: every tool needs name and check", at)
			}
		}
		if p.Claude == "" {
			p.Claude = "claude"
		}
	}
	return nil
}

func durationOr(v string, def time.Duration) (time.Duration, error) {
	if v == "" {
		return def, nil
	}
	return time.ParseDuration(v)
}

// boxFor returns the project's box settings when both the project ID and
// the repo match the claim.
func (s *BoxSettings) boxFor(projectID int64, repo string) *ProjectBox {
	if s == nil {
		return nil
	}
	for i := range s.Projects {
		if p := &s.Projects[i]; p.ProjectID == projectID && p.Repo == repo {
			return p
		}
	}
	return nil
}
