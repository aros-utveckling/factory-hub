package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The build run's part of the feedback images (R39): they are fetched into
// in/images before the box starts, readable for all, and named to Claude by
// the path the box sees. The box itself is tested in feedback_images_test.go.

func fbHub(t *testing.T, files map[int64][]byte) *hub {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var run, id int64
		fmt.Sscanf(r.URL.Path, "/api/worker/runs/%d/images/%d", &run, &id)
		data, ok := files[id]
		if !ok {
			http.Error(w, "gone", http.StatusNotFound)
			return
		}
		w.Write(data)
	}))
	t.Cleanup(srv.Close)
	return newHub(srv.URL, "tok")
}

func fbClaim(files map[int64][]byte) *Claim {
	c := &Claim{Kind: "build", RunID: 7, TaskID: 3, Build: &BuildClaim{Title: "T", Feedback: []string{"first", "second"}}}
	c.Project.Name = "snake"
	for _, id := range []int64{1, 2, 3} {
		d := files[id]
		s := sha256.Sum256(d)
		c.Build.FeedbackImages = append(c.Build.FeedbackImages, ClaimFeedbackImage{Feedback: map[int64]int{1: 1, 2: 1, 3: 2}[id],
			ClaimImage: ClaimImage{ID: id, Name: "../../etc/x" + fmt.Sprint(id) + ".png", Type: "image/png", Size: int64(len(d)), SHA256: hex.EncodeToString(s[:])}})
	}
	return c
}

func TestBuildFeedbackImages(t *testing.T) {
	files := map[int64][]byte{1: []byte("one"), 2: []byte("two"), 3: []byte("three")}
	delete(files, 2) // the hub cannot give the second one
	c := fbClaim(map[int64][]byte{1: []byte("one"), 2: []byte("two"), 3: []byte("three")})
	w := &Worker{hub: fbHub(t, files), log: log.New(io.Discard, "", 0), cfg: Config{Dir: t.TempDir()}}
	pb := &ProjectBox{}
	r := &buildRun{w: w, c: c, pb: pb, dir: t.TempDir()}
	os.MkdirAll(filepath.Join(r.dir, "in"), 0o755)
	r.fetchFeedbackImages(context.Background())

	if !r.images {
		t.Fatal("images were fetched but r.images is not set")
	}
	dir := filepath.Join(r.dir, "in", "images")
	if fi, _ := os.Stat(dir); fi == nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("the folder is %v, want 0755", fi)
	}
	for name, want := range map[string]string{"f1-i1.png": "one", "f2-i1.png": "three"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		fi, _ := os.Stat(filepath.Join(dir, name))
		if err != nil || string(b) != want || fi.Mode().Perm() != 0o644 {
			t.Errorf("%s: %q %v, %v", name, b, fi, err)
		}
	}
	if es, _ := os.ReadDir(dir); len(es) != 2 {
		t.Errorf("the folder holds %d files, want 2 (a human's file name is never used)", len(es))
	}

	p := buildPrompt(c, false)
	for _, want := range []string{
		"## The human's feedback from sending the epic back", "background for your task",
		"- first\n- Image 1 of feedback 1: /in/images/f1-i1.png (original name \"../../etc/x1.png\")\n- Image 2 of feedback 1: unavailable (original name \"../../etc/x2.png\"): the hub refused it (404)\n- second\n- Image 1 of feedback 2: /in/images/f2-i1.png",
		"copy the file to .git/factory-images/ in your workspace", "never add it to the repository"} {
		if !strings.Contains(p, want) {
			t.Errorf("the prompt lacks %q:\n%s", want, p)
		}
	}
	r.pb = &ProjectBox{}
	r.w.boxes = &BoxSettings{}
	a := r.buildArgs("s", false)
	if i := indexOf(a, "--add-dir"); i < 0 || a[i+1] != "/in/images" {
		t.Errorf("no --add-dir /in/images in %v", a)
	}
}

func indexOf(a []string, s string) int {
	for i, x := range a {
		if x == s {
			return i
		}
	}
	return -1
}

// Without images the command line and the prompt are what they were.
func TestBuildWithoutFeedbackImagesIsUnchanged(t *testing.T) {
	w := &Worker{hub: fbHub(t, nil), log: log.New(io.Discard, "", 0), boxes: &BoxSettings{}, cfg: Config{Dir: t.TempDir()}}
	c := &Claim{Kind: "build", RunID: 7, Build: &BuildClaim{Title: "T"}}
	r := &buildRun{w: w, c: c, pb: &ProjectBox{}, dir: t.TempDir()}
	r.fetchFeedbackImages(context.Background())
	if _, err := os.Stat(filepath.Join(r.dir, "in", "images")); err == nil {
		t.Errorf("an images folder was made without images")
	}
	if indexOf(r.buildArgs("s", false), "--add-dir") >= 0 {
		t.Errorf("--add-dir without images")
	}
	if p := buildPrompt(c, false); strings.Contains(p, "feedback") {
		t.Errorf("the prompt mentions feedback:\n%s", p)
	}
	// Feedback with no image: the text only, and still no --add-dir.
	c.Build.Feedback = []string{"just words"}
	r.fetchFeedbackImages(context.Background())
	if p := buildPrompt(c, false); !strings.Contains(p, "- just words\n") || strings.Contains(p, "Image") || strings.Contains(p, ".git/factory-images") {
		t.Errorf("prompt:\n%s", p)
	}
	if indexOf(r.buildArgs("s", false), "--add-dir") >= 0 {
		t.Errorf("--add-dir without images")
	}
	// A merge or fix run never gets the folder.
	c.Fix = &FixClaim{}
	if indexOf(r.buildArgs("s", false), "--add-dir") >= 0 {
		t.Errorf("--add-dir in a fix run")
	}
}

// All the images unavailable: the run goes on, with no --add-dir.
func TestBuildFeedbackImagesAllUnavailable(t *testing.T) {
	c := fbClaim(map[int64][]byte{1: []byte("one"), 2: []byte("two"), 3: []byte("three")})
	w := &Worker{hub: fbHub(t, nil), log: log.New(io.Discard, "", 0), boxes: &BoxSettings{}, cfg: Config{Dir: t.TempDir()}}
	r := &buildRun{w: w, c: c, pb: &ProjectBox{}, dir: t.TempDir()}
	r.fetchFeedbackImages(context.Background())
	if r.images || indexOf(r.buildArgs("s", false), "--add-dir") >= 0 {
		t.Errorf("--add-dir with no image there")
	}
	if p := buildPrompt(c, false); strings.Count(p, "unavailable (original name") != 3 {
		t.Errorf("prompt:\n%s", p)
	}
}
