package web

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

// passing reports a pass for each of the first n tests.
func passing(n int) []fakeworker.Result {
	var pairs []any
	for i := 1; i <= n; i++ {
		pairs = append(pairs, i, "pass")
	}
	return results(pairs...)
}

var releasedOK = fakeworker.Report{Outcome: "success", Summary: "released", Previous: "0.5.1", PreviousCommit: sha('9')}

// releasedSetup is a project whose first release, 0.5.2 on commit a, was
// made by the human. One epic is merged, so one test exists.
func releasedSetup(t *testing.T) planSetup {
	t.Helper()
	s := newTestedSetup(t)
	s.testedAt(sha('a'), passing(1)...)
	s.mustPost("/projects/"+itoa(s.pid)+"/release", url.Values{"commit": {sha('a')}, "version": {"0.5.2"}})
	s.releaseDone(releasedOK)
	s.clk.Advance(time.Second)
	return s
}

func (s planSetup) releases() []store.Release {
	s.t.Helper()
	p, err := s.st.Release(s.pid)
	if err != nil {
		s.t.Fatal(err)
	}
	return p.Releases
}

func (s planSetup) wantReleases(n int, when string) {
	s.t.Helper()
	if got := s.releases(); len(got) != n {
		s.t.Fatalf("%s: %d releases, want %d: %+v", when, len(got), n, got)
	}
}

// wantAuto checks that the newest release is the setting's, as given.
func (s planSetup) wantAuto(version, commit string) {
	s.t.Helper()
	rs := s.releases()
	if len(rs) == 0 || rs[0].Version != version || rs[0].Commit != commit || rs[0].CreatedBy != store.SettingActor || rs[0].GoingBack {
		s.t.Fatalf("newest release %+v, want automatic %s on %.10s", rs, version, commit)
	}
}

func (s planSetup) wantPage(parts ...string) {
	s.t.Helper()
	body := s.get("/release").Body.String()
	for _, p := range parts {
		if !strings.Contains(body, p) {
			s.t.Errorf("the Release page lacks %q:\n%s", p, body)
		}
	}
}

func (s planSetup) failRelease() {
	s.t.Helper()
	s.releaseDone(fakeworker.Report{Outcome: "failure", Summary: "deploy failed",
		Steps: []fakeworker.Step{{Name: "deploy", Outcome: "fail", Rescue: "make rescue"}}, Rescue: "make rescue"})
	s.clk.Advance(time.Second)
}

func TestAutoRelease(t *testing.T) {
	t.Run("T168: passed tests start a release", func(t *testing.T) {
		s := releasedSetup(t)
		s.tick("release")
		s.mergeAt("Menu", sha('b'))
		s.wantReleases(1, "before the test run")
		s.testedAt(sha('b'), passing(2)...)
		s.wantReleases(2, "after the test run")
		s.wantAuto("0.6.0", sha('b'))
		if open, _ := s.st.Release(s.pid); open.Open == nil || open.Open.TaskState != store.TaskReady {
			t.Fatalf("open release: %+v", open.Open)
		}
		s.wantPage("Automatic release")
	})

	t.Run("a test on a merge commit waits for the merge report", func(t *testing.T) {
		s := releasedSetup(t)
		s.tick("release")
		s.clk.Advance(time.Second)
		e, last := s.builtEpic("Menu")
		s.accept(e, last)
		c := s.claimNew("merge")
		s.clk.Advance(time.Second)
		s.testedAt(sha('b'), passing(2)...)
		s.wantReleases(1, "before the merge report")
		s.wantPage("A merge or fix is not finished", "merge task #")
		s.accepted(c, merged(sha('b')))
		s.wantReleases(2, "after the merge report")
		s.wantAuto("0.6.0", sha('b'))
	})

	t.Run("T169: no release without passed tests on the newest commit", func(t *testing.T) {
		s := releasedSetup(t)
		s.tick("release")
		s.mergeAt("Menu", sha('b'))
		s.testedAt(sha('b'), results(1, "fail", 2, "pass")...)
		s.wantReleases(1, "after a failed test")
		s.wantPage("1 failed and 0 blocked")
		s.testedAt(sha('a'), passing(2)...)
		s.wantReleases(1, "after a pass on an older commit")
		s.wantPage("The newest commit has no passed test run yet")
	})

	t.Run("T170: nothing new means no release", func(t *testing.T) {
		s := releasedSetup(t)
		s.tick("release")
		s.testedAt(sha('a'), passing(1)...)
		s.wantReleases(1, "after a pass")
		s.wantPage("No epic or fix has been merged since the last release")
	})

	t.Run("T171: stopped after a failure", func(t *testing.T) {
		s := releasedSetup(t)
		s.tick("release")
		s.mergeAt("Menu", sha('b'))
		s.testedAt(sha('b'), passing(2)...)
		s.wantAuto("0.6.0", sha('b'))
		s.failRelease()
		s.mergeAt("Score", sha('c'))
		s.testedAt(sha('c'), passing(3)...)
		s.wantReleases(2, "after a failure and a passed run")
		s.wantPage("Automatic release is stopped because release 0.6.0", "failed")
		// The human's own release with the button starts it again.
		s.mustPost("/projects/"+itoa(s.pid)+"/release", url.Values{"commit": {sha('c')}, "version": {"0.7.0"}})
		s.releaseDone(releasedOK)
		s.wantReleases(3, "after the human's release")
		s.mergeAt("Pause", sha('d'))
		s.testedAt(sha('d'), passing(4)...)
		s.wantReleases(4, "after the next passed run")
		s.wantAuto("0.8.0", sha('d'))
	})

	t.Run("T171: stopped after going back", func(t *testing.T) {
		s := releasedSetup(t)
		last := s.releases()[0]
		s.mustPost("/projects/"+itoa(s.pid)+"/release/"+itoa(last.ID)+"/go-back", nil)
		s.releaseDone(fakeworker.Report{Outcome: "success", Summary: "went back"})
		s.clk.Advance(time.Second)
		s.tick("release")
		s.mergeAt("Menu", sha('b'))
		s.testedAt(sha('b'), passing(2)...)
		s.wantReleases(2, "after going back and a passed run")
		s.wantPage("Automatic release is stopped because going back to 0.5.1", "was a going back")
		s.mustPost("/projects/"+itoa(s.pid)+"/release", url.Values{"commit": {sha('b')}, "version": {"0.6.0"}})
		s.releaseDone(releasedOK)
		s.mergeAt("Score", sha('c'))
		s.testedAt(sha('c'), passing(3)...)
		s.wantReleases(4, "after the next passed run")
		s.wantAuto("0.7.0", sha('c'))
	})

	t.Run("T172: the first release needs the human", func(t *testing.T) {
		s := newTestedSetup(t)
		s.tick("release")
		s.mergeAt("Menu", sha('a'))
		s.testedAt(sha('a'), passing(2)...)
		s.wantReleases(0, "without a first release")
		s.wantPage("you must make the first release")
	})

	t.Run("a run with no results, and one with only blocked tests", func(t *testing.T) {
		s := releasedSetup(t)
		s.mergeAt("Menu", sha('b'))
		s.testedAt(sha('b'), passing(2)...)
		// The run's results go away: it has no passed test.
		if _, err := s.st.DB().Exec(`DELETE FROM test_results WHERE commit_sha = ?`, sha('b')); err != nil {
			t.Fatal(err)
		}
		s.tick("release")
		s.wantReleases(1, "after a run without results")
		s.wantPage("has no passed test")
		s.testedAt(sha('b'), results(1, "blocked", 2, "blocked")...)
		s.wantReleases(1, "after a run with only blocked tests")
		s.wantPage("0 failed and 2 blocked", "not built yet")
	})

	t.Run("a failed release stops it after a restart", func(t *testing.T) {
		s := releasedSetup(t)
		s.tick("release")
		s.mergeAt("Menu", sha('b'))
		s.testedAt(sha('b'), passing(2)...)
		s.failRelease()
		s.mergeAt("Score", sha('c'))
		s.testedAt(sha('c'), passing(3)...)
		s.wantReleases(2, "before the restart")
		if err := s.st.Close(); err != nil {
			t.Fatal(err)
		}
		st, err := store.Open(s.dir, s.clk)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		if err := st.SetAutoSteps(s.pid, []string{"release"}, "user:1"); err != nil {
			t.Fatal(err)
		}
		p, err := st.Release(s.pid)
		if err != nil || len(p.Releases) != 2 {
			t.Fatalf("after the restart: %v %+v", err, p.Releases)
		}
		if a, err := st.AutoRelease(s.pid); err != nil || a.StoppedBy == nil {
			t.Fatalf("not stopped after the restart: %v %+v", err, a)
		}
	})

	t.Run("unticking and ticking after a failure changes nothing", func(t *testing.T) {
		s := releasedSetup(t)
		s.tick("release")
		s.mergeAt("Menu", sha('b'))
		s.testedAt(sha('b'), passing(2)...)
		s.failRelease()
		s.mergeAt("Score", sha('c'))
		s.testedAt(sha('c'), passing(3)...)
		s.tick()
		s.tick("release")
		s.wantReleases(2, "after unticking and ticking")
		s.wantPage("Automatic release is stopped")
	})

	t.Run("a tick saved when everything is ready starts one release in that project only", func(t *testing.T) {
		s := releasedSetup(t)
		other := s.project("q")
		s.mergeAt("Menu", sha('b'))
		s.testedAt(sha('b'), passing(2)...)
		s.wantReleases(1, "with the step off")
		s.mustPost("/projects/"+itoa(other)+"/automatic-steps", url.Values{"step": {"release"}})
		s.wantReleases(1, "after another project's tick")
		s.tick("release")
		s.wantReleases(2, "after the tick")
		s.wantAuto("0.6.0", sha('b'))
		s.tick("release")
		s.wantReleases(2, "after the tick again")
		if p, err := s.st.Release(other); err != nil || len(p.Releases) != 0 {
			t.Fatalf("other project: %v %+v", err, p.Releases)
		}
	})

	t.Run("a repeated report and a second run on the same commit make one release", func(t *testing.T) {
		s := releasedSetup(t)
		s.tick("release")
		s.mergeAt("Menu", sha('b'))
		if len(s.openTests()) == 0 {
			if _, err := s.st.StartTestRun(s.pid, "user:1"); err != nil {
				t.Fatal(err)
			}
		}
		c := s.claimTest(s.wk)
		rep := tested(passing(2)...)
		rep.Commit = sha('b')
		s.accepted(c, rep)
		s.accepted(c, rep)
		s.wantReleases(2, "after the report twice")
		s.testedAt(sha('b'), passing(2)...)
		s.wantReleases(2, "after a second run while the release is open")
		s.releaseDone(releasedOK)
		s.testedAt(sha('b'), passing(2)...)
		s.wantReleases(2, "after the release and a third run")
	})

	t.Run("a merge tested while a release runs is released after it", func(t *testing.T) {
		s := releasedSetup(t)
		s.tick("release")
		s.mergeAt("Menu", sha('b'))
		s.testedAt(sha('b'), passing(2)...)
		s.wantAuto("0.6.0", sha('b'))
		c, _, err := s.wk.ClaimRecipes(releaseKinds, []int64{s.pid}) // the first worker holds the release
		if err != nil || c == nil || c.Kind != "release" {
			t.Fatalf("claim: %+v %v", c, err)
		}
		wid2, wk2 := s.worker("W2", s.pid)
		if err := s.st.SetTestWorker(s.pid, wid2); err != nil {
			t.Fatal(err)
		}
		s2 := s
		s2.wk, s2.wid = wk2, wid2
		s2.mergeAt("Score", sha('c'))
		s2.testedAt(sha('c'), passing(3)...)
		s.wantReleases(2, "while the release runs")
		s.wantPage("A release is not finished yet")
		s.accepted(c, releasedOK)
		s.wantReleases(3, "after the release")
		s.wantAuto("0.7.0", sha('c'))
	})

	t.Run("a cancelled automatic release is not made again", func(t *testing.T) {
		s := releasedSetup(t)
		s.tick("release")
		s.mergeAt("Menu", sha('b'))
		s.testedAt(sha('b'), passing(2)...)
		s.wantAuto("0.6.0", sha('b'))
		s.mustPost("/tasks/"+itoa(s.releases()[0].TaskID)+"/cancel", nil)
		s.wantReleases(2, "after the cancel")
		s.wantPage("already had a release task")
		s.testedAt(sha('b'), passing(2)...)
		s.tick("release")
		s.wantReleases(2, "after another run and tick")
	})

	t.Run("a release whose lease ran out counts as failed", func(t *testing.T) {
		s := releasedSetup(t)
		s.tick("release")
		s.mergeAt("Menu", sha('b'))
		s.testedAt(sha('b'), passing(2)...)
		c, _, err := s.wk.ClaimRecipes(releaseKinds, []int64{s.pid})
		if err != nil || c == nil || c.Kind != "release" {
			t.Fatalf("claim: %+v %v", c, err)
		}
		s.clk.Advance(3 * time.Hour)
		if err := s.st.ExpireLeases(); err != nil {
			t.Fatal(err)
		}
		// The late report says success, but the release counts as failed.
		if _, err := s.wk.Report(c.RunID, releasedOK); err != nil {
			t.Fatal(err)
		}
		if r := s.releases()[0]; r.Outcome != "success" || r.TaskState != store.TaskFailed {
			t.Fatalf("release: %+v", r)
		}
		s.mergeAt("Score", sha('c'))
		s.testedAt(sha('c'), passing(3)...)
		s.wantReleases(2, "after the lease ran out")
		s.wantPage("Automatic release is stopped")
	})

	t.Run("a test run that ends on the merge commit before the merge report", func(t *testing.T) {
		s := releasedSetup(t)
		s.tick("release")
		s.clk.Advance(time.Second)
		e, last := s.builtEpic("Menu")
		s.accept(e, last)
		mc := s.claimNew("merge")
		wid2, wk2 := s.worker("W2", s.pid)
		if err := s.st.SetTestWorker(s.pid, wid2); err != nil {
			t.Fatal(err)
		}
		s2 := s
		s2.wk, s2.wid = wk2, wid2
		s2.testedAt(sha('b'), passing(2)...)
		s.wantReleases(1, "before the merge report")
		s.accepted(mc, merged(sha('b')))
		s.wantReleases(2, "after the merge report")
		s.wantAuto("0.6.0", sha('b'))
	})

	t.Run("with the step off nothing starts and there is no card", func(t *testing.T) {
		s := releasedSetup(t)
		s.mergeAt("Menu", sha('b'))
		s.testedAt(sha('b'), passing(2)...)
		s.wantReleases(1, "with the step off")
		if strings.Contains(s.get("/release").Body.String(), "Automatic release") {
			t.Error("a card with the step off")
		}
		s.tick("release")
		s.wantPage("Automatic release", "starts no extra test runs", "daily run at 03:00")
	})
}

// lostMerge makes a project where a fix was merged, then an epic's merge was
// claimed and its run ends without a report (lease expiry or give back).
// The merge task is ready again, and 1 release exists.
func lostMerge(t *testing.T, giveBack bool) (planSetup, *fakeworker.Claim) {
	s := releasedSetup(t)
	s.tick("release")
	s.testedAt(sha('a'), results(1, "fail")...)
	s.fixOnce(fixedAt(sha('c')), 1)
	s.clk.Advance(time.Second)
	e, last := s.builtEpic("Menu")
	s.accept(e, last)
	c := s.claimNew("merge")
	if giveBack {
		if r, err := s.wk.GiveBack(c.RunID, fakeworker.GiveBack{Reason: "worker stops"}); err != nil || r.Status != 200 {
			t.Fatalf("give back: %+v %v", r, err)
		}
	} else {
		s.clk.Advance(3 * time.Hour)
		if err := s.st.ExpireLeases(); err != nil {
			t.Fatal(err)
		}
	}
	var state string
	if err := s.st.DB().QueryRow(`SELECT state FROM tasks WHERE id = ?`, c.TaskID).Scan(&state); err != nil || state != store.TaskReady {
		t.Fatalf("merge task: %q %v", state, err)
	}
	s.clk.Advance(time.Second)
	return s, c
}

func TestAutoReleaseUnfinishedMerge(t *testing.T) {
	for name, giveBack := range map[string]bool{"lease expiry": false, "give back after the push": true} {
		t.Run("a merge lost by "+name+" holds the release", func(t *testing.T) {
			s, _ := lostMerge(t, giveBack)
			s.testedAt(sha('b'), passing(2)...)
			s.wantReleases(1, "while the merge is ready")
			s.wantPage("A merge or fix is not finished", "merge task #", "(ready)")
			c := s.claimNew("merge")
			s.accepted(c, merged(sha('b')))
			s.wantReleases(2, "after the merge report")
			s.wantAuto("0.6.0", sha('b'))
		})
	}

	// fixState puts a new fix task of the project into a state.
	fixState := func(s planSetup, state string) int64 {
		res, err := s.st.DB().Exec(`INSERT INTO tasks (project_id, kind, state, title, brief, criteria, priority, created_at)
			VALUES (?, 'fix', ?, 'Fix', 'b', 'c', 3, '2026-12-01T09:00:00.000Z')`, s.pid, state)
		if err != nil {
			s.t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}

	t.Run("a failed fix holds the release until it is cancelled", func(t *testing.T) {
		s := releasedSetup(t)
		s.tick("release")
		s.mergeAt("Menu", sha('b'))
		id := fixState(s, store.TaskFailed)
		s.testedAt(sha('b'), passing(2)...)
		s.wantReleases(1, "with a failed fix")
		s.wantPage("fix task #"+itoa(id)+" (failed)", "retried and done, or cancelled")
		s.mustPost("/tasks/"+itoa(id)+"/cancel", nil)
		s.testedAt(sha('b'), passing(2)...)
		s.wantReleases(2, "after the cancel and a run")
		s.wantAuto("0.6.0", sha('b'))
	})

	t.Run("a skipped fix does not hold the release", func(t *testing.T) {
		s := releasedSetup(t)
		s.tick("release")
		s.mergeAt("Menu", sha('b'))
		fixState(s, store.TaskSkipped)
		s.testedAt(sha('b'), passing(2)...)
		s.wantReleases(2, "with a skipped fix")
	})

	t.Run("an unfinished fix in another project does not hold it", func(t *testing.T) {
		s := releasedSetup(t)
		other := s.project("q")
		s.tick("release")
		s.mergeAt("Menu", sha('b'))
		s2 := s
		s2.pid = other
		fixState(s2, store.TaskReady)
		s.testedAt(sha('b'), passing(2)...)
		s.wantReleases(2, "with a fix elsewhere")
	})
}
