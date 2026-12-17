package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"time"
)

// allowedAuth are the Claude logins that use the subscription (WK-12).
var allowedAuth = map[string]bool{"claude.ai": true, "oauth_token": true}

// CheckAuth runs `claude auth status` in Claude's clean environment and
// returns the login method. Only the method is returned: the status also
// holds the account's email, which is not logged.
func CheckAuth(ctx context.Context, cfg Config) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, cfg.Claude, "auth", "status")
	cmd.Env = cfg.ClaudeEnv
	cmd.Dir = cfg.Dir
	out, err := cmd.Output()
	var st struct {
		LoggedIn   bool   `json:"loggedIn"`
		AuthMethod string `json:"authMethod"`
	}
	if jerr := json.Unmarshal(out, &st); jerr != nil {
		if err == nil {
			err = jerr
		}
		return "", fmt.Errorf("claude auth status failed: %v", err)
	}
	if !st.LoggedIn || !allowedAuth[st.AuthMethod] {
		return st.AuthMethod, fmt.Errorf("claude is logged in with %q; the worker needs a Claude subscription login (claude.ai or oauth_token): run `claude auth login`, or set %s from `claude setup-token`", st.AuthMethod, EnvOAuthToken)
	}
	return st.AuthMethod, nil
}
