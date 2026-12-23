package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/clock"
)

func imageTestWorker(t *testing.T, h http.HandlerFunc) *Worker {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	old := imagePause
	imagePause = time.Millisecond
	t.Cleanup(func() { imagePause = old })
	return New(Config{HubURL: srv.URL, Token: "t", Dir: t.TempDir()}, clock.NewFake(time.Now()), log.New(io.Discard, "", 0))
}

func imageOf(data []byte, dir string) imageFile {
	s := sha256.Sum256(data)
	return imageFile{Message: 3, Number: 1, ID: 8, Name: "a.png", Type: "image/png", Size: int64(len(data)), SHA256: hex.EncodeToString(s[:]), Path: filepath.Join(dir, "m3-i1.png")}
}

// A claim from an older hub has no images and no message IDs: the prompt is
// what it was before images existed.
func TestOlderHubClaimGivesTheOldPrompt(t *testing.T) {
	var c Claim
	body := `{"kind":"write","run_id":4,"write":{"session_id":1,"messages":[{"author":"human","text":"hello","at":"t1"},{"author":"worker","text":"hi","at":"t2"}],"requirements":[]}}`
	if err := json.Unmarshal([]byte(body), &c); err != nil {
		t.Fatal(err)
	}
	got := writePrompt(&c)
	if !strings.HasSuffix(got, "# Conversation\n\nHuman (t1):\nhello\n\nYou (t2):\nhi\n\nAnswer the human's messages that came after your last reply. Write in the language of the human's latest message.\n") {
		t.Errorf("the prompt changed:\n%s", got)
	}
	if c.hasImages() || strings.Contains(got, "mage") {
		t.Errorf("an image line in a prompt without images:\n%s", got)
	}
}

func TestImageFetchChecks(t *testing.T) {
	data := []byte("the picture")
	t.Run("a good file is stored", func(t *testing.T) {
		w := imageTestWorker(t, func(rw http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer t" || r.URL.Path != "/api/worker/runs/5/images/8" {
				t.Errorf("request: %s %v", r.URL.Path, r.Header)
			}
			rw.Write(data)
		})
		f := imageOf(data, filepath.Join(t.TempDir(), "x", "run-5"))
		w.ensureImage(context.Background(), 5, &f)
		if b, err := os.ReadFile(f.Path); f.Why != "" || err != nil || string(b) != string(data) {
			t.Fatalf("why %q, err %v", f.Why, err)
		}
		if st, _ := os.Stat(filepath.Dir(f.Path)); st.Mode().Perm() != 0o700 {
			t.Errorf("folder mode %v", st.Mode())
		}
	})
	t.Run("a wrong hash is unavailable", func(t *testing.T) {
		w := imageTestWorker(t, func(rw http.ResponseWriter, r *http.Request) { rw.Write([]byte("the pictura")) })
		f := imageOf(data, t.TempDir())
		w.ensureImage(context.Background(), 5, &f)
		if f.Why == "" {
			t.Fatal("a file with a wrong hash was accepted")
		}
		if _, err := os.Stat(f.Path); err == nil {
			t.Error("the wrong file was kept")
		}
	})
	t.Run("a wrong size is unavailable", func(t *testing.T) {
		w := imageTestWorker(t, func(rw http.ResponseWriter, r *http.Request) { rw.Write(append(data, 'x')) })
		f := imageOf(data, t.TempDir())
		w.ensureImage(context.Background(), 5, &f)
		if f.Why == "" {
			t.Fatal("a file of a wrong size was accepted")
		}
	})
	t.Run("a refusal is final at once", func(t *testing.T) {
		for _, status := range []int{503, 404, 409, 500} {
			var n atomic.Int32
			w := imageTestWorker(t, func(rw http.ResponseWriter, r *http.Request) { n.Add(1); rw.WriteHeader(status) })
			f := imageOf(data, t.TempDir())
			w.ensureImage(context.Background(), 5, &f)
			if f.Why == "" || n.Load() != 1 {
				t.Errorf("status %d: why %q after %d asks", status, f.Why, n.Load())
			}
		}
	})
	t.Run("a lost connection is tried 3 times", func(t *testing.T) {
		var n atomic.Int32
		w := imageTestWorker(t, func(rw http.ResponseWriter, r *http.Request) {
			n.Add(1)
			c, _, _ := rw.(http.Hijacker).Hijack()
			c.Close()
		})
		f := imageOf(data, t.TempDir())
		w.ensureImage(context.Background(), 5, &f)
		if f.Why == "" || n.Load() != 3 {
			t.Errorf("why %q after %d asks", f.Why, n.Load())
		}
	})
	t.Run("a lost connection that comes back works", func(t *testing.T) {
		var n atomic.Int32
		w := imageTestWorker(t, func(rw http.ResponseWriter, r *http.Request) {
			if n.Add(1) == 1 {
				c, _, _ := rw.(http.Hijacker).Hijack()
				c.Close()
				return
			}
			rw.Write(data)
		})
		f := imageOf(data, t.TempDir())
		w.ensureImage(context.Background(), 5, &f)
		if f.Why != "" || n.Load() != 2 {
			t.Errorf("why %q after %d asks", f.Why, n.Load())
		}
	})
	t.Run("an odd type or size is not asked for", func(t *testing.T) {
		w := imageTestWorker(t, func(rw http.ResponseWriter, r *http.Request) { t.Error("the hub was asked") })
		for _, mut := range []func(f *imageFile){
			func(f *imageFile) { f.Path = "" },
			func(f *imageFile) { f.Size = maxImageSize + 1 },
			func(f *imageFile) { f.SHA256 = "abc" },
		} {
			f := imageOf(data, t.TempDir())
			mut(&f)
			w.ensureImage(context.Background(), 5, &f)
			if f.Why == "" {
				t.Errorf("accepted %+v", f)
			}
		}
	})
}
