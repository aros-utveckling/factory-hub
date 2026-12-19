package worker

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// F (WK-25): the test loop and the work loop fetch the same project at
// the same time, many times, and every fetch succeeds. Each has its own
// clone.
func TestWK25_BothLoopsFetchAtOnce(t *testing.T) {
	repo := t.TempDir()
	gitT(t, repo, "init", "-q", "-b", "main")
	for i := 0; i < 20; i++ {
		os.WriteFile(filepath.Join(repo, "f"+strconv.Itoa(i)), []byte(strings.Repeat("x", 10000)), 0o644)
	}
	gitT(t, repo, "add", "-A")
	gitT(t, repo, "commit", "-q", "-m", "base")
	w := &Worker{cfg: Config{Dir: t.TempDir()}}
	c := &Claim{Kind: "test"}
	c.Project.ID, c.Project.RepoURL, c.Project.BaseBranch = 7, repo, "main"
	testDir := filepath.Join(w.cfg.Dir, "repos", "7-test")
	for round := 0; round < 10; round++ {
		os.WriteFile(filepath.Join(repo, "f0"), []byte(fmt.Sprint("round ", round)), 0o644)
		gitT(t, repo, "commit", "-q", "-am", "round")
		var wg sync.WaitGroup
		errs := make([]error, 2)
		start := make(chan struct{})
		wg.Add(2)
		go func() { defer wg.Done(); <-start; _, errs[0] = w.updateClone(context.Background(), c) }()
		go func() { defer wg.Done(); <-start; _, errs[1] = w.updateCloneAt(context.Background(), c, testDir) }()
		close(start)
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("round %d, loop %d: %v", round, i, err)
			}
		}
		for _, d := range []string{filepath.Join(w.cfg.Dir, "repos", "7"), testDir} {
			if b, _ := os.ReadFile(filepath.Join(d, "f0")); string(b) != fmt.Sprint("round ", round) {
				t.Fatalf("round %d: %s has %q", round, d, b)
			}
		}
	}
}

// WK-52: the reader refuses deep files, entities and other charsets, and
// matches test numbers as whole words only.
func TestWK52_ReaderLimits(t *testing.T) {
	deep := strings.Repeat("<a>", maxXMLDepth+1) + strings.Repeat("</a>", maxXMLDepth+1)
	files := []resultFile{
		{Name: "deep.xml", Data: []byte("<testsuite><testcase name=\"T1 deep\"><failure/></testcase>" + deep + "</testsuite>")},
		{Name: "entity.xml", Data: []byte(`<!DOCTYPE x [<!ENTITY e "T2">]><testsuite><testcase name="&e; entity"><failure/></testcase></testsuite>`)},
		{Name: "latin1.xml", Data: []byte(`<?xml version="1.0" encoding="ISO-8859-1"?><testsuite><testcase name="T3"><failure/></testcase></testsuite>`)},
		{Name: "ok.xml", Data: []byte("<testsuite><testcase name=\"T1, T2: both\"/><testcase name=\"T3\"/><testcase name=\"T30 not T3x\"/>" +
			"<testcase name=\"T4\"><failure message=\"bad\u0085red\">line</failure></testcase></testsuite>")},
	}
	got := testResults([]int64{1, 2, 3, 4, 5}, files, testRunEnd{Limit: "1h0m0s", DiskFull: true})
	want := map[int64]string{1: "pass", 2: "pass", 3: "pass", 4: "fail", 5: "blocked"}
	for _, r := range got {
		if r.Result != want[r.Test] {
			t.Errorf("T%d: %s, want %s (%s)", r.Test, r.Result, want[r.Test], r.Log)
		}
		if strings.ContainsAny(r.Log, "\u0085") {
			t.Errorf("T%d: the log keeps control characters: %q", r.Test, r.Log)
		}
	}
	five := got[4].Log
	for _, s := range []string{"deep.xml was refused", "entity.xml was refused", "latin1.xml was refused", "ran out of disk"} {
		if !strings.Contains(five, s) {
			t.Errorf("T5's log misses %q: %s", s, five)
		}
	}
	// Too many cases, and a long log is cut to what the hub keeps.
	var b strings.Builder
	b.WriteString("<testsuite>")
	for i := 0; i <= maxCases; i++ {
		b.WriteString(`<testcase name="T9"/>`)
	}
	b.WriteString("</testsuite>")
	long := "<testsuite><testcase name=\"T8\"><failure>" + strings.Repeat("é", maxLog) + "</failure></testcase></testsuite>"
	got = testResults([]int64{8, 9}, []resultFile{{Name: "long.xml", Data: []byte(long)}, {Name: "many.xml", Data: []byte(b.String())}}, testRunEnd{})
	if got[0].Result != "fail" || len(got[0].Log) > maxLog+20 || !strings.HasSuffix(got[0].Log, "(cut)") {
		t.Errorf("T8: %s with a log of %d bytes", got[0].Result, len(got[0].Log))
	}
	if got[1].Result != "blocked" || !strings.Contains(got[1].Log, "more than") {
		t.Errorf("T9: %s %q", got[1].Result, clip(got[1].Log, 300))
	}
}

func TestWK52_CutLogRemovesControlCharacters(t *testing.T) {
	if got := cutLog("a\x01b\x1b[31mc\td\ne\u2028"); got != "ab[31mc\td\ne" {
		t.Errorf("%q", got)
	}
}

// At start the worker warns if a build box and a test box may together
// use more memory than the machine has.
func TestBoxMemoryWarning(t *testing.T) {
	dir := t.TempDir()
	meminfo := func(kb int64) string {
		p := filepath.Join(dir, fmt.Sprint(kb))
		os.WriteFile(p, []byte(fmt.Sprintf("MemFree:  100 kB\nMemTotal:       %d kB\n", kb)), 0o644)
		return p
	}
	s := &BoxSettings{}
	if err := s.check(); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		kb   int64
		want string
	}{
		{8 << 20, "WARNING: a build box (memory 6g) and a test box (test_memory 4g) may together use 10.0 GiB, more than this machine's 8.0 GiB"},
		{32286936, "may together use 10.0 GiB of this machine's 30.8 GiB"},
	} {
		var buf bytes.Buffer
		w := &Worker{boxes: s, log: log.New(&buf, "", 0)}
		w.checkMemory(meminfo(c.kb))
		if !strings.Contains(buf.String(), c.want) {
			t.Errorf("got %q, want %q", buf.String(), c.want)
		}
		if c.kb > 10<<20 && strings.Contains(buf.String(), "WARNING") {
			t.Errorf("warned with enough memory: %s", buf.String())
		}
	}
	if sizeBytes("512m") != 512<<20 || sizeBytes("2g") != 2<<30 || sizeBytes("64k") != 64<<10 {
		t.Error("sizeBytes")
	}
}
