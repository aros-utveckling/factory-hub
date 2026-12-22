package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
)

var tokenRE = regexp.MustCompile(`fh_[A-Za-z0-9_-]{20,}`)

// worker creates a worker through the UI and returns its ID and a fake
// worker holding its token.
func (h *harness) worker(name string, projects ...int64) (int64, *fakeworker.Worker) {
	h.t.Helper()
	id, token, err := h.st.CreateWorker(name)
	if err != nil {
		h.t.Fatal(err)
	}
	if err := h.st.SetWorkerAccess(id, nil, projects); err != nil {
		h.t.Fatal(err)
	}
	return id, fakeworker.New(h.url(), token)
}

func TestA6_TokenShownOnceReplacedAndRevoked(t *testing.T) {
	h := newHarness(t)
	w := h.mustPost("/workers", url.Values{"name": {"w1"}})
	token := tokenRE.FindString(w.Body.String())
	if token == "" {
		t.Fatalf("token not shown on create: %s", w.Body.String())
	}
	ws, _ := h.st.Workers()
	id := ws[0].ID
	page := h.get("/workers/" + itoa(id)).Body.String()
	if strings.Contains(page, token) || tokenRE.MatchString(page) {
		t.Fatal("token shown again on reopening the page")
	}
	var hash string
	h.st.DB().QueryRow(`SELECT token_hash FROM workers WHERE id = ?`, id).Scan(&hash)
	if hash == token || len(hash) != 64 {
		t.Fatalf("token not stored as a hash: %q", hash)
	}

	old := fakeworker.New(h.url(), token)
	if r, _ := old.Me(); r.Status != http.StatusOK {
		t.Fatalf("new token refused: %v", r)
	}
	newToken := tokenRE.FindString(h.mustPost("/workers/"+itoa(id)+"/token", nil).Body.String())
	if r, _ := old.Me(); r.Status != http.StatusUnauthorized {
		t.Fatalf("old token works after replace: %v", r)
	}
	fresh := fakeworker.New(h.url(), newToken)
	if r, _ := fresh.Me(); r.Status != http.StatusOK {
		t.Fatalf("replaced token refused: %v", r)
	}
	h.mustPost("/workers/"+itoa(id)+"/revoke", nil)
	if r, _ := fresh.Me(); r.Status != http.StatusUnauthorized {
		t.Fatalf("token works after revoke: %v", r)
	}
}

func TestA7_ClaimWithoutValidTokenRefused(t *testing.T) {
	h := newHarness(t)
	for _, token := range []string{"", "fh_unknown"} {
		_, r, err := fakeworker.New(h.url(), token).Claim(0)
		if err != nil || r.Status != http.StatusUnauthorized || r.Err().Error != "bad_token" {
			t.Fatalf("token %q: %v %v", token, r, err)
		}
	}
}

func TestA8_TokenAndBrowserAreSeparate(t *testing.T) {
	h := newHarness(t)
	_, wk := h.worker("w1")
	for _, path := range []string{"/", "/projects", "/workers"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+wk.Token)
		w := httptest.NewRecorder()
		h.srv.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Fatalf("worker token opened %s: %d", path, w.Code)
		}
	}
	for _, path := range []string{"/api/worker/me", "/api/worker/claim", "/api/worker/runs/1/renew", "/api/worker/runs/1/report"} {
		method := http.MethodPost
		if strings.HasSuffix(path, "/me") {
			method = http.MethodGet
		}
		req := httptest.NewRequest(method, path, strings.NewReader(`{}`))
		req.AddCookie(h.cookie)
		w := httptest.NewRecorder()
		h.srv.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("browser session called %s: %d", path, w.Code)
		}
	}
}

func TestA9_OnlyTheUIChangesWorkerAccess(t *testing.T) {
	h := newHarness(t)
	p1 := h.project("p1")
	p2 := h.project("p2")
	h.st.AddCapability("godot")
	h.st.AddCapability("gpu")
	id, wk := h.worker("w1")
	h.mustPost("/workers/"+itoa(id)+"/access", url.Values{"capability": {"godot"}, "project": {itoa(p1)}})

	// A worker has no API to change access, and its token does not open the UI form.
	for _, path := range []string{"/api/worker/me", "/api/worker/capabilities", "/api/worker/projects"} {
		if r, _ := wk.Do(http.MethodPost, path, map[string]any{"capabilities": []string{"gpu"}, "project_ids": []int64{p2}}); r.Status < 400 {
			t.Fatalf("worker POST %s accepted: %v", path, r)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/workers/"+itoa(id)+"/access", strings.NewReader("capability=gpu"))
	req.Header.Set("Authorization", "Bearer "+wk.Token)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Fatalf("worker token reached the UI form: %d", w.Code)
	}
	got, _ := h.st.Worker(id)
	if strings.Join(got.Capabilities, ",") != "godot" || len(got.ProjectIDs) != 1 || got.ProjectIDs[0] != p1 {
		t.Fatalf("access changed: %+v", got)
	}
}

func TestA38_CapabilitiesComeFromTheList(t *testing.T) {
	// TQ-38 for workers. Task capabilities come with later task kinds.
	h := newHarness(t)
	h.mustPost("/capabilities", url.Values{"name": {"blender"}})
	h.mustPost("/capabilities", url.Values{"name": {"godot"}})
	id, _ := h.worker("w1")
	if w := h.post("/workers/"+itoa(id)+"/access", url.Values{"capability": {"gpu"}}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("capability off the list accepted: %d", w.Code)
	}
	h.mustPost("/capabilities", url.Values{"name": {"gpu"}})
	h.mustPost("/workers/"+itoa(id)+"/access", url.Values{"capability": {"gpu"}})
	if w := h.post("/capabilities/delete", url.Values{"name": {"gpu"}}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("removed a capability in use: %d", w.Code)
	}
}

func limitsOf(t *testing.T, raw []byte) map[string]float64 {
	t.Helper()
	var m struct {
		Limits map[string]float64 `json:"limits"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m.Limits
}

func TestWorkerLimitsPage(t *testing.T) {
	h := newHarness(t)
	id, wk := h.worker("w1")
	path := "/workers/" + itoa(id)
	page := h.get(path).Body.String()
	for _, want := range []string{"Empty: the default of 25 points applies", "Empty: the default of 90% applies", "win over the worker"} {
		if !strings.Contains(page, want) {
			t.Fatalf("page lacks %q", want)
		}
	}
	r, _ := wk.Me()
	if l := limitsOf(t, r.Body); l["pace_ahead"] != 25 || l["cap_week"] != 90 || l["cap_5h"] != 90 {
		t.Fatalf("defaults: %v", l)
	}

	h.mustPost(path+"/limits", url.Values{"pace_ahead": {"5"}, "cap_week": {"80"}, "cap_5h": {" 70 "}})
	page = h.get(path).Body.String()
	if strings.Contains(page, "Empty: the default") || !strings.Contains(page, `name="cap_5h" inputmode="numeric" value="70"`) {
		t.Fatalf("saved values not shown: %s", page)
	}
	r, _ = wk.Me()
	if l := limitsOf(t, r.Body); l["pace_ahead"] != 5 || l["cap_week"] != 80 || l["cap_5h"] != 70 {
		t.Fatalf("me: %v", l)
	}

	// Zero is a value, not empty. Saving access leaves limits alone.
	h.mustPost(path+"/limits", url.Values{"pace_ahead": {"0"}, "cap_week": {"100"}, "cap_5h": {"1"}})
	h.mustPost(path+"/access", url.Values{})
	got, _ := h.st.Worker(id)
	if got.PaceAhead == nil || *got.PaceAhead != 0 || *got.CapWeek != 100 || *got.Cap5h != 1 {
		t.Fatalf("stored: %+v", got)
	}
	if page = h.get(path).Body.String(); strings.Contains(page, "default of 25 points") {
		t.Fatal("0 shown as empty")
	}

	h.mustPost(path+"/limits", url.Values{})
	r, _ = wk.Me()
	if l := limitsOf(t, r.Body); l["pace_ahead"] != 25 || l["cap_week"] != 90 || l["cap_5h"] != 90 {
		t.Fatalf("cleared: %v", l)
	}
	if page = h.get(path).Body.String(); !strings.Contains(page, "default of 25 points") {
		t.Fatal("cleared page lacks default")
	}
}

func TestWorkerLimitsRefused(t *testing.T) {
	h := newHarness(t)
	id, _ := h.worker("w1")
	path := "/workers/" + itoa(id) + "/limits"
	h.mustPost(path, url.Values{"pace_ahead": {"5"}, "cap_week": {"80"}, "cap_5h": {"70"}})
	cases := []struct {
		field, val, name string
	}{
		{"pace_ahead", "-1", "pace slack"}, {"pace_ahead", "101", "pace slack"}, {"pace_ahead", "2.5", "pace slack"}, {"pace_ahead", "abc", "pace slack"},
		{"cap_week", "0", "weekly cap"}, {"cap_week", "101", "weekly cap"}, {"cap_week", "abc", "weekly cap"},
		{"cap_5h", "0", "5-hour cap"}, {"cap_5h", "101", "5-hour cap"}, {"cap_5h", "abc", "5-hour cap"},
	}
	for _, c := range cases {
		form := url.Values{"pace_ahead": {"10"}, "cap_week": {"20"}, "cap_5h": {"30"}}
		form.Set(c.field, c.val)
		w := h.post(path, form)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), c.name+" must be") {
			t.Fatalf("%s=%s: %d", c.field, c.val, w.Code)
		}
		got, _ := h.st.Worker(id)
		if *got.PaceAhead != 5 || *got.CapWeek != 80 || *got.Cap5h != 70 {
			t.Fatalf("%s=%s changed something", c.field, c.val)
		}
	}
	if w := h.post("/workers/999/limits", url.Values{}); w.Code != http.StatusNotFound {
		t.Fatalf("unknown worker: %d", w.Code)
	}
}

func TestWorkerLimitsOnlyTheUI(t *testing.T) {
	h := newHarness(t)
	id, wk := h.worker("w1")
	req := httptest.NewRequest(http.MethodPost, "/workers/"+itoa(id)+"/limits", strings.NewReader("pace_ahead=1"))
	req.Header.Set("Authorization", "Bearer "+wk.Token)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Fatalf("worker token reached the form: %d", w.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/workers/"+itoa(id)+"/limits", strings.NewReader("pace_ahead=1"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Fatalf("no session reached the form: %d", w.Code)
	}
	if got, _ := h.st.Worker(id); got.PaceAhead != nil {
		t.Fatal("limits changed")
	}
}

func TestClaimReplyHasLimits(t *testing.T) {
	s := newWriteSetup(t)
	id := s.wid
	s.mustPost("/workers/"+itoa(id)+"/limits", url.Values{"pace_ahead": {"7"}})
	_, r, _ := s.wk.Claim(0)
	if l := limitsOf(t, r.Body); l["pace_ahead"] != 7 || l["cap_week"] != 90 || l["cap_5h"] != 90 {
		t.Fatalf("claim limits: %v %s", l, r.Body)
	}
}

func TestWaitingClaimReplyHasNewLimits(t *testing.T) {
	h := newHarness(t)
	pid := h.project("p")
	wid, wk := h.worker("W", pid)
	sid := h.openSession(pid, wid)
	type result struct {
		r   fakeworker.Response
		c   *fakeworker.Claim
		err error
	}
	done := make(chan result, 1)
	go func() {
		c, r, err := wk.Claim(10)
		done <- result{r, c, err}
	}()
	time.Sleep(300 * time.Millisecond)
	h.mustPost("/workers/"+itoa(wid)+"/limits", url.Values{"pace_ahead": {"3"}, "cap_week": {"60"}, "cap_5h": {"40"}})
	h.send(sid, "Hello.")
	select {
	case res := <-done:
		if res.err != nil || res.c == nil {
			t.Fatalf("claim: %v %v", res.r, res.err)
		}
		if l := limitsOf(t, res.r.Body); l["pace_ahead"] != 3 || l["cap_week"] != 60 || l["cap_5h"] != 40 {
			t.Fatalf("limits: %v", l)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("claim did not return")
	}
}

// usageRow returns the text after the Usage label on a worker page.
func usageRow(t *testing.T, page string) string {
	t.Helper()
	m := regexp.MustCompile(`<dt>Usage</dt><dd>(.*?)</dd>`).FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no Usage row: %s", page)
	}
	return m[1]
}

func (h *harness) shown(at time.Time) string {
	return at.In(h.srv.loc.Load()).Format("2006-01-02 15:04 MST")
}

func TestWorkerUsageAndHoldsBack(t *testing.T) {
	h := newHarness(t)
	read := testStart.Add(-10 * time.Minute)
	usage := map[string]any{"week": 42, "five_hour": 17, "read_at": read.Format(time.RFC3339)}

	t.Run("T48: reported usage is shown", func(t *testing.T) {
		id, wk := h.worker("w48")
		if r, _ := wk.Do(http.MethodPost, "/api/worker/claim", map[string]any{"kinds": []string{"write"}, "usage": usage}); r.Status >= 400 {
			t.Fatal(r)
		}
		row := usageRow(t, h.get("/workers/"+itoa(id)).Body.String())
		for _, want := range []string{"42% weekly", "17% for 5 hours", h.shown(read)} {
			if !strings.Contains(row, want) {
				t.Fatalf("row %q lacks %q", row, want)
			}
		}
	})

	t.Run("T49: no usage yet", func(t *testing.T) {
		id, wk := h.worker("w49")
		if r, _ := wk.Do(http.MethodPost, "/api/worker/claim", map[string]any{"kinds": []string{"write"}}); r.Status >= 400 {
			t.Fatal(r)
		}
		wk.Me()
		if row := usageRow(t, h.get("/workers/"+itoa(id)).Body.String()); !strings.Contains(row, "not yet known") || strings.Contains(row, "%") {
			t.Fatalf("row: %q", row)
		}
	})

	t.Run("usage through me, and missing usage keeps the old", func(t *testing.T) {
		id, wk := h.worker("wme")
		q := "?usage_week=42&usage_5h=17&usage_read_at=" + url.QueryEscape(read.Format(time.RFC3339))
		if r, _ := wk.Do(http.MethodGet, "/api/worker/me"+q, nil); r.Status != http.StatusOK {
			t.Fatal(r)
		}
		check := func() {
			t.Helper()
			row := usageRow(t, h.get("/workers/"+itoa(id)).Body.String())
			if !strings.Contains(row, "42% weekly") || !strings.Contains(row, h.shown(read)) {
				t.Fatalf("row: %q", row)
			}
		}
		check()
		wk.Me()
		wk.Do(http.MethodPost, "/api/worker/claim", map[string]any{"kinds": []string{"write"}})
		check()
		wk.Do(http.MethodPost, "/api/worker/claim", map[string]any{"kinds": []string{"test"}, "usage": map[string]any{"week": 99, "five_hour": 99, "read_at": read.Format(time.RFC3339)}})
		check()
	})

	t.Run("reason stored by me, cleared by a claim, hidden when passed", func(t *testing.T) {
		id, wk := h.worker("wreason")
		path := "/workers/" + itoa(id)
		until := testStart.Add(2 * time.Hour)
		q := "?reason=" + url.QueryEscape("the 5-hour cap of 70%") + "&until=" + url.QueryEscape(until.Format(time.RFC3339))
		if r, _ := wk.Do(http.MethodGet, "/api/worker/me"+q, nil); r.Status != http.StatusOK {
			t.Fatal(r)
		}
		for _, p := range []string{path, "/workers"} {
			page := h.get(p).Body.String()
			if !strings.Contains(page, "the 5-hour cap of 70%") || !strings.Contains(page, h.shown(until)) {
				t.Fatalf("%s lacks reason: %s", p, page)
			}
		}
		if !strings.Contains(h.get(path).Body.String(), "Holds back") {
			t.Fatal("no Holds back row")
		}
		wk.Me()
		if !strings.Contains(h.get(path).Body.String(), "Holds back") {
			t.Fatal("me without reason cleared it")
		}
		// A test-only claim changes nothing.
		wk.Do(http.MethodPost, "/api/worker/claim", map[string]any{"kinds": []string{"test"}})
		if !strings.Contains(h.get(path).Body.String(), "Holds back") {
			t.Fatal("test-only claim cleared it")
		}
		h.clk.Advance(3 * time.Hour)
		for _, p := range []string{path, "/workers"} {
			if page := h.get(p).Body.String(); strings.Contains(page, "the 5-hour cap of 70%") || strings.Contains(page, "Holds back") {
				t.Fatalf("%s shows a passed reason", p)
			}
		}
		h.clk.Advance(-3 * time.Hour)
		wk.Do(http.MethodPost, "/api/worker/claim", map[string]any{"kinds": []string{"write"}})
		if page := h.get(path).Body.String(); strings.Contains(page, "Holds back") {
			t.Fatal("claim did not clear the reason")
		}
	})

	t.Run("refused values store nothing", func(t *testing.T) {
		id, wk := h.worker("wbad")
		ok := read.Format(time.RFC3339)
		bodies := []map[string]any{
			{"week": 1, "read_at": ok},
			{"week": 1, "five_hour": 2},
			{"week": -1, "five_hour": 2, "read_at": ok},
			{"week": 1.5, "five_hour": 2, "read_at": ok},
			{"week": 1, "five_hour": 2, "read_at": "yesterday"},
		}
		for _, b := range bodies {
			if r, _ := wk.Do(http.MethodPost, "/api/worker/claim", map[string]any{"kinds": []string{"write"}, "usage": b}); r.Status != http.StatusBadRequest {
				t.Fatalf("claim %v: %v", b, r)
			}
		}
		for _, q := range []string{
			"usage_week=1&usage_5h=2", "usage_week=1&usage_5h=x&usage_read_at=" + url.QueryEscape(ok),
			"usage_week=-1&usage_5h=2&usage_read_at=" + url.QueryEscape(ok), "usage_week=1.5&usage_5h=2&usage_read_at=" + url.QueryEscape(ok),
			"usage_week=1&usage_5h=2&usage_read_at=nope", "reason=x&until=nope",
		} {
			if r, _ := wk.Do(http.MethodGet, "/api/worker/me?"+q, nil); r.Status != http.StatusBadRequest {
				t.Fatalf("me %s: %v", q, r)
			}
		}
		page := h.get("/workers/" + itoa(id)).Body.String()
		if !strings.Contains(usageRow(t, page), "not yet known") || strings.Contains(page, "Holds back") {
			t.Fatal("something was stored")
		}
		// Over 100 is accepted.
		if r, _ := wk.Do(http.MethodGet, "/api/worker/me?usage_week=120&usage_5h=2&usage_read_at="+url.QueryEscape(ok), nil); r.Status != http.StatusOK {
			t.Fatal(r)
		}
	})
}
