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

var tmpl = house.Templates{FS: templateFS, LayoutPath: "templates/layout.html", Funcs: funcs()}

// funcs is house-style's template functions plus this app's own.
func funcs() template.FuncMap {
	f := housestyle.Funcs()
	f["priorities"] = func() []int { return []int{5, 4, 3, 2, 1} }
	f["has"] = func(list []string, v string) bool { return slices.Contains(list, v) }
	f["hasID"] = func(list []int64, v int64) bool { return slices.Contains(list, v) }
	f["workerActor"] = store.WorkerActor
	f["when"] = func(v string) string {
		if t := store.ParseTime(v); !t.IsZero() {
			return t.Format("2006-01-02 15:04 MST")
		}
		return v
	}
	return f
}

func parsePage(contentFiles ...string) *template.Template {
	files := make([]string, 0, len(contentFiles))
	for _, f := range contentFiles {
		files = append(files, "templates/"+f)
	}
	files = append(files, "templates/partials.html")
	return tmpl.Page(files...)
}

func parseStandalone(name string) *template.Template {
	return tmpl.Standalone("templates/" + name + ".html")
}

func render(w http.ResponseWriter, t *template.Template, name string, data any) {
	house.Render(w, t, name, data)
}
