package web

import (
	"strings"
	"testing"
	"time"
)

// mergeAt merges a new epic whose merge commit is the given one.
func (s planSetup) mergeAt(goal, commit string) {
	s.t.Helper()
	s.clk.Advance(time.Second)
	e, last := s.builtEpic(goal)
	s.accept(e, last)
	s.accepted(s.claimNew("merge"), merged(commit))
	s.clk.Advance(time.Second)
}

// The newest commit on the Release page is not the commit of whichever
// test run reported last.
func TestReleaseHead(t *testing.T) {
	headIs := func(t *testing.T, s planSetup, want string, older bool) {
		t.Helper()
		got, err := s.st.Release(s.pid)
		if err != nil {
			t.Fatal(err)
		}
		if got.Head != want {
			t.Errorf("head = %q, want %q", got.Head, want)
		}
		warned := false
		for _, w := range got.Warnings {
			warned = warned || strings.Contains(w, "older commit")
		}
		if warned != older {
			t.Errorf("older commit warning = %v, want %v: %q", warned, older, got.Warnings)
		}
	}

	t.Run("a test run on a known older commit leaves the merge as head", func(t *testing.T) {
		s := newTestedSetup(t)
		old, err := s.st.Release(s.pid)
		if err != nil {
			t.Fatal(err)
		}
		s.mergeAt("Menu", sha('a'))
		s.testedAt(old.Head, results(1, "pass", 2, "pass")...)
		headIs(t, s, sha('a'), true)
	})
	t.Run("a test run claimed before the merge report leaves the merge as head", func(t *testing.T) {
		s := newTestedSetup(t)
		if _, err := s.st.StartTestRun(s.pid, "user:1"); err != nil {
			t.Fatal(err)
		}
		c := s.claimTest(s.wk)
		s.clk.Advance(time.Second)
		s.mergeAt("Menu", sha('a'))
		rep := tested(results(1, "pass")...)
		rep.Commit = sha('9')
		s.accepted(c, rep)
		headIs(t, s, sha('a'), true)
	})
	t.Run("a test run claimed after the merge on a new commit becomes head", func(t *testing.T) {
		s := newTestedSetup(t)
		s.mergeAt("Menu", sha('a'))
		s.testedAt(sha('d'), results(1, "pass", 2, "pass")...)
		headIs(t, s, sha('d'), false)
	})
	t.Run("a test run on the merge commit leaves it as head", func(t *testing.T) {
		s := newTestedSetup(t)
		s.mergeAt("Menu", sha('a'))
		s.testedAt(sha('a'), results(1, "pass", 2, "pass")...)
		headIs(t, s, sha('a'), false)
	})
	t.Run("a project with only test runs has a head", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		if err := s.st.SetTestCommand(s.pid, "npm test", "user:1"); err != nil {
			t.Fatal(err)
		}
		if err := s.st.SetTestWorker(s.pid, s.wid); err != nil {
			t.Fatal(err)
		}
		s.testedAt(sha('e'))
		headIs(t, s, sha('e'), false)
	})
}

func TestReleaseHeadLateRun(t *testing.T) {
	t.Run("a commit first tested by a run claimed too early becomes head by a later run", func(t *testing.T) {
		s := newTestedSetup(t)
		if _, err := s.st.StartTestRun(s.pid, "user:1"); err != nil {
			t.Fatal(err)
		}
		c := s.claimTest(s.wk)
		s.clk.Advance(time.Second)
		s.mergeAt("Menu", sha('a'))
		rep := tested(results(1, "pass")...)
		rep.Commit = sha('9')
		s.accepted(c, rep)
		if got, _ := s.st.Release(s.pid); got.Head != sha('a') {
			t.Fatalf("head = %q, want the merge", got.Head)
		}
		s.testedAt(sha('9'), results(1, "pass", 2, "pass")...)
		if got, _ := s.st.Release(s.pid); got.Head != sha('9') {
			t.Fatalf("head = %q, want %q", got.Head, sha('9'))
		}
	})
}
