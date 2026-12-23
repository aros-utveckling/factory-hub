package store

import (
	"sort"
	"strings"
)

// Kinds of use of an image in a place.
const (
	UseMessage    = "message"    // image in a session message or reply
	UseDiagram    = "diagram"    // diagram on a proposed epic
	UseFeedback   = "feedback"   // image sent with feedback on an epic
	UseScreenshot = "screenshot" // review screenshot (the after picture)
	UseBefore     = "before"     // before picture of a review screenshot
	UseReference  = "reference"  // reference picture on a requirement
)

var useOrder = []string{UseMessage, UseDiagram, UseFeedback, UseScreenshot, UseBefore, UseReference}

// GalleryPlace is one page an image belongs to. Exactly one of SessionID,
// EpicID and RequirementID is set.
type GalleryPlace struct {
	SessionID int64

	EpicID    int64
	EpicNo    int64
	EpicTitle string // the epic's goal

	RequirementID    int64
	RequirementNo    int64
	RequirementTitle string // title of the newest version that holds the image

	ProjectID int64
	Uses      []string // kinds of use here, in a fixed order
	Captions  []string // distinct, not empty; the newest version's first
}

// GalleryImage is an image with the project it is in and all its places.
type GalleryImage struct {
	Image
	ProjectID   int64
	ProjectName string
	Places      []GalleryPlace
}

// galleryPlaces lists every use of an image as one row. Columns: image_id,
// use, project_id, session_id, epic_id, epic_no, epic_title, requirement_id,
// requirement_no, requirement_title, caption, version.
//
// An image without a row here is not in the gallery: a review upload that no
// reported screenshot uses (run_images only), and a picture taken off a draft.
// Neither has a page to link to.
const galleryPlaces = `
SELECT mi.image_id AS image_id, 'message' AS use, ws.project_id AS project_id, ws.id AS session_id,
       0 AS epic_id, 0 AS epic_no, '' AS epic_title, 0 AS requirement_id, 0 AS requirement_no, '' AS requirement_title,
       mi.caption AS caption, 0 AS version
  FROM message_images mi JOIN messages m ON m.id = mi.message_id JOIN writing_sessions ws ON ws.id = m.session_id
UNION ALL
SELECT ei.image_id, 'diagram', e.project_id, 0, e.id, e.number, e.goal, 0, 0, '', ei.caption, 0
  FROM epic_images ei JOIN epics e ON e.id = ei.epic_id
UNION ALL
SELECT eei.image_id, 'feedback', e.project_id, 0, e.id, e.number, e.goal, 0, 0, '', '', 0
  FROM epic_event_images eei JOIN epic_events ev ON ev.id = eei.event_id JOIN epics e ON e.id = ev.epic_id
UNION ALL
SELECT rs.image_id, 'screenshot', e.project_id, 0, e.id, e.number, e.goal, 0, 0, '', rs.caption, 0
  FROM review_screenshots rs JOIN runs r ON r.id = rs.run_id JOIN tasks t ON t.id = r.task_id JOIN epics e ON e.id = t.epic_id
UNION ALL
SELECT rs.before_id, 'before', e.project_id, 0, e.id, e.number, e.goal, 0, 0, '', rs.caption, 0
  FROM review_screenshots rs JOIN runs r ON r.id = rs.run_id JOIN tasks t ON t.id = r.task_id JOIN epics e ON e.id = t.epic_id
 WHERE rs.before_id IS NOT NULL
UNION ALL
SELECT ri.image_id, 'reference', q.project_id, 0, 0, 0, '', q.id, q.number, v.title, ri.caption, v.version
  FROM requirement_images ri JOIN requirement_versions v ON v.id = ri.version_id JOIN requirements q ON q.id = v.requirement_id
`

// GalleryImages returns one page of images, newest first (created_at, then
// id, both descending). projectID 0 means all projects. before 0 means from
// the newest; otherwise only images older than that image, by the same pair,
// so new images do not move the pages. An unknown before gives the first page.
// more tells whether older images exist. It reads only: two queries per page.
func (s *Store) GalleryImages(projectID, before int64, limit int) (items []GalleryImage, more bool, err error) {
	if limit < 1 {
		limit = 1
	}
	var cond, args = "", []any{projectID, projectID}
	if before != 0 {
		var at string
		var id int64
		if e := s.db.QueryRow(`SELECT created_at, id FROM images WHERE id = ?`, before).Scan(&at, &id); e == nil {
			cond = ` AND (i.created_at < ? OR (i.created_at = ? AND i.id < ?))`
			args = append(args, at, at, id)
		}
	}
	args = append(args, limit+1)
	rows, err := s.db.Query(`WITH pl AS (`+galleryPlaces+`)
SELECT i.id, i.file, i.original_name, i.content_type, i.size, i.width, i.height, i.sha256, i.created_at, i.who
  FROM images i
 WHERE EXISTS (SELECT 1 FROM pl WHERE pl.image_id = i.id AND (? = 0 OR pl.project_id = ?))`+cond+`
 ORDER BY i.created_at DESC, i.id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	byID := map[int64]int{}
	for rows.Next() {
		var g GalleryImage
		im := &g.Image
		if err := rows.Scan(&im.ID, &im.File, &im.Name, &im.ContentType, &im.Size, &im.Width, &im.Height, &im.SHA256, &im.At, &im.Who); err != nil {
			return nil, false, err
		}
		byID[im.ID] = len(items)
		items = append(items, g)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	rows.Close()
	if len(items) > limit {
		items, more = items[:limit], true
	}
	if len(items) == 0 {
		return nil, false, nil
	}
	ids := make([]any, 0, len(items))
	for _, g := range items {
		ids = append(ids, g.ID)
	}
	marks := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	pr, err := s.db.Query(`WITH pl AS (`+galleryPlaces+`)
SELECT pl.image_id, pl.use, pl.project_id, p.name, pl.session_id, pl.epic_id, pl.epic_no, pl.epic_title,
       pl.requirement_id, pl.requirement_no, pl.requirement_title, pl.caption
  FROM pl JOIN projects p ON p.id = pl.project_id
 WHERE pl.image_id IN (`+marks+`)
 ORDER BY pl.image_id, pl.version DESC, pl.project_id`, ids...)
	if err != nil {
		return nil, false, err
	}
	defer pr.Close()
	type key struct{ s, e, r int64 }
	index := map[int64]map[key]int{}
	for pr.Next() {
		var imgID int64
		var use, pname, caption string
		var p GalleryPlace
		if err := pr.Scan(&imgID, &use, &p.ProjectID, &pname, &p.SessionID, &p.EpicID, &p.EpicNo, &p.EpicTitle,
			&p.RequirementID, &p.RequirementNo, &p.RequirementTitle, &caption); err != nil {
			return nil, false, err
		}
		g := &items[byID[imgID]]
		if g.ProjectID == 0 || p.ProjectID == projectID {
			g.ProjectID, g.ProjectName = p.ProjectID, pname
		}
		m := index[imgID]
		if m == nil {
			m = map[key]int{}
			index[imgID] = m
		}
		k := key{p.SessionID, p.EpicID, p.RequirementID}
		i, ok := m[k]
		if !ok {
			i = len(g.Places)
			m[k] = i
			g.Places = append(g.Places, p)
		}
		pp := &g.Places[i]
		if !contains(pp.Uses, use) {
			pp.Uses = append(pp.Uses, use)
		}
		if c := strings.TrimSpace(caption); c != "" && !contains(pp.Captions, c) {
			pp.Captions = append(pp.Captions, c)
		}
	}
	if err := pr.Err(); err != nil {
		return nil, false, err
	}
	for i := range items {
		ps := items[i].Places
		sort.SliceStable(ps, func(a, b int) bool { return placeLess(ps[a], ps[b]) })
		for j := range ps {
			u := ps[j].Uses
			sort.Slice(u, func(a, b int) bool { return useRank(u[a]) < useRank(u[b]) })
		}
	}
	return items, more, nil
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func useRank(u string) int {
	for i, x := range useOrder {
		if x == u {
			return i
		}
	}
	return len(useOrder)
}

// placeLess orders session, epic, requirement, then by ID or number.
func placeLess(a, b GalleryPlace) bool {
	rank := func(p GalleryPlace) int {
		switch {
		case p.SessionID != 0:
			return 0
		case p.EpicID != 0:
			return 1
		}
		return 2
	}
	if ra, rb := rank(a), rank(b); ra != rb {
		return ra < rb
	}
	switch rank(a) {
	case 0:
		return a.SessionID < b.SessionID
	case 1:
		if a.ProjectID != b.ProjectID {
			return a.ProjectID < b.ProjectID
		}
		return a.EpicNo < b.EpicNo
	}
	if a.ProjectID != b.ProjectID {
		return a.ProjectID < b.ProjectID
	}
	return a.RequirementNo < b.RequirementNo
}
