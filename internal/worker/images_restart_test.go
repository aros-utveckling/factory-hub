package worker_test

import (
	"bytes"
	"fmt"
	"io"
	"testing"
	"time"
)

// Images survive a restart of the hub (R37).

type fetched struct {
	status int
	typ    string
	body   []byte
}

func (e *env) fetchImage(path string) fetched {
	e.t.Helper()
	resp, err := e.human().Get(e.url() + path)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return fetched{resp.StatusCode, resp.Header.Get("Content-Type"), b}
}

func TestImagesSurviveRestart(t *testing.T) {
	t.Run("T120: images survive a restart", func(t *testing.T) {
		e := newEnv(t)
		mine, theirs := testPNG(t, 21), testPNG(t, 22)
		e.script(run{Usage: e.okUsage(), Sh: picsShell(map[string][]byte{"one.png": theirs}),
			Output: answerWithImages("Here it is.", map[string]string{"caption": "A mockup", "path": "one.png"})})
		e.sendImages("look at this", imgFile{"mine.png", mine})
		stop := e.start(e.config())
		e.waitFor("the reply", 10*time.Second, func() bool { return len(e.replies()) == 1 })
		stop()

		ms, err := e.st.Messages(e.sid)
		if err != nil || len(ms) != 2 || len(ms[0].Images) != 1 || len(ms[1].Images) != 1 {
			t.Fatalf("messages: %+v %v", ms, err)
		}
		want := []struct {
			data []byte
			path string
		}{{mine, fmt.Sprintf("/sessions/%d/images/%d", e.sid, ms[0].Images[0].ID)}, {theirs, fmt.Sprintf("/sessions/%d/images/%d", e.sid, ms[1].Images[0].ID)}}
		before := make([]fetched, len(want))
		for i, w := range want {
			before[i] = e.fetchImage(w.path)
			if before[i].status != 200 || !bytes.Equal(before[i].body, w.data) {
				t.Fatalf("image %d before the restart: %d", i, before[i].status)
			}
		}

		e.restart()

		for i, w := range want {
			got := e.fetchImage(w.path)
			if got.status != 200 || got.typ != before[i].typ || got.typ != "image/png" || !bytes.Equal(got.body, w.data) {
				t.Errorf("image %d after the restart: %d %q", i, got.status, got.typ)
			}
			e.hubFileOf(w.data)
		}
	})
}
