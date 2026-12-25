package web

import (
	"embed"
	"html/template"
	"net/http"
	"slices"

	"github.com/aros-utveckling/factory-hub/internal/store"
	house "github.com/aros-utveckling/house-app/web"
	"github.com/aros-utveckling/house-style"
)

//go:embed templates
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

// funcs is house-style's template functions plus this app's own. when
// shows a stored time in the server's time zone, without fractions of a
// second (TQ-65).
func (s *Server) funcs() template.FuncMap {
	f := housestyle.Funcs()
	f["priorities"] = func() []int { return []int{5, 4, 3, 2, 1} }
	f["has"] = func(list []string, v string) bool { return slices.Contains(list, v) }
	f["hasID"] = func(list []int64, v int64) bool { return slices.Contains(list, v) }
	f["workerActor"] = store.WorkerActor
	f["isSetting"] = func(who string) bool { return who == store.SettingActor }
	f["holds"] = s.store.HoldsBack
	f["draftPics"] = func(project, number int64, pics []store.Image, changed bool, mark string) draftPics {
		return draftPics{Project: project, Number: number, Pics: pics, Mark: map[bool]string{true: mark, false: ""}[changed]}
	}
	f["imgW"] = func(im store.Image) int { w, _ := fitImage(im.Width, im.Height); return w }
	f["imgH"] = func(im store.Image) int { _, h := fitImage(im.Width, im.Height); return h }
	f["when"] = func(v string) string {
		if t := store.ParseTime(v); !t.IsZero() {
			return t.In(s.loc.Load()).Format("2006-01-02 15:04 MST")
		}
		return v
	}
	return f
}

func (s *Server) templates() house.Templates {
	return house.Templates{FS: templateFS, LayoutPath: "templates/layout.html", Funcs: s.funcs()}
}

func (s *Server) parsePage(contentFiles ...string) *template.Template {
	files := make([]string, 0, len(contentFiles))
	for _, f := range contentFiles {
		files = append(files, "templates/"+f)
	}
	files = append(files, "templates/partials.html")
	t := s.templates()
	return t.Page(files...)
}

func (s *Server) parseStandalone(name string) *template.Template {
	t := s.templates()
	return t.Standalone("templates/" + name + ".html")
}

func render(w http.ResponseWriter, t *template.Template, name string, data any) {
	house.Render(w, t, name, data)
}
