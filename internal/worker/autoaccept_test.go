package worker_test

import (
	"io"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

// allSteps turns on all six automatic steps. Tag and deploy can't be saved
// yet, so its row is inserted directly; E4 changes this to use the form.
func (b *boxEnv) allSteps() {
	b.t.Helper()
	b.setSteps(store.StepApproveDrafts, store.StepStartPlanning, store.StepApproveEpics, store.StepAcceptEpics, store.StepApproveProtected)
	if _, err := b.st.ExecLocked(`INSERT INTO auto_steps(project_id, step) VALUES (?, ?)`, b.pid, store.StepRelease); err != nil {
		b.t.Fatal(err)
	}
}

// page is a page of the hub as the signed-in human sees it.
func (b *boxEnv) hubPage(path string) string {
	b.t.Helper()
	resp, err := b.human().Get(b.url() + path)
	if err != nil {
		b.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		b.t.Fatalf("%s: %d", path, resp.StatusCode)
	}
	return string(body)
}

func (b *boxEnv) mergeTasks(eid int64) []store.Task {
	var out []store.Task
	for _, tk := range b.allTasks() {
		if tk.Kind == store.KindMerge && tk.EpicID == eid {
			out = append(out, tk)
		}
	}
	return out
}

// waitReview waits until the epic is in the human's review and n review
// tasks of it ended, then lets the worker settle.
func (b *boxEnv) waitInReview(eid int64, reviews int) {
	b.t.Helper()
	b.waitFor("the epic to reach review", 90*time.Second, func() bool {
		e, _ := b.st.Epic(eid)
		return e.State == store.EpicReview
	})
	b.waitFor("the review tasks to end", 90*time.Second, func() bool {
		n := 0
		for _, tk := range b.allTasks() {
			if tk.Kind == store.KindReview && tk.EpicID == eid && (tk.State == store.TaskDone || tk.State == store.TaskFailed) {
				n++
			}
		}
		return n >= reviews
	})
	time.Sleep(500 * time.Millisecond)
}

// waits checks an epic that must wait: in review, no merge task, in Needs
// you, and its page names every wanted reason.
func (b *boxEnv) waits(eid int64, reasons ...string) {
	b.t.Helper()
	if e, _ := b.st.Epic(eid); e.State != store.EpicReview {
		b.t.Errorf("epic is %s, want review", e.State)
	}
	if n := len(b.mergeTasks(eid)); n != 0 {
		b.t.Errorf("%d merge tasks, want none", n)
	}
	if home := b.hubPage("/"); !strings.Contains(home, "/epics/"+itoa(eid)+`"`) || !strings.Contains(home, "built: accept or send back") {
		b.t.Errorf("the epic is not in Needs you")
	}
	page := b.hubPage("/epics/" + itoa(eid))
	for _, r := range reasons {
		if !strings.Contains(page, r) {
			b.t.Errorf("the epic page lacks %q", r)
		}
	}
	if !strings.Contains(page, "Not accepted automatically") {
		b.t.Errorf("the epic page does not say it was not accepted automatically")
	}
}

func askNote(p string) map[string]string {
	return map[string]string{"path": p, "explanation": "plain words about " + p}
}

func TestAutoAcceptWorker(t *testing.T) {
	needSocket(t)
	build := run{Sh: commit("a.txt", "a", "add a"), Output: doneAnswer("test -f a.txt")}
	fix := run{Sh: commit("fix.txt", "f", "fix"), Output: doneAnswer("test -f fix.txt")}
	askBuild := run{Sh: commit("a.txt", "a", "add a") + " && mkdir -p reqs && printf one > reqs/one.md && git add reqs && git commit -qm 'ask file'", Output: doneAnswer("test -f reqs/one.md")}
	askReview := func() map[string]any {
		r := fullReview(finding("minor", "a nit", "", ""))
		r["ask_file_notes"] = []map[string]string{askNote("reqs/one.md")}
		return r
	}

	t.Run("T160: a clean epic is accepted by the setting", func(t *testing.T) {
		b := newStandInEnv(t, build, run{Output: fullReview(finding("minor", "a nit", "", ""))})
		gitIn(t, b.repo, "config", "receive.denyCurrentBranch", "updateInstead")
		b.setSteps(store.StepAcceptEpics)
		eid, _ := b.epic("epic/e1-t160", "First")
		b.start(b.boxConfig())
		b.waitFor("the epic to be accepted", 90*time.Second, func() bool {
			e, _ := b.st.Epic(eid)
			return e.State == store.EpicAccepted || e.State == store.EpicDone
		})
		ms := b.mergeTasks(eid)
		if len(ms) != 1 {
			t.Fatalf("%d merge tasks, want 1\n%s", len(ms), b.log.String())
		}
		e, _ := b.st.Epic(eid)
		if tip := b.branchTip("epic/e1-t160"); e.AcceptedCommit == "" || e.AcceptedCommit != tip {
			t.Errorf("accepted commit %q, reviewed tip %q", e.AcceptedCommit, tip)
		}
		page := b.hubPage("/epics/" + itoa(eid))
		if !strings.Contains(page, "project setting") {
			t.Errorf("the page does not say the setting accepted it")
		}
	})

	t.Run("T161: a blocking finding left stops it", func(t *testing.T) {
		fa := finding("blocking", "problem A", "run-a", "RESULT-A")
		fb := finding("blocking", "problem B still", "run-b", "RESULT-B")
		r2 := round2Review([]map[string]any{{"finding": 1, "solved": false, "note": "still broken"}}, fb)
		b := newStandInEnv(t, build, run{Output: fullReview(fa)}, fix, run{Output: r2})
		b.allSteps()
		eid, _ := b.epic("epic/e1-t161", "First")
		b.start(b.boxConfig())
		b.waitInReview(eid, 2)
		b.waits(eid, "A blocking finding is left")
	})

	t.Run("T162: an epic that was not reviewed stops", func(t *testing.T) {
		t.Run("the review run ends in an error", func(t *testing.T) {
			b := newStandInEnv(t, build, run{IsError: true, Subtype: "error_during_execution", Result: "REVIEWFAIL-4711 something broke"})
			if err := b.st.SetLimits(15, 1, 30); err != nil {
				t.Fatal(err)
			}
			b.allSteps()
			eid, _ := b.epic("epic/e1-t162a", "First")
			b.start(b.boxConfig())
			b.waitInReview(eid, 1)
			b.waits(eid, "The epic was not reviewed: review failed", "REVIEWFAIL-4711")
		})
		t.Run("all builds are skipped, so there is no commit", func(t *testing.T) {
			skip := run{Output: map[string]any{"outcome": "skipped", "summary": "not needed", "skip_reason": "nothing to build"}}
			b := newStandInEnv(t, skip)
			if err := b.st.SetLimits(15, 1, 30); err != nil {
				t.Fatal(err)
			}
			b.allSteps()
			eid, ids := b.epic("epic/e1-t162b", "First")
			b.start(b.boxConfig())
			b.waitState(ids[0], 60*time.Second, store.TaskSkipped)
			b.waitFor("the epic to reach review", 90*time.Second, func() bool {
				e, _ := b.st.Epic(eid)
				return e.State == store.EpicReview
			})
			time.Sleep(500 * time.Millisecond)
			b.waits(eid, "The epic has no commit to merge.", "The epic was not reviewed")
		})
	})

	t.Run("T164: an epic with protected files goes through", func(t *testing.T) {
		b := newStandInEnv(t, askBuild, run{Output: askReview()})
		gitIn(t, b.repo, "config", "receive.denyCurrentBranch", "updateInstead")
		b.box["ask_paths"] = []string{"reqs"}
		b.writeSettings()
		b.setSteps(store.StepAcceptEpics, store.StepApproveProtected)
		eid, _ := b.epic("epic/e1-t164", "First")
		b.start(b.boxConfig())
		b.waitFor("the epic to be done", 120*time.Second, func() bool {
			e, _ := b.st.Epic(eid)
			return e.State == store.EpicDone
		})
		e, _ := b.st.Epic(eid)
		var approved string
		if err := b.st.DB().QueryRow(`SELECT ask_approved_commit FROM epics WHERE id = ?`, eid).Scan(&approved); err != nil {
			t.Fatal(err)
		}
		if approved == "" || approved != e.AcceptedCommit || approved != b.branchTip("epic/e1-t164") {
			t.Errorf("approved %q, accepted %q, tip %q", approved, e.AcceptedCommit, b.branchTip("epic/e1-t164"))
		}
		if len(b.mergeTasks(eid)) != 1 {
			t.Errorf("%d merge tasks, want 1", len(b.mergeTasks(eid)))
		}
		if b.fileAt("main", "reqs/one.md") != "one" {
			t.Errorf("main lacks the ask file\n%s", b.log.String())
		}
		page := b.hubPage("/epics/" + itoa(eid))
		for _, want := range []string{"reqs/one.md", "plain words about reqs/one.md"} {
			if !strings.Contains(page, want) {
				t.Errorf("the done epic's page lacks %q", want)
			}
		}
	})

	t.Run("T165: without the tick it waits", func(t *testing.T) {
		b := newStandInEnv(t, askBuild, run{Output: askReview()})
		b.box["ask_paths"] = []string{"reqs"}
		b.writeSettings()
		b.setSteps(store.StepAcceptEpics)
		eid, _ := b.epic("epic/e1-t165", "First")
		b.start(b.boxConfig())
		b.waitInReview(eid, 1)
		b.waits(eid, "Protected files need your approval", "reqs/one.md")
	})

	t.Run("T167: the never list still holds", func(t *testing.T) {
		never := run{Sh: "mkdir -p secret && " + commit("secret/key.txt", "k", "add key"), Output: doneAnswer("true")}
		b := newStandInEnv(t, never, run{Output: map[string]any{"outcome": "failed", "summary": "it needs the secret"}})
		b.box["never_paths"] = []string{"secret"}
		b.writeSettings()
		b.allSteps()
		mainTip := b.branchTip("main")
		_, ids := b.epic("epic/e1-t167", "First")
		b.start(b.boxConfig())
		b.waitFor("Claude to be told", 90*time.Second, func() bool { return len(b.boxCalls()) >= 2 })
		if !strings.Contains(b.boxCalls()[1].Stdin, "secret/key.txt") {
			t.Errorf("the refusal does not name the file:\n%s", b.boxCalls()[1].Stdin)
		}
		b.waitState(ids[0], 90*time.Second, store.TaskFailed)
		if b.branchTip("epic/e1-t167") != "" {
			t.Error("the epic branch exists")
		}
		if b.branchTip("main") != mainTip {
			t.Error("main moved")
		}
		for _, br := range strings.Fields(gitIn(t, b.repo, "branch", "--format=%(refname:short)")) {
			if b.fileAt(br, "secret/key.txt") != "" {
				t.Errorf("branch %s holds the never file", br)
			}
		}
	})
}
