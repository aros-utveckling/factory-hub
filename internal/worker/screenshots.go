package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// A review's pictures leave the box through the run's output folder (E16).
// Claude saves plain files directly in /out and names them in its answer.
// The worker treats the files as untrusted data: it reads only the named
// ones, only plain files within the limits, never through a link, and
// uploads each to the hub, which decides what the bytes are. The report then
// holds the IDs the hub gave.

const (
	maxPictureBytes = 10 << 20
	maxPictures     = 40
	// uploadRetry is how long an upload is tried again while the hub is away.
	uploadRetry = 10 * time.Minute
)

// pictureName is the only form of a picture's file name: no path parts.
var pictureName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}\.(png|jpg|jpeg|webp)$`)

// ScreenshotAnswer is a screenshot in Claude's answer: Image and Before
// are file names in /out.
type ScreenshotAnswer struct {
	Caption string `json:"caption"`
	Size    string `json:"size"`
	Image   string `json:"image"`
	Before  string `json:"before"`
	NewView bool   `json:"new_view"`
}

// ReportScreenshot is a screenshot in the report: Image and Before are the
// IDs the hub gave the uploaded pictures. Before is left out when there is
// none.
type ReportScreenshot struct {
	Caption string `json:"caption"`
	Size    string `json:"size"`
	Image   int64  `json:"image"`
	Before  int64  `json:"before,omitempty"`
	NewView bool   `json:"new_view,omitempty"`
}

// screenshotProblems checks the form of the screenshots in an answer. The
// hub decides whether a before picture is missing.
func screenshotProblems(shots []ScreenshotAnswer) []string {
	var p []string
	for i, s := range shots {
		if s.Image == "" {
			p = append(p, fmt.Sprintf("screenshot %d %q: image: give the name of the file you saved in /out", i+1, s.Caption))
		}
	}
	return p
}

// pictureNames lists the files an answer names, each once, in order.
func pictureNames(shots []ScreenshotAnswer) []string {
	var names []string
	seen := map[string]bool{}
	for _, s := range shots {
		for _, n := range []string{s.Image, s.Before} {
			if n != "" && !seen[n] {
				seen[n] = true
				names = append(names, n)
			}
		}
	}
	return names
}

// openPicture opens one named file of the run's out folder and checks it on
// the open file. With data it also reads it, at most the limit plus one byte.
func openPicture(outDir, name string, data bool) ([]byte, error) {
	if !pictureName.MatchString(name) {
		return nil, errors.New("not an allowed file name: use letters, digits, dot, dash and underscore, directly in /out, ending in .png, .jpg, .jpeg or .webp")
	}
	f, err := os.OpenFile(filepath.Join(outDir, name), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	switch {
	case errors.Is(err, syscall.ELOOP):
		return nil, errors.New("is a link, not a plain file")
	case errors.Is(err, os.ErrNotExist):
		return nil, errors.New("is not in /out")
	case err != nil:
		return nil, fmt.Errorf("cannot be opened: %v", err)
	}
	defer f.Close()
	fi, err := f.Stat()
	switch {
	case err != nil:
		return nil, fmt.Errorf("cannot be read: %v", err)
	case !fi.Mode().IsRegular():
		return nil, errors.New("is not a plain file")
	case fi.Size() == 0:
		return nil, errors.New("is empty")
	case fi.Size() > maxPictureBytes:
		return nil, fmt.Errorf("is %.1f MB, over the limit of %d MB", float64(fi.Size())/(1<<20), maxPictureBytes>>20)
	}
	if !data {
		return nil, nil
	}
	b, err := io.ReadAll(io.LimitReader(f, maxPictureBytes+1))
	if err != nil {
		return nil, fmt.Errorf("cannot be read: %v", err)
	}
	if len(b) == 0 {
		return nil, errors.New("is empty")
	}
	if len(b) > maxPictureBytes {
		return nil, fmt.Errorf("is over the limit of %d MB", maxPictureBytes>>20)
	}
	return b, nil
}

// upload sends one picture to the hub and returns its ID. The status is the
// hub's, 0 when there was no answer.
func (h *hub) upload(ctx context.Context, runID int64, name string, data []byte) (int64, int, error) {
	path := fmt.Sprintf("/runs/%d/images?name=%s", runID, url.QueryEscape(name))
	status, out, err := h.sendAs(h.http, ctx, http.MethodPost, path, "application/octet-stream", strings.NewReader(string(data)))
	if err != nil {
		return 0, status, err
	}
	var res struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(out, &res); err != nil || res.ID <= 0 {
		return 0, status, fmt.Errorf("the hub's answer to an upload has no image ID")
	}
	return res.ID, status, nil
}

// pictureResult is what taking the pictures gave: their IDs, or problems
// for Claude, or stop when the run is over or given back.
type pictureResult struct {
	ids      map[string]int64
	problems []string
	stop     bool
}

// takePictures reads the files an answer names and uploads them. A wrong
// file is a problem for Claude, named, and nothing is uploaded then.
func (r *buildRun) takePictures(ctx context.Context, shots []ScreenshotAnswer) pictureResult {
	names := pictureNames(shots)
	if len(names) == 0 {
		return pictureResult{}
	}
	var problems []string
	if len(names) > maxPictures {
		problems = append(problems, fmt.Sprintf("screenshots: %d different files named, at most %d are allowed", len(names), maxPictures))
	}
	out := filepath.Join(r.dir, "out")
	for _, n := range names {
		if _, err := openPicture(out, n, false); err != nil {
			problems = append(problems, fmt.Sprintf("file %q %v", n, err))
		}
	}
	if problems != nil {
		return pictureResult{problems: problems}
	}
	ids := map[string]int64{}
	for _, n := range names {
		data, err := openPicture(out, n, true)
		if err != nil {
			return pictureResult{problems: []string{fmt.Sprintf("file %q %v", n, err)}}
		}
		id, res := r.uploadPicture(ctx, n, data)
		if res != nil {
			return *res
		}
		ids[n] = id
	}
	return pictureResult{ids: ids}
}

// uploadPicture sends one file. A nil result means it went through. 503 and
// a lost connection are tried again with growing waits for up to ten
// minutes; then the task is given back, not failed.
func (r *buildRun) uploadPicture(ctx context.Context, name string, data []byte) (int64, *pictureResult) {
	w := r.w
	runID := r.c.RunID
	deadline := w.clk.Now().Add(uploadRetry)
	var backoff time.Duration
	for {
		id, status, err := w.hub.upload(ctx, runID, name, data)
		if err == nil {
			r.logf("uploaded %s as image %d", name, id)
			return id, nil
		}
		var ref *refusal
		switch {
		case ctx.Err() != nil:
			w.ended(ctx, runID)
			return 0, &pictureResult{stop: true}
		case errors.As(err, &ref):
			switch status {
			case http.StatusBadRequest:
				reason := ref.Reason
				if reason == "" {
					reason = ref.Code
				}
				return 0, &pictureResult{problems: []string{fmt.Sprintf("file %q: the hub refused it: %s", name, reason)}}
			case http.StatusNotFound:
				w.giveBack(runID, "the hub does not take review pictures yet; update the hub to match this worker", w.clk.Now().Add(time.Hour))
				return 0, &pictureResult{stop: true}
			case http.StatusForbidden, http.StatusConflict:
				r.logf("the hub no longer lets this worker hold the run (%d); dropping the review", status)
				return 0, &pictureResult{stop: true}
			}
			w.giveBack(runID, fmt.Sprintf("the hub refused a picture upload (%d %s)", status, ref.Code), w.clk.Now().Add(time.Hour))
			return 0, &pictureResult{stop: true}
		case !w.clk.Now().Before(deadline):
			w.giveBack(runID, fmt.Sprintf("the hub could not take the review's pictures for %s: %v", uploadRetry, err), w.clk.Now().Add(time.Hour))
			return 0, &pictureResult{stop: true}
		}
		backoff = min(max(2*backoff, time.Second), w.cfg.MaxBackoff)
		r.logf("uploading %s failed: %v; trying again in %s", name, err, backoff)
		w.sleep(ctx, backoff)
	}
}
