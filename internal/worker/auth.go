package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// allowedAuth are the Claude logins that use the subscription (WK-12).
var allowedAuth = map[string]bool{"claude.ai": true, "oauth_token": true}

// Login is what `claude auth status` reported, safe to log.
type Login struct {
	Method string
	// Account says how the account compares with EnvAccount: "matches",
	// "unchecked" (no email reported) or "" (EnvAccount not set).
	Account string
	// Masked is the reported email with most of it hidden, or empty.
	Masked string
}

// CheckAuth runs `claude auth status` in Claude's clean environment. It
// refuses a login that is not a subscription (WK-12), or that belongs to
// another account than EnvAccount (WK-28). Emails are never returned or
// put in an error in full.
func CheckAuth(ctx context.Context, cfg Config) (Login, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, cfg.Claude, "auth", "status")
	cmd.Env = cfg.ClaudeEnv
	cmd.Dir = cfg.Dir
	out, err := cmd.Output()
	var st struct {
		LoggedIn   bool   `json:"loggedIn"`
		AuthMethod string `json:"authMethod"`
		Email      string `json:"email"`
	}
	if jerr := json.Unmarshal(out, &st); jerr != nil {
		if err == nil {
			err = jerr
		}
		return Login{}, fmt.Errorf("claude auth status failed: %v", err)
	}
	l := Login{Method: st.AuthMethod, Masked: maskEmail(st.Email)}
	if !st.LoggedIn || !allowedAuth[st.AuthMethod] {
		return l, fmt.Errorf("claude is logged in with %q; the worker needs a Claude subscription login (claude.ai or oauth_token): run `claude auth login`, or set %s from `claude setup-token`", st.AuthMethod, EnvOAuthToken)
	}
	if cfg.Account == "" {
		return l, nil
	}
	if st.Email == "" {
		l.Account = "unchecked"
		return l, nil
	}
	if !strings.EqualFold(strings.TrimSpace(st.Email), cfg.Account) {
		return l, fmt.Errorf("claude is logged in to another account (%s) than %s (%s); log in with the right account in %s, or fix the setting",
			l.Masked, EnvAccount, maskEmail(cfg.Account), EnvClaudeConfigDir)
	}
	l.Account = "matches"
	return l, nil
}

// maskEmail keeps the first letter of each part of an email:
// "someone@example.com" becomes "s***@e***".
func maskEmail(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	user, domain, ok := strings.Cut(v, "@")
	first := func(s string) string {
		if s == "" {
			return ""
		}
		return string([]rune(s)[:1])
	}
	if !ok {
		return first(user) + "***"
	}
	return first(user) + "***@" + first(domain) + "***"
}
