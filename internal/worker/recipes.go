package worker

// Release recipes (req-release.md, RL-11 to RL-16). This file is on
// factory-hub's never list: the factory must not change it.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// EnvRecipes is the full path of the recipes file. Without it the worker
// takes no release tasks (RL-11).
const EnvRecipes = "FACTORY_WORKER_RECIPES"

// Recipes is the recipes file. Neither the hub nor a repo can change it.
type Recipes struct {
	Projects []Recipe `json:"projects"`
}

// Recipe is one project's release steps. The project ID and the repo
// must both match the claim, as for boxes.
type Recipe struct {
	ProjectID int64  `json:"project_id"`
	Repo      string `json:"repo"`
	// Dir is the folder steps run in, as a full path.
	Dir string `json:"dir"`
	// PassEnv names variables of the worker's own environment that steps
	// get, such as SSH_AUTH_SOCK. Never the worker's token.
	PassEnv []string `json:"pass_env"`
	// Running asks the project which version runs now, such as the hub's
	// health check. Its output must name exactly one version, and that is
	// {previous}; nothing is guessed from tags (RL-12).
	Running *Step `json:"running"`
	// Steps run in order. The worker's own tag step runs before the first
	// step marked deploy or after_tag (RL-13).
	Steps []Step `json:"steps"`
	// Rollback runs with {previous} after a failed deploy, and alone when
	// going back (RL-14, RL-17).
	Rollback []Step `json:"rollback"`
	// UpdateWorker makes the worker update itself after a good release,
	// and go back first when going back (RL-18, RL-20).
	UpdateWorker bool `json:"update_worker"`
	// Go is the go program for the worker's own build (RL-21).
	Go string `json:"go"`
	// Rescue is the command the human runs when the worker could not
	// update itself (RL-22, RL-27).
	Rescue string `json:"rescue"`
}

// Step is one program with fixed arguments (RL-12). Args and Env values
// may hold {version}, {commit}, {previous} and {repo}, the worker's own
// clone of the project.
type Step struct {
	Name string            `json:"name"`
	Run  []string          `json:"run"`
	Env  map[string]string `json:"env"`
	// Timeout is the longest the step may run (default 10m, at most 2h).
	Timeout string `json:"timeout"`
	// Expect is text the output must hold, after fill-ins.
	Expect string `json:"expect"`
	// RetryFor runs the step again every 5 seconds until it passes or
	// this time is up.
	RetryFor string `json:"retry_for"`
	// Deploy marks the step that changes what runs: a failure from here
	// on starts the rollback.
	Deploy bool `json:"deploy"`
	// AfterTag marks a step that needs the new tag, such as waiting for
	// the image it starts. The tag is made just before the first step
	// marked deploy or after_tag (RL-13).
	AfterTag bool `json:"after_tag"`
	// StopOnExit are exit codes that mean the step failed for good, such
	// as a failed image build: no more tries, whatever retry_for says.
	StopOnExit []int `json:"stop_on_exit"`
	// Rescue is the command the human runs when this step failed (RL-27).
	Rescue string `json:"rescue"`

	timeout, retryFor time.Duration
}

var (
	envNameRe = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)
	fillRe    = regexp.MustCompile(`\{[a-z]+\}`)
)

// secretEnv are never passed to a step.
var secretEnv = map[string]bool{EnvToken: true, EnvBoxToken: true, EnvOAuthToken: true, "ANTHROPIC_API_KEY": true, "ANTHROPIC_AUTH_TOKEN": true}

// loadRecipes reads and checks the recipes file. An empty path means
// none.
func loadRecipes(path string) (*Recipes, error) {
	if path == "" {
		return nil, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", EnvRecipes, err)
	}
	var r Recipes
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return nil, fmt.Errorf("%s: %s is not valid: %w", EnvRecipes, path, err)
	}
	if err := r.check(); err != nil {
		return nil, fmt.Errorf("%s: %s: %w", EnvRecipes, path, err)
	}
	return &r, nil
}

func (r *Recipes) check() error {
	seen := map[int64]bool{}
	for i := range r.Projects {
		p := &r.Projects[i]
		at := fmt.Sprintf("projects[%d]", i)
		if p.ProjectID <= 0 || p.Repo == "" {
			return fmt.Errorf("%s needs project_id and repo", at)
		}
		if seen[p.ProjectID] {
			return fmt.Errorf("%s: project %d is listed twice", at, p.ProjectID)
		}
		seen[p.ProjectID] = true
		if !filepath.IsAbs(p.Dir) {
			return fmt.Errorf("%s: dir %q must be a full path", at, p.Dir)
		}
		for _, k := range p.PassEnv {
			if !envNameRe.MatchString(k) || secretEnv[k] {
				return fmt.Errorf("%s: pass_env %q is not allowed", at, k)
			}
		}
		if len(p.Steps) == 0 || len(p.Rollback) == 0 {
			return fmt.Errorf("%s needs steps and rollback steps (RL-14)", at)
		}
		if p.Running == nil {
			return fmt.Errorf("%s needs a running step that says which version runs now (RL-12)", at)
		}
		if err := p.Running.check(at + ".running"); err != nil {
			return err
		}
		if strings.Contains(strings.Join(p.Running.Run, " ")+p.Running.Expect, "{previous}") {
			return fmt.Errorf("%s.running: {previous} is what this step finds out", at)
		}
		for j := range p.Steps {
			if err := p.Steps[j].check(fmt.Sprintf("%s.steps[%d]", at, j)); err != nil {
				return err
			}
		}
		for j := range p.Rollback {
			if err := p.Rollback[j].check(fmt.Sprintf("%s.rollback[%d]", at, j)); err != nil {
				return err
			}
		}
		if p.UpdateWorker && p.Go != "" && !filepath.IsAbs(p.Go) {
			return fmt.Errorf("%s: go %q must be a full path", at, p.Go)
		}
	}
	return nil
}

func (s *Step) check(at string) error {
	if strings.TrimSpace(s.Name) == "" || len(s.Run) == 0 {
		return fmt.Errorf("%s needs name and run", at)
	}
	if !filepath.IsAbs(s.Run[0]) {
		return fmt.Errorf("%s: run[0] %q must be a full path: no step runs in a shell (RL-12)", at, s.Run[0])
	}
	for _, v := range append(append([]string{}, s.Run...), s.Expect) {
		if err := checkFills(v); err != nil {
			return fmt.Errorf("%s: %w", at, err)
		}
	}
	for k, v := range s.Env {
		if !envNameRe.MatchString(k) || secretEnv[k] {
			return fmt.Errorf("%s: env %q is not allowed", at, k)
		}
		if err := checkFills(v); err != nil {
			return fmt.Errorf("%s: %w", at, err)
		}
	}
	var err error
	if s.timeout, err = durationOr(s.Timeout, 10*time.Minute); err != nil || s.timeout < time.Second || s.timeout > 2*time.Hour {
		return fmt.Errorf("%s: timeout %q must be a duration of at most 2h", at, s.Timeout)
	}
	if s.retryFor, err = durationOr(s.RetryFor, 0); err != nil || s.retryFor < 0 || s.retryFor > time.Hour {
		return fmt.Errorf("%s: retry_for %q must be a duration of at most 1h", at, s.RetryFor)
	}
	for _, c := range s.StopOnExit {
		if c < 1 || c > 255 {
			return fmt.Errorf("%s: stop_on_exit %d must be an exit code from 1 to 255", at, c)
		}
	}
	return nil
}

func checkFills(v string) error {
	for _, f := range fillRe.FindAllString(v, -1) {
		switch f {
		case "{version}", "{commit}", "{previous}", "{repo}":
		default:
			return fmt.Errorf("%q is not a fill-in; use {version}, {commit}, {previous} or {repo}", f)
		}
	}
	return nil
}

// recipeFor returns the project's recipe when both the project ID and the
// repo match the claim.
func (r *Recipes) recipeFor(projectID int64, repo string) *Recipe {
	if r == nil {
		return nil
	}
	for i := range r.Projects {
		if p := &r.Projects[i]; p.ProjectID == projectID && p.Repo == repo {
			return p
		}
	}
	return nil
}

// projectIDs are the projects the worker has recipes for, for the claim
// (RL-7).
func (r *Recipes) projectIDs() []int64 {
	if r == nil {
		return nil
	}
	ids := []int64{}
	for _, p := range r.Projects {
		ids = append(ids, p.ProjectID)
	}
	return ids
}

// fills are a release's fill-in values; nothing else from the hub
// reaches a step (RL-8).
type fills struct{ version, commit, previous, repo string }

func (f fills) apply(v string) string {
	return strings.NewReplacer("{version}", f.version, "{commit}", f.commit, "{previous}", f.previous, "{repo}", f.repo).Replace(v)
}
