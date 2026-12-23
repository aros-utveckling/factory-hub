package store

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/clock"
)

type imgSetup struct {
	s            *Store
	clk          *clock.Fake
	pid, wid, ss int64
	token        string
}

func newImgSetup(t *testing.T) imgSetup {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC))
	s, err := Open(t.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	pid, err := s.CreateProject(Project{Name: "p", RepoURL: "https://example.com/p.git", BaseBranch: "main", TestApproach: "go test"})
	if err != nil {
		t.Fatal(err)
	}
	wid, token, err := s.CreateWorker("w")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB().Exec(`INSERT INTO worker_projects(worker_id, project_id) VALUES (?, ?)`, wid, pid); err != nil {
		t.Fatal(err)
	}
	ss, err := s.OpenSession(pid, wid)
	if err != nil {
		t.Fatal(err)
	}
	return imgSetup{s, clk, pid, wid, ss, token}
}

func img(file string) Image {
	return Image{File: file, Name: file, ContentType: "image/png", Size: 10, Width: 2, Height: 3, SHA256: strings.Repeat("a", 64)}
}

func count(t *testing.T, s *Store, table string) int {
	t.Helper()
	var n int
	if err := s.DB().QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestImagesSendAndRead(t *testing.T) {
	x := newImgSetup(t)
	if _, err := x.s.SendMessageImages(x.ss, "user:1", "  look  ", []Image{img("a.png"), img("b.png")}); err != nil {
		t.Fatal(err)
	}
	if _, err := x.s.SendMessageImages(x.ss, "user:1", "", []Image{img("c.png")}); err != nil {
		t.Fatal(err)
	}
	if _, err := x.s.SendMessage(x.ss, "user:1", "plain"); err != nil {
		t.Fatal(err)
	}
	ms, err := x.s.Messages(x.ss)
	if err != nil || len(ms) != 3 {
		t.Fatalf("messages: %+v %v", ms, err)
	}
	if ms[0].Text != "look" || len(ms[0].Images) != 2 || ms[0].Images[0].File != "a.png" || ms[0].Images[1].File != "b.png" {
		t.Errorf("first: %+v", ms[0])
	}
	if ms[1].Text != "" || len(ms[1].Images) != 1 || ms[1].Images[0].File != "c.png" {
		t.Errorf("second: %+v", ms[1])
	}
	if ms[2].Text != "plain" || len(ms[2].Images) != 0 {
		t.Errorf("third: %+v", ms[2])
	}
	if ms[0].Images[0].Width != 2 || ms[0].Images[0].Height != 3 || ms[0].Images[0].Who != "user:1" || ms[0].Images[0].At == "" {
		t.Errorf("facts: %+v", ms[0].Images[0])
	}
}

func TestImagesRefusals(t *testing.T) {
	x := newImgSetup(t)
	var ve *ValidationError
	if _, err := x.s.SendMessageImages(x.ss, "u", " ", nil); !errors.As(err, &ve) {
		t.Errorf("empty: %v", err)
	}
	if _, err := x.s.SendMessage(x.ss, "u", ""); !errors.As(err, &ve) {
		t.Errorf("empty plain: %v", err)
	}
	if err := x.s.CloseSession(x.ss, "u"); err != nil {
		t.Fatal(err)
	}
	if _, err := x.s.SendMessageImages(x.ss, "u", "hi", []Image{img("a.png")}); !errors.Is(err, ErrConflict) {
		t.Errorf("closed: %v", err)
	}
	if n := count(t, x.s, "images"); n != 0 {
		t.Errorf("%d image rows after refusals", n)
	}
}

func TestImagesRollback(t *testing.T) {
	x := newImgSetup(t)
	if _, err := x.s.SendMessageImages(x.ss, "u", "first", []Image{img("a.png")}); err != nil {
		t.Fatal(err)
	}
	// The second image repeats a file name, so the transaction fails.
	if _, err := x.s.SendMessageImages(x.ss, "u", "second", []Image{img("b.png"), img("a.png")}); err == nil {
		t.Fatal("duplicate file accepted")
	}
	if m, i, l := count(t, x.s, "messages"), count(t, x.s, "images"), count(t, x.s, "message_images"); m != 1 || i != 1 || l != 1 {
		t.Errorf("rows after rollback: messages %d images %d links %d", m, i, l)
	}
}

func TestCleanImageName(t *testing.T) {
	for in, want := range map[string]string{
		"cat.png":                "cat.png",
		"../../etc/passwd":       "passwd",
		`C:\Users\me\pic.jpg`:    "pic.jpg",
		"a\r\nb\x00c\td.png":     "abcd.png",
		"":                       "image",
		"..":                     "image",
		"dir/":                   "image",
		strings.Repeat("é", 300): strings.Repeat("é", 200),
		"  spaced name.gif  ":    "spaced name.gif",
		"x\u2028y.png":           "xy.png",
	} {
		if got := CleanImageName(in); got != want {
			t.Errorf("CleanImageName(%q) = %q, want %q", in, got, want)
		}
	}
	x := newImgSetup(t)
	im := img("a.png")
	im.Name = "../x\ny.png"
	x.s.SendMessageImages(x.ss, "u", "", []Image{im})
	ms, _ := x.s.Messages(x.ss)
	if ms[0].Images[0].Name != "xy.png" {
		t.Errorf("stored name %q", ms[0].Images[0].Name)
	}
}

func TestSessionImage(t *testing.T) {
	x := newImgSetup(t)
	x.s.SendMessageImages(x.ss, "u", "hi", []Image{img("a.png")})
	ms, _ := x.s.Messages(x.ss)
	id := ms[0].Images[0].ID
	if im, err := x.s.SessionImage(x.ss, id); err != nil || im.File != "a.png" {
		t.Fatalf("lookup: %+v %v", im, err)
	}
	if _, err := x.s.SessionImage(x.ss+1, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("other session: %v", err)
	}
	if _, err := x.s.SessionImage(x.ss, id+99); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown image: %v", err)
	}
}

func TestRunImage(t *testing.T) {
	x := newImgSetup(t)
	x.s.SendMessageImages(x.ss, "u", "one", []Image{img("a.png")})
	ms, _ := x.s.Messages(x.ss)
	first := ms[0].Images[0].ID
	c, err := x.s.Claim(x.wid, x.token, ClaimRequest{Kinds: []string{KindWrite}})
	if err != nil || c == nil || c.Write == nil {
		t.Fatalf("claim: %+v %v", c, err)
	}
	run := c.Run.ID
	if im, err := x.s.RunImage(x.wid, run, first); err != nil || im.File != "a.png" {
		t.Fatalf("own image: %+v %v", im, err)
	}
	// A message sent after the claim is not received by the run.
	x.s.SendMessageImages(x.ss, "u", "two", []Image{img("b.png")})
	ms, _ = x.s.Messages(x.ss)
	later := ms[1].Images[0].ID
	if _, err := x.s.RunImage(x.wid, run, later); !errors.Is(err, ErrNotFound) {
		t.Errorf("unreceived message: %v", err)
	}
	// An image in another session.
	pid2, _ := x.s.CreateProject(Project{Name: "q", RepoURL: "https://example.com/q.git", BaseBranch: "main", TestApproach: "go test"})
	w2, _, _ := x.s.CreateWorker("w2")
	x.s.DB().Exec(`INSERT INTO worker_projects(worker_id, project_id) VALUES (?, ?)`, w2, pid2)
	ss2, err := x.s.OpenSession(pid2, w2)
	if err != nil {
		t.Fatal(err)
	}
	x.s.SendMessageImages(ss2, "u", "other", []Image{img("o.png")})
	ms2, _ := x.s.Messages(ss2)
	if _, err := x.s.RunImage(x.wid, run, ms2[0].Images[0].ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("other session: %v", err)
	}
	if _, err := x.s.RunImage(w2, run, first); !errors.Is(err, ErrNotYourRun) {
		t.Errorf("other worker: %v", err)
	}
	if _, err := x.s.RunImage(x.wid, run+50, first); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown run: %v", err)
	}
	// The lease ends.
	x.clk.Advance(24 * time.Hour)
	var re *RunEndedError
	if _, err := x.s.RunImage(x.wid, run, first); !errors.As(err, &re) || re.Reason != "expired" {
		t.Errorf("expired lease: %v", err)
	}
	// A reported run.
	x.clk.Advance(-24 * time.Hour)
	if _, err := x.s.SubmitReport(x.wid, run, Report{Outcome: OutcomeSuccess, Summary: "ok", Reply: "r"}); err != nil {
		t.Fatal(err)
	}
	if _, err := x.s.RunImage(x.wid, run, first); !errors.As(err, &re) || re.Reason != "already_reported" {
		t.Errorf("reported run: %v", err)
	}
}

// A database from an older release keeps its rows, its old messages have no
// images, and a message with an image can be added to its open session.
func TestImagesUpgradeFrom010(t *testing.T) {
	dir := load010(t)
	clk := clock.NewFake(time.Date(2026, 12, 18, 10, 12, 0, 0, time.UTC))
	s, err := Open(dir, clk)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if count(t, s, "images") != 0 || count(t, s, "message_images") != 0 {
		t.Fatal("new tables are not empty")
	}
	before := count(t, s, "messages")
	ms, err := s.Messages(1)
	if err != nil || len(ms) == 0 || len(ms[0].Images) != 0 || ms[0].Text == "" {
		t.Fatalf("old messages: %+v %v", ms, err)
	}
	if _, err := s.SendMessageImages(1, "user:42", "with a picture", []Image{img("a.png")}); err != nil {
		t.Fatal(err)
	}
	ms, _ = s.Messages(1)
	if len(ms) != before+1 || len(ms[len(ms)-1].Images) != 1 {
		t.Errorf("after send: %+v", ms)
	}
}

// 0013 only adds: a message image written the way the 0012 hub wrote it
// still reads back, with the defaults of the new columns.
func TestMigration0013KeepsImages(t *testing.T) {
	x := newImgSetup(t)
	db := x.s.DB()
	res, err := db.Exec(`INSERT INTO messages(session_id, author, who, body, created_at) VALUES (?, 'human', 'user:1', 'hi', '2026-12-20T10:00:00Z')`, x.ss)
	if err != nil {
		t.Fatal(err)
	}
	mid, _ := res.LastInsertId()
	r, err := db.Exec(`INSERT INTO images(file, original_name, content_type, size, width, height, sha256, created_at, who)
		VALUES ('old.png', 'old.png', 'image/png', 10, 2, 3, 'x', '2026-12-20T10:00:00Z', 'user:1')`)
	if err != nil {
		t.Fatal(err)
	}
	iid, _ := r.LastInsertId()
	if _, err := db.Exec(`INSERT INTO message_images(message_id, image_id, position) VALUES (?, ?, 1)`, mid, iid); err != nil {
		t.Fatal(err)
	}
	ms, err := x.s.Messages(x.ss)
	if err != nil || len(ms) != 1 || len(ms[0].Images) != 1 || ms[0].Images[0].Caption != "" {
		t.Fatalf("%+v %v", ms, err)
	}
	var offered, picked int
	if err := db.QueryRow(`SELECT offered, picked FROM message_images WHERE message_id = ?`, mid).Scan(&offered, &picked); err != nil || offered != 0 || picked != 0 {
		t.Fatal(offered, picked, err)
	}
	for _, tb := range []string{"image_choices", "epic_images"} {
		if n := count(t, x.s, tb); n != 0 {
			t.Fatalf("%s has %d rows", tb, n)
		}
	}
}
