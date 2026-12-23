package worker

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestReadRepoFileRules(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "clone")
	outside := filepath.Join(base, "outside.png")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(dir, "docs"), 0o755))
	must(os.MkdirAll(filepath.Join(dir, ".git", "x"), 0o755))
	must(os.MkdirAll(filepath.Join(dir, ".GIT"), 0o755))
	must(os.WriteFile(filepath.Join(dir, "docs", "a.png"), []byte("SECRET-A"), 0o644))
	must(os.WriteFile(filepath.Join(dir, ".git", "x", "b.png"), []byte("SECRET-B"), 0o644))
	must(os.WriteFile(filepath.Join(dir, ".GIT", "c.png"), []byte("SECRET-C"), 0o644))
	must(os.WriteFile(outside, []byte("SECRET-OUT"), 0o644))
	must(os.Symlink(outside, filepath.Join(dir, "link.png")))
	must(os.Symlink(filepath.Join(dir, "docs", "a.png"), filepath.Join(dir, "inlink.png")))
	must(os.Symlink(base, filepath.Join(dir, "linkdir")))
	must(os.Symlink("docs", filepath.Join(dir, "docslink")))
	must(syscall.Mkfifo(filepath.Join(dir, "pipe.png"), 0o644))
	big := filepath.Join(dir, "big.png")
	must(os.WriteFile(big, nil, 0o644))
	must(os.Truncate(big, maxImageSize+1))

	ok := []string{"docs/a.png", "./docs/a.png", "docs/../docs/a.png", filepath.Join(dir, "docs", "a.png")}
	for _, p := range ok {
		got, err := readRepoFile(dir, p)
		if err != nil || string(got) != "SECRET-A" {
			t.Errorf("%q: want the file, got %q, %v", p, got, err)
		}
	}
	bad := map[string]string{
		"/etc/passwd":                            "outside",
		outside:                                  "outside",
		"../outside.png":                         "outside",
		"docs/../../outside.png":                 "outside",
		".git/x/b.png":                           ".git",
		".GIT/c.png":                             ".git",
		filepath.Join(dir, ".git", "x", "b.png"): ".git",
		"link.png":                               "link",
		"inlink.png":                             "link",
		"linkdir/outside.png":                    "link",
		"docslink/a.png":                         "link",
		"docs":                                   "folder",
		"pipe.png":                               "plain file",
		"missing.png":                            "no such file",
		"big.png":                                "over",
		"":                                       "",
	}
	for p, why := range bad {
		got, err := readRepoFile(dir, p)
		if err == nil {
			t.Errorf("%q: accepted", p)
			continue
		}
		if len(got) != 0 || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%q: content leaked: %q %v", p, got, err)
		}
		if !strings.Contains(err.Error(), why) {
			t.Errorf("%q: reason %q lacks %q", p, err, why)
		}
	}
}

func TestReadAnswerImagesLimits(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.png"), []byte("x"), 0o644)
	if _, _, p := readAnswerImages(dir, []AnswerImage{{Path: "a.png"}}, false); len(p) == 0 {
		t.Error("a missing caption was accepted")
	}
	if _, _, p := readAnswerImages(dir, []AnswerImage{{Caption: "a\nb", Path: "a.png"}}, false); len(p) == 0 {
		t.Error("a two-line caption was accepted")
	}
	many := make([]AnswerImage, 11)
	for i := range many {
		many[i] = AnswerImage{Caption: "c", Path: "a.png"}
	}
	if _, _, p := readAnswerImages(dir, many, false); len(p) == 0 {
		t.Error("11 images were accepted")
	}
	out, _, p := readAnswerImages(dir, many[:2], false)
	if len(p) != 0 || len(out) != 2 || out[0].Name != "a.png" {
		t.Errorf("got %+v %v", out, p)
	}
}
