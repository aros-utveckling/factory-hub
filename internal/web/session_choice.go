package web

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

// choiceItem is one offered image in a choice form.
type choiceItem struct {
	N       int // 1-based place among the offered images
	Image   store.Image
	Checked bool
}

// choiceForm is the form for one unanswered choice (RQ-24). It lives in
// #choices, outside #live, so the poll never swaps it away while the human
// ticks and writes.
type choiceForm struct {
	SessionID int64
	MessageID int64
	Question  string
	Items     []choiceItem
	Comment   string
	Problems  []string
}

// unansweredChoices returns the forms of the unanswered choices.
func unansweredChoices(sessionID int64, msgs []store.Message) []choiceForm {
	var out []choiceForm
	for _, m := range msgs {
		if m.Choice == nil || m.Choice.Answered {
			continue
		}
		f := choiceForm{SessionID: sessionID, MessageID: m.ID, Question: m.Choice.Question}
		for _, im := range m.Images {
			if im.Offered {
				f.Items = append(f.Items, choiceItem{N: len(f.Items) + 1, Image: im})
			}
		}
		out = append(out, f)
	}
	return out
}

// shownChoices reads the forms the page says it has.
func shownChoices(r *http.Request) []int64 {
	var out []int64
	for _, v := range r.URL.Query()["shown"] {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil {
			out = append(out, id)
		}
	}
	return out
}

// refuseChoice answers an answer that did not happen. A plain form gets the
// page (422) with the ticks and comment kept. An htmx answer gets 200 with the
// problems for the box in its own form, so the form is not swapped or reset.
func (s *Server) refuseChoice(w http.ResponseWriter, r *http.Request, sid, mid int64, problems []string, picks map[int64]bool, comment string) {
	if r.Header.Get("HX-Request") != "" {
		h := w.Header()
		h.Set("HX-Retarget", fmt.Sprintf("#choice-problems-%d", mid))
		h.Set("HX-Reswap", "innerHTML")
		h.Set("X-Send-Refused", "1")
		render(w, s.sessionTmpl, "problems", problems)
		return
	}
	v, err := s.loadSessionView(sid)
	if err != nil {
		serverError(w, err)
		return
	}
	for i := range v.Choices {
		f := &v.Choices[i]
		if f.MessageID != mid {
			continue
		}
		f.Comment = comment
		for j := range f.Items {
			f.Items[j].Checked = picks[f.Items[j].Image.ID]
		}
	}
	v.Stamp, _ = s.liveStamp(v)
	s.follow(w, r, v.Project.ID)
	data := sessionData{baseData: s.baseData(r), SessionView: v, Problems: problems}
	data.Active = "sessions"
	w.WriteHeader(http.StatusUnprocessableEntity)
	render(w, s.sessionTmpl, "layout", data)
}

func (s *Server) handleSessionChoice(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathID(w, r, "session")
	if !ok {
		return
	}
	mid, ok := pathID(w, r, "message")
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.refuseChoice(w, r, sid, mid, []string{"the answer could not be read"}, nil, "")
		return
	}
	who := store.UserActor(sessionFromContext(r.Context()).UserID)
	comment := r.PostForm.Get("comment")
	ans := store.ChoiceAnswer{None: r.PostForm.Get("none") != "", Comment: comment}
	picks := map[int64]bool{}
	for _, v := range r.PostForm["pick"] {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			s.refuseChoice(w, r, sid, mid, []string{"an image you ticked was not offered by this question"}, picks, comment)
			return
		}
		picks[id] = true
		ans.Picks = append(ans.Picks, id)
	}
	workerID, err := s.store.AnswerChoice(sid, mid, who, ans)
	var verr *store.ValidationError
	var cerr *store.ConflictError
	switch {
	case errors.As(err, &verr):
		s.refuseChoice(w, r, sid, mid, verr.Problems, picks, comment)
		return
	case errors.As(err, &cerr):
		s.refuseChoice(w, r, sid, mid, []string{cerr.Reason}, picks, comment)
		return
	case errors.Is(err, store.ErrNotFound):
		http.NotFound(w, r)
		return
	case err != nil:
		actionError(w, r, err)
		return
	}
	s.waiters.wake(workerID)
	if r.Header.Get("HX-Request") != "" {
		v, err := s.loadSessionView(sid)
		if err != nil {
			serverError(w, err)
			return
		}
		v.Stamp, _ = s.liveStamp(v)
		s.renderLive(w, v, nil, []int64{mid})
		return
	}
	redirect(w, r, fmt.Sprintf("/sessions/%d", sid))
}

// renderLive writes the live region, then the out-of-band parts: the forms
// to append to #choices and the forms to remove.
func (s *Server) renderLive(w http.ResponseWriter, v SessionView, add []choiceForm, remove []int64) {
	var buf bytes.Buffer
	if err := s.sessionTmpl.ExecuteTemplate(&buf, "session-live", v); err != nil {
		serverError(w, err)
		return
	}
	if len(add) > 0 {
		if err := s.sessionTmpl.ExecuteTemplate(&buf, "choice-append", add); err != nil {
			serverError(w, err)
			return
		}
	}
	for _, id := range remove {
		fmt.Fprintf(&buf, `<div id="choice-%d" hx-swap-oob="delete"></div>`, id)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(buf.Bytes())
}
