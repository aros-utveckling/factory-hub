// Package worker is factory-worker: it claims tasks from the hub, runs
// Claude Code on them and reports back (reqs/req-worker.md). It talks to
// the hub only over its public HTTP API and never imports the hub's code.
package worker

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Environment variables the worker reads (WK-1).
const (
	EnvHubURL  = "FACTORY_WORKER_HUB_URL"
	EnvToken   = "FACTORY_WORKER_TOKEN"
	EnvDir     = "FACTORY_WORKER_DIR"
	EnvCap5h   = "FACTORY_WORKER_CAP_5H"
	EnvCapWeek = "FACTORY_WORKER_CAP_WEEK"
	// EnvPaceAhead is how many percentage points AI tasks may run ahead
	// of the weekly pace (WK-18).
	EnvPaceAhead = "FACTORY_WORKER_PACE_AHEAD"
	EnvRunLimit  = "FACTORY_WORKER_RUN_LIMIT"
	EnvModel     = "FACTORY_WORKER_MODEL"
	EnvClaude    = "FACTORY_WORKER_CLAUDE"
	// EnvAccount is the email of the Claude account the worker must use.
	EnvAccount = "FACTORY_WORKER_ACCOUNT"
	// EnvClaudeConfigDir is Claude Code's own folder for its login and
	// settings. It must be set, so the machine's default login is never
	// used (WK-28).
	EnvClaudeConfigDir = "CLAUDE_CONFIG_DIR"
	// EnvOAuthToken is Claude Code's own long-lived login token. It is
	// passed to Claude when set, and never logged.
	EnvOAuthToken = "CLAUDE_CODE_OAUTH_TOKEN"
)

// apiKeyVars bill per token; the worker refuses to start when one is set
// (WK-12).
var apiKeyVars = []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN"}

// Config is the worker's local settings. The hub cannot change them.
type Config struct {
	HubURL     string
	Token      string
	Dir        string
	Cap5h      float64 // share of the 5-hour limit, 0..1
	CapWeek    float64 // share of the weekly limit, 0..1
	PaceAhead  float64 // share AI tasks may run ahead of the weekly pace, 0..1
	RunLimit   time.Duration
	Model      string
	Claude     string // the claude program
	OAuthToken string
	// ClaudeConfigDir is the folder with the worker's own Claude login.
	ClaudeConfigDir string
	// BoxToken is the Claude login for boxes; it never reaches a host
	// process (WK-36).
	BoxToken string
	// Boxes are the box settings, or nil for no build tasks.
	Boxes *BoxSettings
	// Podman is the podman program. Self is this factory-worker program,
	// mounted read-only in each box as box-init.
	Podman string
	Self   string
	// Account is the expected Claude account email, or empty.
	Account string
	// Recipes are the release recipes, or nil for no release tasks
	// (RL-11).
	Recipes *Recipes
	// SwapDir is factory-swap's folder when it started the worker;
	// SwapTrial the file to write once a new worker is good (RL-23).
	SwapDir   string
	SwapTrial string

	// ClaudeEnv is the whole environment Claude runs with. It is built
	// from nothing, so the worker's token never reaches Claude (WK-13).
	ClaudeEnv []string
	// Guard, when set, is a program that starts Claude and kills it and
	// its children if the worker dies (see cmd/factory-worker).
	Guard []string

	// Tick is how often waits look at the clock. Tests make it short.
	Tick time.Duration
	// MaxBackoff caps the pause between tries when the hub is down (WK-6).
	MaxBackoff time.Duration
	// ClaimWait is how long one claim waits for work, in seconds.
	ClaimWait int
	// StopGrace is how long a stopping worker keeps trying to give back.
	StopGrace time.Duration
}

// ConfigFromEnv reads and checks the settings. The error names the
// setting that is missing or invalid.
func ConfigFromEnv(getenv func(string) string) (Config, error) {
	for _, k := range apiKeyVars {
		if getenv(k) != "" {
			return Config{}, fmt.Errorf("%s is set: the worker runs Claude on the Claude subscription only and refuses to start so that nothing is billed per token; unset it", k)
		}
	}
	c := Config{
		HubURL:          strings.TrimRight(getenv(EnvHubURL), "/"),
		Token:           getenv(EnvToken),
		Dir:             getenv(EnvDir),
		Cap5h:           0.9,
		CapWeek:         0.9,
		RunLimit:        60 * time.Minute,
		Model:           getenv(EnvModel),
		Claude:          getenv(EnvClaude),
		OAuthToken:      getenv(EnvOAuthToken),
		ClaudeConfigDir: getenv(EnvClaudeConfigDir),
		Account:         strings.TrimSpace(getenv(EnvAccount)),
		BoxToken:        strings.TrimSpace(getenv(EnvBoxToken)),
		Podman:          getenv(EnvPodman),
		Tick:            time.Second,
		MaxBackoff:      time.Minute,
		ClaimWait:       30,
		StopGrace:       15 * time.Second,
	}
	if c.HubURL == "" {
		return c, fmt.Errorf("%s is not set: give the hub's address, for example https://hub.example.com", EnvHubURL)
	}
	if err := checkHubURL(c.HubURL); err != nil {
		return c, fmt.Errorf("%s: %w", EnvHubURL, err)
	}
	if c.Token == "" {
		return c, fmt.Errorf("%s is not set: give the worker token shown when the worker was created on the hub", EnvToken)
	}
	if c.Dir == "" {
		return c, fmt.Errorf("%s is not set: give a folder for the worker's clones and state", EnvDir)
	}
	if err := checkConfigDir(c.ClaudeConfigDir); err != nil {
		return c, fmt.Errorf("%s %w; it must name the folder with the worker's own Claude login, so this machine's default login is never used", EnvClaudeConfigDir, err)
	}
	if c.Account != "" && !strings.Contains(c.Account, "@") {
		return c, fmt.Errorf("%s is not an email address; give the email of the Claude account the worker must use, or leave it unset", EnvAccount)
	}
	var err error
	if c.Cap5h, err = percent(getenv, EnvCap5h, 90); err != nil {
		return c, err
	}
	if c.CapWeek, err = percent(getenv, EnvCapWeek, 90); err != nil {
		return c, err
	}
	if c.PaceAhead, err = paceAhead(getenv(EnvPaceAhead)); err != nil {
		return c, err
	}
	if v := getenv(EnvRunLimit); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Minute {
			return c, fmt.Errorf("%s=%q is invalid: give a duration of at least 1m, for example 60m", EnvRunLimit, v)
		}
		c.RunLimit = d
	}
	if c.Claude == "" {
		c.Claude = "claude"
	}
	if c.Podman == "" {
		c.Podman = "podman"
	}
	if c.Boxes, err = loadBoxSettings(getenv(EnvBoxes)); err != nil {
		return c, err
	}
	if c.Recipes, err = loadRecipes(getenv(EnvRecipes)); err != nil {
		return c, err
	}
	c.SwapDir, c.SwapTrial = getenv(EnvSwapDir), getenv(EnvSwapTrial)
	if c.SwapDir != "" && !filepath.IsAbs(c.SwapDir) {
		return c, fmt.Errorf("%s=%q must be a full path", EnvSwapDir, c.SwapDir)
	}
	if c.BoxToken != "" && c.BoxToken == c.OAuthToken {
		return c, fmt.Errorf("%s is the same as %s: give boxes their own token from claude setup-token, so it can be removed alone", EnvBoxToken, EnvOAuthToken)
	}
	c.ClaudeEnv = claudeEnv(getenv, c.OAuthToken)
	return c, nil
}

// checkConfigDir accepts an existing folder given as a full path. The
// error starts with what is wrong, to follow the setting's name.
func checkConfigDir(v string) error {
	if v == "" {
		return fmt.Errorf("is not set")
	}
	if !filepath.IsAbs(v) {
		return fmt.Errorf("is %q, which is not a full path", v)
	}
	fi, err := os.Stat(v)
	if err != nil {
		return fmt.Errorf("is %q, which does not exist", v)
	}
	if !fi.IsDir() {
		return fmt.Errorf("is %q, which is not a folder", v)
	}
	return nil
}

// checkHubURL accepts https, and plain http only on this machine.
func checkHubURL(v string) error {
	u, err := url.Parse(v)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%q is not a URL", v)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		host := u.Hostname()
		if host == "localhost" {
			return nil
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return nil
		}
		return fmt.Errorf("%q uses plain http; use https, or http only for localhost", v)
	}
	return fmt.Errorf("%q must start with https://", v)
}

func percent(getenv func(string) string, key string, def int) (float64, error) {
	v := getenv(key)
	if v == "" {
		return float64(def) / 100, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > 100 {
		return 0, fmt.Errorf("%s=%q is invalid: give a whole percentage from 1 to 100", key, v)
	}
	return float64(n) / 100, nil
}

// paceAhead reads the slack ahead of the weekly pace: whole percentage
// points from 0 (none) to 100, 25 when unset.
func paceAhead(v string) (float64, error) {
	if v == "" {
		return 0.25, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || n > 100 {
		return 0, fmt.Errorf("%s=%q is invalid: give whole percentage points from 0 to 100", EnvPaceAhead, v)
	}
	return float64(n) / 100, nil
}

// claudeEnv builds Claude's environment from nothing: enough to find its
// program and its login, and no worker settings.
func claudeEnv(getenv func(string) string, oauth string) []string {
	var env []string
	for _, k := range []string{"HOME", "PATH", "LANG", "TZ", "CLAUDE_CONFIG_DIR"} {
		if v := getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	if oauth != "" {
		env = append(env, EnvOAuthToken+"="+oauth)
	}
	return env
}
