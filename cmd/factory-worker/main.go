package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/aros-utveckling/factory-hub/internal/clock"
	"github.com/aros-utveckling/factory-hub/internal/version"
	"github.com/aros-utveckling/factory-hub/internal/worker"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == worker.GuardArg {
		worker.Guard(os.Args[2:])
		return
	}
	if len(os.Args) > 1 && os.Args[1] == worker.BoxInitArg {
		worker.BoxInit(os.Args[2:]) // inside a box only
		return
	}
	err := run()
	switch {
	case errors.Is(err, worker.ErrSwap):
		os.Exit(worker.SwapExit) // factory-swap reads its request.json
	case err != nil:
		log.Fatalf("factory-worker: %v", err)
	}
}

func run() error {
	for _, arg := range os.Args[1:] {
		switch arg {
		case "--version", "-v":
			fmt.Printf("factory-worker %s (%s)\n", version.Version, version.Commit)
			return nil
		case "--help", "-h":
			printUsage()
			return nil
		default:
			return fmt.Errorf("unknown argument %q\nrun factory-worker --help for usage", arg)
		}
	}

	// The hub sets the limits; the old local settings are hidden (R25).
	getenv, ignored := worker.IgnoreLimitSettings(os.Getenv)
	if len(ignored) > 0 {
		log.Printf("ignored settings: %s; the hub sets the limits on the worker's page", strings.Join(ignored, ", "))
	}
	cfg, err := worker.ConfigFromEnv(getenv)
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find own program: %w", err)
	}
	cfg.Guard = []string{self, worker.GuardArg}
	cfg.Self = self
	// The worker keeps its secrets in cfg; no child gets them from here.
	for _, k := range []string{worker.EnvToken, worker.EnvBoxToken, worker.EnvOAuthToken} {
		os.Unsetenv(k)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	log.Printf("factory-worker %s (%s) starting; hub %s, folder %s", version.Version, version.Commit, cfg.HubURL, cfg.Dir)
	return worker.Run(ctx, cfg, clock.Real{})
}

func printUsage() {
	fmt.Fprintf(os.Stdout, `factory-worker - claims tasks from factory-hub and runs Claude Code on them

Usage:
  factory-worker [--version]

Settings, all from the environment:
  %-26s hub address; https, or http only for localhost (required)
  %-26s this worker's token from the hub (required)
  %-26s folder for clones and state (required)
  %-26s longest Claude run, as a duration (default 60m)
  %-26s Claude model (default: Claude's own default)
  %-26s the claude program (default: claude)
  %-26s Claude login token from "claude setup-token" (optional)
  %-26s Claude login token for boxes only, from "claude setup-token"
  %-26s full path of the box settings file; without it, no build tasks
  %-26s the podman program (default: podman)
  %-26s full path of the release recipes file; without it, no releases
  %-26s set by factory-swap: its folder; without it, no self-update

The hub sets the pace slack and the usage caps on the worker's page. The old
settings FACTORY_WORKER_PACE_AHEAD, FACTORY_WORKER_CAP_WEEK and
FACTORY_WORKER_CAP_5H are ignored.

The worker refuses to start if ANTHROPIC_API_KEY or ANTHROPIC_AUTH_TOKEN is
set, or if Claude is not logged in with a subscription.
`, worker.EnvHubURL, worker.EnvToken, worker.EnvDir,
		worker.EnvRunLimit, worker.EnvModel, worker.EnvClaude, worker.EnvOAuthToken, worker.EnvBoxToken, worker.EnvBoxes, worker.EnvPodman,
		worker.EnvRecipes, worker.EnvSwapDir)
}
