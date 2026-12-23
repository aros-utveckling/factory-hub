package store

import (
	"fmt"
	"reflect"
	"testing"
	"time"
)

type gx struct {
	imgSetup
	t *testing.T
}

func (x gx) exec(q string, a ...any) int64 {
	x.t.Helper()
	r, err := x.s.DB().Exec(q, a...)
	if err != nil {
		x.t.Fatalf("%s: %v", q, err)
	}
	id, _ := r.LastInsertId()
	return id
}

func (x gx) image(file, at, who string) int64 {
	return x.exec(`INSERT INTO images(file, original_name, content_type, size, width, height, sha256, created_at, who) VALUES (?,?,?,?,?,?,?,?,?)`,
		file, file, "image/png", 1, 2, 3, "a", at, who)
}

func (x gx) epic(pid, no int64) int64 {
	return x.exec(`INSERT INTO epics(project_id, number, state, goal, criteria, test_note, priority, branch, created_at) VALUES (?,?,?,?,?,?,?,?,?)`,
		pid, no, "active", fmt.Sprintf("goal %d", no), "c", "t", 3, fmt.Sprintf("b%d-%d", pid, no), "2026-12-20T10:00:00Z")
}

func (x gx) run(epic int64) int64 {
	task := x.exec(`INSERT INTO tasks(kind, project_id, state, epic_id, created_at) VALUES ('review', ?, 'done', ?, 'x')`, x.pid, epic)
	return x.exec(`INSERT INTO runs(task_id, worker_id, slot, started_at, lease_end) VALUES (?,?,?,?,?)`, task, x.wid, "work", "x", "x")
}

func (x gx) req(pid, no int64) int64 {
	return x.exec(`INSERT INTO requirements(project_id, number, created_at) VALUES (?,?,'x')`, pid, no)
}

func (x gx) version(req, v int64, state, title string) int64 {
	return x.exec(`INSERT INTO requirement_versions(requirement_id, version, state, title, body, priority, created_at, created_by, updated_at, updated_by) VALUES (?,?,?,?,'b',3,'x','u','x','u')`,
		req, v, state, title)
}

func newGx(t *testing.T) gx { return gx{newImgSetup(t), t} }

func ids(items []GalleryImage) []int64 {
	var o []int64
	for _, g := range items {
		o = append(o, g.ID)
	}
	return o
}

func TestGallerySources(t *testing.T) {
	x := newGx(t)
	hm := x.image("hm.png", "2026-12-20T10:01:00Z", "user:1")
	wr := x.image("wr.png", "2026-12-20T10:02:00Z", "worker:1")
	dg := x.image("dg.png", "2026-12-20T10:03:00Z", "worker:1")
	fb := x.image("fb.png", "2026-12-20T10:04:00Z", "user:1")
	sc := x.image("sc.png", "2026-12-20T10:05:00Z", "worker:1")
	bf := x.image("bf.png", "2026-12-20T10:06:00Z", "worker:1")
	rf := x.image("rf.png", "2026-12-20T10:07:00Z", "user:1")
	m1 := x.msg("human")
	m2 := x.msg("worker")
	x.exec(`INSERT INTO message_images(message_id, image_id, position) VALUES (?,?,0)`, m1, hm)
	x.exec(`INSERT INTO message_images(message_id, image_id, position, caption) VALUES (?,?,0,'a reply')`, m2, wr)
	e := x.epic(x.pid, 4)
	x.exec(`INSERT INTO epic_images(epic_id, image_id, position, caption) VALUES (?,?,0,'diagram cap')`, e, dg)
	ev := x.exec(`INSERT INTO epic_events(epic_id, from_state, to_state, at, who) VALUES (?,'review','active','x','u')`, e)
	x.exec(`INSERT INTO epic_event_images(event_id, image_id, position) VALUES (?,?,0)`, ev, fb)
	run := x.run(e)
	x.exec(`INSERT INTO review_screenshots(run_id, position, caption, size, image_id, before_id) VALUES (?,0,'shot','phone',?,?)`, run, sc, bf)
	r := x.req(x.pid, 5)
	x.exec(`INSERT INTO requirement_images(version_id, image_id, position, caption) VALUES (?,?,0,'ref cap')`, x.version(r, 1, "approved", "Req five"), rf)

	got, more, err := x.s.GalleryImages(0, 0, 50)
	if err != nil || more {
		t.Fatal(more, err)
	}
	if want := []int64{rf, bf, sc, fb, dg, wr, hm}; !reflect.DeepEqual(ids(got), want) {
		t.Fatalf("order %v want %v", ids(got), want)
	}
	chk := func(g GalleryImage, who string, p GalleryPlace) {
		t.Helper()
		if g.Who != who || g.ProjectID != x.pid || g.ProjectName != "p" || len(g.Places) != 1 || !reflect.DeepEqual(g.Places[0], p) {
			t.Errorf("%s: %+v", g.File, g)
		}
	}
	chk(got[0], "user:1", GalleryPlace{RequirementID: r, RequirementNo: 5, RequirementTitle: "Req five", ProjectID: x.pid, Uses: []string{UseReference}, Captions: []string{"ref cap"}})
	ep := GalleryPlace{EpicID: e, EpicNo: 4, EpicTitle: "goal 4", ProjectID: x.pid}
	with := func(use string, caps ...string) GalleryPlace {
		p := ep
		p.Uses = []string{use}
		p.Captions = caps
		return p
	}
	chk(got[1], "worker:1", with(UseBefore, "shot"))
	chk(got[2], "worker:1", with(UseScreenshot, "shot"))
	chk(got[3], "user:1", with(UseFeedback))
	chk(got[4], "worker:1", with(UseDiagram, "diagram cap"))
	chk(got[5], "worker:1", GalleryPlace{SessionID: x.ss, ProjectID: x.pid, Uses: []string{UseMessage}, Captions: []string{"a reply"}})
	chk(got[6], "user:1", GalleryPlace{SessionID: x.ss, ProjectID: x.pid, Uses: []string{UseMessage}})
}

func TestGalleryOneImageManyPlaces(t *testing.T) {
	x := newGx(t)
	im := x.image("a.png", "2026-12-20T10:01:00Z", "user:1")
	m := x.msg("human")
	x.exec(`INSERT INTO message_images(message_id, image_id, position) VALUES (?,?,0)`, m, im)
	r := x.req(x.pid, 2)
	x.exec(`INSERT INTO requirement_images(version_id, image_id, position, caption) VALUES (?,?,0,'old')`, x.version(r, 1, "replaced", "Old"), im)
	x.exec(`INSERT INTO requirement_images(version_id, image_id, position, caption) VALUES (?,?,0,'new')`, x.version(r, 2, "approved", "New"), im)
	e := x.epic(x.pid, 1)
	run := x.run(e)
	x.exec(`INSERT INTO review_screenshots(run_id, position, caption, size, image_id, before_id) VALUES (?,0,'',  'phone',?,?)`, run, im, im)

	got, _, err := x.s.GalleryImages(0, 0, 10)
	if err != nil || len(got) != 1 {
		t.Fatal(got, err)
	}
	ps := got[0].Places
	if len(ps) != 3 || ps[0].SessionID != x.ss || ps[1].EpicID != e || ps[2].RequirementID != r {
		t.Fatalf("places %+v", ps)
	}
	if !reflect.DeepEqual(ps[1].Uses, []string{UseScreenshot, UseBefore}) {
		t.Errorf("uses %v", ps[1].Uses)
	}
	if ps[2].RequirementTitle != "New" || !reflect.DeepEqual(ps[2].Captions, []string{"new", "old"}) {
		t.Errorf("req place %+v", ps[2])
	}
}

func TestGalleryProjectFilter(t *testing.T) {
	x := newGx(t)
	p2, err := x.s.CreateProject(Project{Name: "other", RepoURL: "https://example.com/o.git", BaseBranch: "main", TestApproach: "t"})
	if err != nil {
		t.Fatal(err)
	}
	a := x.image("a.png", "2026-12-20T10:01:00Z", "u")
	b := x.image("b.png", "2026-12-20T10:02:00Z", "u")
	m := x.msg("human")
	x.exec(`INSERT INTO message_images(message_id, image_id, position) VALUES (?,?,0)`, m, a)
	x.exec(`INSERT INTO requirement_images(version_id, image_id, position) VALUES (?,?,0)`, x.version(x.req(p2, 1), 1, "draft", "T"), b)

	one, _, _ := x.s.GalleryImages(x.pid, 0, 10)
	if !reflect.DeepEqual(ids(one), []int64{a}) {
		t.Errorf("project 1: %v", ids(one))
	}
	all, _, _ := x.s.GalleryImages(0, 0, 10)
	if !reflect.DeepEqual(ids(all), []int64{b, a}) || all[0].ProjectName != "other" || all[1].ProjectName != "p" {
		t.Errorf("all: %+v", all)
	}
}

func TestGalleryOrderAndPaging(t *testing.T) {
	x := newGx(t)
	m := x.msg("human")
	add := func(i int, at string) int64 {
		id := x.image(fmt.Sprintf("i%d.png", i), at, "u")
		x.exec(`INSERT INTO message_images(message_id, image_id, position) VALUES (?,?,?)`, m, id, i)
		return id
	}
	var all []int64
	for i := 0; i < 27; i++ {
		at := time.Date(2026, 12, 20, 10, i/5, 0, 0, time.UTC).Format(time.RFC3339) // groups of 5 share a time
		all = append(all, add(i, at))
	}
	var seen []int64
	before := int64(0)
	for page := 0; ; page++ {
		got, more, err := x.s.GalleryImages(0, before, 10)
		if err != nil {
			t.Fatal(err)
		}
		seen = append(seen, ids(got)...)
		if page == 0 {
			add(100, "2026-12-20T12:00:00Z") // newer image between pages
			add(101, "2026-12-20T10:00:00Z") // older image with a lower... higher id than all
		}
		if !more {
			if page != 2 {
				t.Errorf("last page %d", page)
			}
			break
		}
		before = got[len(got)-1].ID
	}
	// the page-1 image added later with an old time is found on a later page
	if len(seen) != 28 {
		t.Fatalf("seen %d: %v", len(seen), seen)
	}
	dup := map[int64]bool{}
	for _, id := range seen {
		if dup[id] {
			t.Errorf("twice: %d", id)
		}
		dup[id] = true
	}
	for i := 0; i < 27; i++ {
		if !dup[all[i]] {
			t.Errorf("missing %d", all[i])
		}
	}
	first, _, _ := x.s.GalleryImages(0, 0, 100)
	for i := 1; i < len(first); i++ {
		a, b := first[i-1], first[i]
		if a.At < b.At || (a.At == b.At && a.ID < b.ID) {
			t.Fatalf("order at %d: %+v %+v", i, a.Image, b.Image)
		}
	}
	unk, _, _ := x.s.GalleryImages(0, 99999, 5)
	top, _, _ := x.s.GalleryImages(0, 0, 5)
	if !reflect.DeepEqual(ids(unk), ids(top)) {
		t.Errorf("unknown before: %v vs %v", ids(unk), ids(top))
	}
}

func TestGalleryLeavesOutImagesWithoutPlace(t *testing.T) {
	x := newGx(t)
	run := x.run(x.epic(x.pid, 1))
	up := x.image("up.png", "2026-12-20T10:01:00Z", "w")
	x.exec(`INSERT INTO run_images(run_id, image_id, sha256) VALUES (?,?,'a')`, run, up)
	x.image("loose.png", "2026-12-20T10:02:00Z", "u")
	got, more, err := x.s.GalleryImages(0, 0, 10)
	if err != nil || more || len(got) != 0 {
		t.Errorf("%+v %v %v", got, more, err)
	}
}

// msg adds a message row and returns its ID.
func (x gx) msg(author string) int64 {
	return x.exec(`INSERT INTO messages(session_id, author, who, body, created_at) VALUES (?,?,?,?,?)`, x.ss, author, author, "b", "x")
}
