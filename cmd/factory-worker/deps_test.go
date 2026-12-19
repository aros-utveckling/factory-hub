package main

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// The worker's own packages are protected in a project's protect_paths
// (WK-43), so the factory can't change what runs on the worker machine.
// A new package from this repo in the worker must be added there too.
func TestWorkerImportsOnlyProtectedPackages(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}", ".").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	const mod = "github.com/aros-utveckling/factory-hub/"
	var got []string
	for _, p := range strings.Fields(string(out)) {
		if strings.HasPrefix(p, mod) {
			got = append(got, strings.TrimPrefix(p, mod))
		}
	}
	slices.Sort(got)
	want := []string{"cmd/factory-worker", "internal/clock", "internal/version", "internal/worker"}
	if !slices.Equal(got, want) {
		t.Errorf("factory-worker imports %q from this repo, want %q. Add each new package to protect_paths of this project in the worker's box settings, then update this list.", got, want)
	}
}
