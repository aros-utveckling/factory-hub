package web

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

// galleryPageSize is how many images one Gallery page shows.
const galleryPageSize = 48

type galleryPlace struct {
	Href  string
	Label string
	Uses  string
}

type galleryItem struct {
	store.Image
	Project  string
	Full     string // full-size route, from the first place
	Captions []string
	By       string // "human" or "worker"
	ByName   string
	Places   []galleryPlace
}

type galleryData struct {
	baseData
	One    *store.Project
	Items  []galleryItem
	Older  int64 // before= of the next page, 0 when none
	Newest bool  // this is a later page
	Choose chooseNote
}

// handleGallery serves GET /gallery: every image the hub holds, newest first,
// for the chosen project. It never reads the image folder.
func (s *Server) handleGallery(w http.ResponseWriter, r *http.Request) {
	data := galleryData{baseData: s.baseData(r)}
	_, one := s.scope(r)
	data.One = one
	var pid int64
	if one != nil {
		pid = one.ID
	}
	before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	if before < 0 {
		before = 0
	}
	size := s.galleryPageSize
	if size < 1 {
		size = galleryPageSize
	}
	imgs, more, err := s.store.GalleryImages(pid, before, size)
	if err != nil {
		serverError(w, err)
		return
	}
	names, err := s.store.ActorNames()
	if err != nil {
		serverError(w, err)
		return
	}
	for _, g := range imgs {
		it := galleryItem{Image: g.Image, Project: g.ProjectName, ByName: names[g.Who]}
		if it.ByName == "" {
			it.ByName = g.Who
		}
		it.By = "human"
		if strings.HasPrefix(g.Who, "worker:") {
			it.By = "worker"
		}
		seen := map[string]bool{}
		for i, p := range g.Places {
			var pl galleryPlace
			switch {
			case p.SessionID != 0:
				pl.Href = fmt.Sprintf("/sessions/%d", p.SessionID)
				pl.Label = fmt.Sprintf("Session %d", p.SessionID)
				if i == 0 {
					it.Full = fmt.Sprintf("/sessions/%d/images/%d", p.SessionID, g.ID)
				}
			case p.EpicID != 0:
				pl.Href = fmt.Sprintf("/epics/%d", p.EpicID)
				pl.Label = fmt.Sprintf("E%d %s", p.EpicNo, p.EpicTitle)
				if i == 0 {
					it.Full = fmt.Sprintf("/epics/%d/images/%d", p.EpicID, g.ID)
				}
			default:
				pl.Href = fmt.Sprintf("/projects/%d/requirements/%d", p.ProjectID, p.RequirementNo)
				pl.Label = fmt.Sprintf("R%d %s", p.RequirementNo, p.RequirementTitle)
				if i == 0 {
					it.Full = fmt.Sprintf("/projects/%d/requirements/%d/images/%d", p.ProjectID, p.RequirementNo, g.ID)
				}
			}
			pl.Uses = strings.Join(p.Uses, ", ")
			it.Places = append(it.Places, pl)
			for _, c := range p.Captions {
				if !seen[c] {
					seen[c] = true
					it.Captions = append(it.Captions, c)
				}
			}
		}
		data.Items = append(data.Items, it)
	}
	if more && len(imgs) > 0 {
		data.Older = imgs[len(imgs)-1].ID
	}
	data.Newest = before > 0
	data.Choose = chooseNote{For: "see one project's images only", NoProjects: len(data.ChoiceProjects) == 0}
	data.Active = "gallery"
	render(w, s.galleryTmpl, "layout", data)
}
