package samplehub

import (
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

func needSocket(t *testing.T) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("sockets not allowed: %v", err)
	}
	ln.Close()
}

func start(t *testing.T) *Hub {
	t.Helper()
	needSocket(t)
	h, err := Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	return h
}

func get(t *testing.T, h *Hub, path string) (int, string, string) {
	t.Helper()
	resp, err := http.Get("http://" + h.Addr + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header.Get("Content-Type")
}

func TestSampleHubPages(t *testing.T) {
	h := start(t)
	code, body, _ := get(t, h, "/")
	if code != 200 || !strings.Contains(body, "Snake Game") {
		t.Fatalf("/ = %d, no sample project", code)
	}
	for _, p := range h.Paths {
		if code, _, _ := get(t, h, p); code != 200 {
			t.Errorf("%s = %d", p, code)
		}
	}
	if !strings.Contains(h.ReadyLine(), h.Addr) || !strings.Contains(h.ReadyLine(), h.Paths[0]) {
		t.Errorf("ready line: %s", h.ReadyLine())
	}
}

func TestSampleHubReviewedEpicPictures(t *testing.T) {
	h := start(t)
	_, body, _ := get(t, h, h.Paths[0])
	for _, w := range []string{">Before<", ">After<", ">New<"} {
		if !strings.Contains(body, w) {
			t.Errorf("page lacks %q", w)
		}
	}
	links := regexp.MustCompile(`/epics/\d+/images/\d+`).FindAllString(body, -1)
	if len(links) < 5 {
		t.Fatalf("picture links: %v", links)
	}
	for _, l := range links {
		code, _, ct := get(t, h, l)
		if code != 200 || !strings.HasPrefix(ct, "image/") {
			t.Errorf("%s = %d %s", l, code, ct)
		}
	}
	_, other, _ := get(t, h, h.Paths[1])
	if !strings.Contains(other, "Nothing visible changed") {
		t.Error("the epic reviewed without screenshots does not show its reason")
	}
}

func TestSampleHubSameOutputTwice(t *testing.T) {
	a, b := start(t), start(t)
	_, pa, _ := get(t, a, a.Paths[0])
	_, pb, _ := get(t, b, b.Paths[0])
	if pa != pb {
		t.Error("the reviewed epic's page differs between two starts")
	}
}

func TestSampleHubRefusesOtherAddresses(t *testing.T) {
	for _, a := range []string{"0.0.0.0:8400", ":8400", "192.168.1.5:8400", "example.com:80", "8400", "[::]:8400"} {
		if h, err := Start(a); err == nil {
			h.Close()
			t.Errorf("%s was accepted", a)
		} else if !strings.Contains(err.Error(), "loopback") && !strings.Contains(err.Error(), "host:port") {
			t.Errorf("%s: unclear error %v", a, err)
		}
	}
	for _, a := range []string{"127.0.0.1:1", "[::1]:1", "localhost:1"} {
		if err := CheckAddr(a); err != nil {
			t.Errorf("%s refused: %v", a, err)
		}
	}
}

func TestSampleHubRemovesItsFolders(t *testing.T) {
	h := start(t)
	if _, err := os.Stat(h.dir); err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(h.dir); !os.IsNotExist(err) {
		t.Errorf("folder still there: %v", err)
	}
	if _, err := http.Get("http://" + h.Addr + "/"); err == nil {
		t.Error("still listening")
	}
}

func TestReleasedHubDoesNotImportSampleCode(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "../../cmd/factory-hub").Output()
	if err != nil {
		t.Skipf("go list: %v", err)
	}
	for _, bad := range []string{"internal/samplehub", "internal/fakeworker"} {
		if strings.Contains(string(out), "factory-hub/"+bad) {
			t.Errorf("cmd/factory-hub imports %s", bad)
		}
	}
}

func TestSampleHubGallery(t *testing.T) {
	h := start(t)
	found := false
	for _, p := range h.Paths {
		found = found || p == "/gallery"
	}
	code, body, _ := get(t, h, "/gallery")
	if !found || code != 200 {
		t.Fatalf("/gallery listed %v, answers %d", found, code)
	}
	for _, want := range []string{"How the sound is played", "How the start page looks now", "(message)", "(screenshot"} {
		if !strings.Contains(body, want) {
			t.Errorf("gallery lacks %q", want)
		}
	}
}

func TestSampleHubApproveAllButtons(t *testing.T) {
	h := start(t)
	var sess string
	for _, p := range h.Paths {
		if strings.HasPrefix(p, "/sessions/") {
			sess = p
		}
	}
	_, body, _ := get(t, h, sess)
	for _, want := range []string{"Accept all (2)", "Start page", "High score banner"} {
		if !strings.Contains(body, want) {
			t.Errorf("session page lacks %q", want)
		}
	}
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	resp, err := c.PostForm("http://"+h.Addr+"/choice", url.Values{"project": {"1"}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	resp, err = c.Get("http://" + h.Addr + "/epics")
	if err != nil {
		t.Fatal(err)
	}
	eb, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(eb), "Approve all (2)") {
		t.Error("Epics page with the project chosen lacks Approve all (2)")
	}
	_, body, _ = get(t, h, h.Paths[0])
	if !strings.Contains(body, "data-approve-all") || strings.Count(body, `name="ask_file"`) != 3 {
		t.Errorf("reviewed epic: button or three ask files missing (%d files)", strings.Count(body, `name="ask_file"`))
	}
	for _, f := range []string{"reqs/req-game.md", "reqs/req-scores.md", "docs/doc-game.md"} {
		if !strings.Contains(body, "explains "+f) {
			t.Errorf("no explanation for %s", f)
		}
	}
}
