package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
)

// TestPagesRender opens every page after a full flow and checks that each
// renders without a template error.
func TestPagesRender(t *testing.T) {
	s := newWriteSetup(t)
	s.st.AddCapability("godot")
	s.mustPost("/projects/"+itoa(s.pid)+"/requirements", reqForm("Boots", "The app boots.", "3", okTest))
	s.mustPost("/projects/"+itoa(s.pid)+"/requirements/1/approve", nil)
	c := s.mustClaim(s.wk)
	s.wk.Report(c.RunID, reply("Two drafts.", draftA, fakeworker.Draft{Number: 1, Title: "Boots fast", Text: "Fast.", Priority: 2}))
	s.send(s.sid, "Thanks")
	c2 := s.mustClaim(s.wk)
	s.clk.Advance(16 * time.Minute)
	s.srv.Sweep()

	pid, sid := itoa(s.pid), itoa(s.sid)
	for _, path := range []string{
		"/", "/projects", "/projects/new", "/projects/" + pid, "/projects/" + pid + "/edit",
		"/projects/" + pid + "/requirements/new", "/projects/" + pid + "/requirements/1",
		"/projects/" + pid + "/requirements/1/edit", "/projects/" + pid + "/requirements/2",
		"/sessions/" + sid, "/sessions/" + sid + "/live", "/tasks/" + itoa(c.TaskID), "/tasks/" + itoa(c2.TaskID),
		"/workers", "/workers/" + itoa(s.wid), "/settings",
	} {
		w := s.get(path)
		body := w.Body.String()
		if w.Code != http.StatusOK || strings.Contains(body, "template:") {
			t.Errorf("GET %s = %d: %s", path, w.Code, body[max(0, len(body)-300):])
		}
	}
	s.mustPost("/sessions/"+sid+"/close", nil)
	if w := s.get("/sessions/" + sid); strings.Contains(w.Body.String(), "template:") || !strings.Contains(w.Body.String(), "Reopen") {
		t.Errorf("closed session page: %s", w.Body.String())
	}
}
