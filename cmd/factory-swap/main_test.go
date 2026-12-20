package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// oldWorker asks once for a swap with the given request, and exits 3
// when it runs again.
func oldWorker(req string) string {
	return `#!/bin/sh
if [ "$1" = "--version" ]; then echo "factory-worker 0.6.0 (old)"; exit 0; fi
if [ -z "$FACTORY_SWAP_TRIAL" ] && [ ! -f "$FACTORY_SWAP_DIR/asked" ]; then
  touch "$FACTORY_SWAP_DIR/asked"
  printf '%s' '` + req + `' > "$FACTORY_SWAP_DIR/request.json"
  exit 75
fi
echo old >> "$FACTORY_SWAP_DIR/ran"
exit 3
`
}

func newWorker(version, body string) string {
	return `#!/bin/sh
if [ "$1" = "--version" ]; then echo "factory-worker ` + version + ` (new)"; exit 0; fi
trap 'exit 0' TERM
` + body + `
`
}

func setup(t *testing.T, slots map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for slot, script := range slots {
		if err := os.MkdirAll(filepath.Join(dir, slot), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, slot, program), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func swapRun(t *testing.T, dir string, trial time.Duration) (int, result) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	code := run(ctx, dir, trial, log.New(io.Discard, "", 0))
	var r result
	b, _ := os.ReadFile(filepath.Join(dir, resultFile))
	json.Unmarshal(b, &r)
	return code, r
}

func slotVersion(dir, slot string) string {
	v := workerVersion(dir, slot)
	if f := strings.Fields(v); len(f) >= 2 {
		return f[1]
	}
	return v
}

const updateTo070 = `{"action":"update","version":"0.7.0"}`

// R7: a new worker that is good stays; the old one is kept as previous.
func TestR7_GoodUpdateStays(t *testing.T) {
	dir := setup(t, map[string]string{
		"current": oldWorker(updateTo070),
		"next":    newWorker("0.7.0", `printf 0.7.0 > "$FACTORY_SWAP_TRIAL"; sleep 2; exit 4`),
	})
	code, r := swapRun(t, dir, 10*time.Second)
	if code != 4 || !r.OK || r.Version != "0.7.0" {
		t.Fatalf("code %d, result %+v", code, r)
	}
	if slotVersion(dir, "current") != "0.7.0" || slotVersion(dir, "previous") != "0.6.0" {
		t.Errorf("current %s, previous %s", slotVersion(dir, "current"), slotVersion(dir, "previous"))
	}
}

// R7: a new worker that never reaches the hub is replaced by the old one
// after the trial time, and the old one can read why.
func TestR7_NeverGoodIsPutBack(t *testing.T) {
	dir := setup(t, map[string]string{
		"current": oldWorker(updateTo070),
		"next":    newWorker("0.7.0", `exec sleep 100`),
	})
	start := time.Now()
	code, r := swapRun(t, dir, 2*time.Second)
	if code != 3 || r.OK || r.Action != "update" || !strings.Contains(r.Reason, "within 2s") {
		t.Fatalf("code %d, result %+v", code, r)
	}
	if time.Since(start) > 15*time.Second {
		t.Errorf("took %s", time.Since(start))
	}
	if slotVersion(dir, "current") != "0.6.0" || slotVersion(dir, "failed") != "0.7.0" {
		t.Errorf("current %s, failed %s", slotVersion(dir, "current"), slotVersion(dir, "failed"))
	}
	if _, err := os.Stat(filepath.Join(dir, "ran")); err != nil {
		t.Error("the old worker did not run again")
	}
}

// R7: a new worker that finds a box not ready says why and exits; the old
// one comes back at once.
func TestR7_TrialFailedIsPutBackAtOnce(t *testing.T) {
	dir := setup(t, map[string]string{
		"current": oldWorker(updateTo070),
		"next":    newWorker("0.7.0", `printf 'boxes that were ready are not: project 2' > "$FACTORY_SWAP_DIR/trial-failed"; exit 1`),
	})
	code, r := swapRun(t, dir, time.Minute)
	if code != 3 || r.OK || !strings.Contains(r.Reason, "project 2") {
		t.Fatalf("code %d, result %+v", code, r)
	}
	if slotVersion(dir, "current") != "0.6.0" {
		t.Errorf("current %s", slotVersion(dir, "current"))
	}
}

// A new program with the wrong version is not swapped in.
func TestWrongVersionIsNotSwappedIn(t *testing.T) {
	dir := setup(t, map[string]string{
		"current": oldWorker(updateTo070),
		"next":    newWorker("0.6.9", `exit 0`),
	})
	code, r := swapRun(t, dir, time.Minute)
	if code != 3 || r.OK || !strings.Contains(r.Reason, "not version 0.7.0") {
		t.Fatalf("code %d, result %+v", code, r)
	}
	if slotVersion(dir, "current") != "0.6.0" {
		t.Errorf("current %s", slotVersion(dir, "current"))
	}
}

// RL-18: going back puts the previous worker back; there is no previous
// afterwards.
func TestR6_BackPutsThePreviousWorkerBack(t *testing.T) {
	dir := setup(t, map[string]string{
		"current":  oldWorker(`{"action":"back","version":"0.5.1"}`),
		"previous": newWorker("0.5.1", `exit 5`),
	})
	code, r := swapRun(t, dir, time.Minute)
	if code != 5 || !r.OK || r.Action != "back" {
		t.Fatalf("code %d, result %+v", code, r)
	}
	if slotVersion(dir, "current") != "0.5.1" || slotVersion(dir, "previous") != "none" {
		t.Errorf("current %s, previous %s", slotVersion(dir, "current"), slotVersion(dir, "previous"))
	}
	if err := restore(dir, "again", "back"); err == nil {
		t.Error("a second go back worked without a previous worker")
	}
}

// RL-18: going back puts back only exactly the asked version; an older
// worker in previous/ stays where it is.
func TestR6_BackRefusesAnotherVersion(t *testing.T) {
	dir := setup(t, map[string]string{
		"current":  oldWorker(`{"action":"back","version":"0.5.1"}`),
		"previous": newWorker("0.4.0", `exit 5`),
	})
	code, r := swapRun(t, dir, time.Minute)
	if code != 3 || r.OK || r.Action != "back" || !strings.Contains(r.Reason, "not version 0.5.1") {
		t.Fatalf("code %d, result %+v", code, r)
	}
	if slotVersion(dir, "current") != "0.6.0" || slotVersion(dir, "previous") != "0.4.0" {
		t.Errorf("current %s, previous %s", slotVersion(dir, "current"), slotVersion(dir, "previous"))
	}
}

// A worker that is replaced is never deleted: it goes to kept/ under a
// name with the time and its version; a name that exists stops the swap.
func TestReplacedWorkersAreKept(t *testing.T) {
	dir := setup(t, map[string]string{
		"current":  oldWorker(updateTo070),
		"previous": newWorker("0.5.1", "exit 0"),
		"next":     newWorker("0.7.0", `printf 0.7.0 > "$FACTORY_SWAP_TRIAL"; sleep 2; exit 4`),
	})
	if code, r := swapRun(t, dir, 10*time.Second); code != 4 || !r.OK {
		t.Fatalf("code %d, result %+v", code, r)
	}
	kept, _ := filepath.Glob(filepath.Join(dir, "kept", "*-previous-0.5.1"))
	if len(kept) != 1 || slotVersion(dir, "previous") != "0.6.0" {
		t.Fatalf("kept %v, previous %s", kept, slotVersion(dir, "previous"))
	}
	if err := restore(dir, "test", "back"); err != nil {
		t.Fatal(err)
	}
	if kept, _ := filepath.Glob(filepath.Join(dir, "kept", "*-failed-*")); len(kept) != 0 {
		t.Fatalf("no failed slot existed, but kept %v", kept)
	}
	os.MkdirAll(filepath.Join(dir, "previous"), 0o700)
	os.WriteFile(filepath.Join(dir, "previous", program), []byte(newWorker("0.5.1", "exit 0")), 0o700)
	os.MkdirAll(filepath.Join(dir, "failed"), 0o700)
	os.WriteFile(filepath.Join(dir, "failed", program), []byte(newWorker("0.7.0", "exit 0")), 0o700)
	// The name for this second exists already: the restore stops.
	clash := filepath.Join(dir, "kept", time.Now().UTC().Format("20060102T150405Z")+"-failed-0.7.0")
	os.MkdirAll(clash, 0o700)
	if err := restore(dir, "test", "back"); err == nil || !strings.Contains(err.Error(), "exists") {
		if !strings.HasPrefix(filepath.Base(clash), time.Now().UTC().Format("20060102T150405Z")) {
			t.Skip("the second changed during the test")
		}
		t.Fatalf("restore over a kept name: %v", err)
	}
	if slotVersion(dir, "failed") != "0.7.0" || slotVersion(dir, "previous") != "0.5.1" || slotVersion(dir, "current") != "0.6.0" {
		t.Errorf("slots changed: current %s, previous %s, failed %s", slotVersion(dir, "current"), slotVersion(dir, "previous"), slotVersion(dir, "failed"))
	}
}
