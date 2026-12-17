package web

import (
	"net/http"

	"github.com/aros-utveckling/factory-hub/internal/version"
)

// homeData is the landing page's view model. It embeds baseData (the shared
// shell chrome) and adds whatever this page needs — here, just the build
// version. This is the pattern every page follows: a struct embedding
// baseData plus page-specific fields.
type homeData struct {
	baseData
	Version string
}

// handleHome renders the signed-in landing page. It's deliberately minimal —
// the first thing you'll do in a new app is replace it (or add sibling
// handlers/routes) to render your domain.
func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) {
	data := homeData{baseData: s.baseData(r), Version: version.Version}
	data.Active = "home"
	render(w, s.homeTmpl, "layout", data)
}
