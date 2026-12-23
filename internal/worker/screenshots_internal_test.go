package worker

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestOpenPicture(t *testing.T) {
	out := t.TempDir()
	write := func(name string, data []byte) {
		if err := os.WriteFile(filepath.Join(out, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("ok.png", []byte("data"))
	write("empty.png", nil)
	write("big.png", make([]byte, maxPictureBytes+1))
	write("exact.jpg", make([]byte, maxPictureBytes))
	os.Symlink("/etc/passwd", filepath.Join(out, "link.png"))
	os.Mkdir(filepath.Join(out, "dir.png"), 0o755)
	if err := syscall.Mkfifo(filepath.Join(out, "pipe.png"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, want string }{
		{"link.png", "link"}, {"dir.png", "not a plain file"}, {"pipe.png", "not a plain file"}, {"empty.png", "empty"},
		{"big.png", "over the limit"}, {"missing.png", "not in /out"}, {"../ok.png", "allowed file name"}, {"sub/ok.png", "allowed file name"},
		{".hidden.png", "allowed file name"}, {"ok.gif", "allowed file name"}, {"OK.PNG", "allowed file name"}, {"", "allowed file name"},
	} {
		for _, data := range []bool{false, true} {
			_, err := openPicture(out, c.name, data)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%q (data %v): %v, want %q", c.name, data, err, c.want)
			}
		}
	}
	if b, err := openPicture(out, "ok.png", true); err != nil || string(b) != "data" {
		t.Errorf("ok.png: %q, %v", b, err)
	}
	if _, err := openPicture(out, "exact.jpg", true); err != nil {
		t.Errorf("a file of exactly the limit: %v", err)
	}
}

func TestPictureNames(t *testing.T) {
	got := pictureNames([]ScreenshotAnswer{{Image: "a.png", Before: "b.png"}, {Image: "a.png"}, {Image: "c.png", NewView: true}})
	if strings.Join(got, ",") != "a.png,b.png,c.png" {
		t.Errorf("names: %v", got)
	}
}

func TestHubUpload(t *testing.T) {
	var gotBody, gotType, gotName, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, 100)
		n, _ := r.Body.Read(b)
		gotBody, gotType, gotName, gotAuth = string(b[:n]), r.Header.Get("Content-Type"), r.URL.Query().Get("name"), r.Header.Get("Authorization")
		w.Write([]byte(`{"id":42,"width":3,"height":4}`))
	}))
	defer srv.Close()
	id, status, err := newHub(srv.URL, "tok").upload(context.Background(), 7, "a b.png", []byte("pic"))
	if err != nil || id != 42 || status != 200 {
		t.Fatalf("upload: %d, %d, %v", id, status, err)
	}
	if gotBody != "pic" || gotType != "application/octet-stream" || gotName != "a b.png" || gotAuth != "Bearer tok" {
		t.Errorf("sent %q, %q, %q, %q", gotBody, gotType, gotName, gotAuth)
	}
}
