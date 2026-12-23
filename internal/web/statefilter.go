package web

import (
	"net/http"
	"net/url"
	"slices"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

// stateDef is one state a list page can filter on, and whether it is ticked
// when the page is opened from the menu.
type stateDef struct {
	State   string
	Default bool
}

// stateTable lists, by page key, every state in display order. The
// checkboxes, the defaults, the check of incoming values and the project
// switch all use it.
var stateTable = map[string][]stateDef{
	"epics": {
		{store.EpicProposed, true}, {store.EpicApproved, true}, {store.EpicActive, true},
		{store.EpicPaused, true}, {store.EpicReview, true}, {store.EpicAccepted, true},
		{store.EpicDone, false}, {store.EpicRejected, false}, {store.EpicCancelled, false},
	},
	"tasks": {
		{store.TaskWaiting, true}, {store.TaskReady, true}, {store.TaskRunning, true},
		{store.TaskFailed, true}, {store.TaskDone, false}, {store.TaskSkipped, false},
		{store.TaskCancelled, false},
	},
}

type stateBox struct {
	State   string
	Checked bool
}

// stateFilter is the ticks of one list page.
type stateFilter struct {
	Key      string
	Action   string
	Explicit bool // the address carries filter or state
	Boxes    []stateBox
}

func knownState(key, state string) bool {
	for _, d := range stateTable[key] {
		if d.State == state {
			return true
		}
	}
	return false
}

// knownStates keeps the values the table knows for the page key, once each.
func knownStates(key string, vals []string) []string {
	var out []string
	for _, v := range vals {
		if knownState(key, v) && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// readStateFilter reads the ticks from the query of the address (not the
// form: renderEpics also runs on a POST).
func readStateFilter(r *http.Request, key string) *stateFilter {
	q := r.URL.Query()
	_, hasFilter := q["filter"]
	_, hasState := q["state"]
	f := &stateFilter{Key: key, Action: switchTarget(key), Explicit: hasFilter || hasState}
	ticked := knownStates(key, q["state"])
	for _, d := range stateTable[key] {
		on := d.Default
		if f.Explicit {
			on = slices.Contains(ticked, d.State)
		}
		f.Boxes = append(f.Boxes, stateBox{d.State, on})
	}
	return f
}

func (f *stateFilter) shows(state string) bool {
	for _, b := range f.Boxes {
		if b.State == state {
			return b.Checked
		}
	}
	return false
}

// Ticked are the ticked states, for the project dropdown's hidden fields.
func (f *stateFilter) Ticked() []string {
	var out []string
	for _, b := range f.Boxes {
		if b.Checked {
			out = append(out, b.State)
		}
	}
	return out
}

// switchPath is the path a project switch from this page key leads to, with
// the explicit ticks if the form carried a filter.
func switchPath(key string, filter bool, states []string) string {
	p := switchTarget(key)
	if !filter || stateTable[key] == nil {
		return p
	}
	q := url.Values{"filter": {"1"}}
	for _, s := range knownStates(key, states) {
		q.Add("state", s)
	}
	return p + "?" + q.Encode()
}
