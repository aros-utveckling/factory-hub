package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Images of a writing session (docs/doc-worker.md). The worker fetches each
// one from the hub and puts it inside the clone's .git folder: Claude's file
// tools are confined to the clone, the files there are not among the
// project's own, and neither git status nor git clean touches them. They are
// removed when the run is over.

const (
	imagesDirName  = "factory-images"
	maxImageSize   = 10 << 20
	imageFetchTime = 2 * time.Minute // far over the hub's own 10 s, so its 503 arrives
	imageTries     = 3
)

// imagePause is the wait before another try after a lost connection.
var imagePause = 300 * time.Millisecond

// ClaimImage is one image of a message, as the claim lists it.
type ClaimImage struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Type   string `json:"type"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	// Caption is on an image of the worker's own reply.
	Caption string `json:"caption"`
}

// imageFile is an image of a run and what became of it. It is saved with the
// report, so a correction after a restart can fetch a missing file again.
type imageFile struct {
	Message int64  `json:"message"`
	Number  int    `json:"number"` // 1-based, within the message
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
	Path    string `json:"path,omitempty"`
	// Why is set when the image is unavailable.
	Why string `json:"why,omitempty"`
}

type imageKey struct{ message, id int64 }

func imageExt(typ string) string {
	switch typ {
	case "image/png":
		return "png"
	case "image/jpeg":
		return "jpg"
	case "image/webp":
		return "webp"
	case "image/gif":
		return "gif"
	}
	return ""
}

// hasImages says whether a write claim lists any image.
func (c *Claim) hasImages() bool {
	if c.Write == nil {
		return false
	}
	for _, m := range c.Write.Messages {
		if len(m.Images) > 0 {
			return true
		}
	}
	return false
}

func runImageDir(clone string, runID int64) string {
	return filepath.Join(clone, ".git", imagesDirName, "run-"+strconv.FormatInt(runID, 10))
}

// planImages lists the files of a write claim's images. File names come from
// the message ID, the image's number and its type, never from the name the
// human's file had.
func planImages(c *Claim, dir string) []imageFile {
	var out []imageFile
	for _, m := range c.Write.Messages {
		for i, im := range m.Images {
			f := imageFile{Message: m.ID, Number: i + 1, ID: im.ID, Name: im.Name, Type: im.Type, Size: im.Size, SHA256: im.SHA256}
			if ext := imageExt(im.Type); ext != "" {
				f.Path = filepath.Join(dir, fmt.Sprintf("m%d-i%d.%s", m.ID, i+1, ext))
			}
			out = append(out, f)
		}
	}
	return out
}

// fetchClaimImages fetches the images of a write claim into the run's folder
// of the clone and records the result on the claim for the prompt.
func (w *Worker) fetchClaimImages(ctx context.Context, c *Claim, clone string) []imageFile {
	abs, err := filepath.Abs(clone)
	if err != nil {
		abs = clone
	}
	files := planImages(c, runImageDir(abs, c.RunID))
	for i := range files {
		w.ensureImage(ctx, c.RunID, &files[i])
	}
	w.noteImages(c, files)
	return files
}

func (w *Worker) noteImages(c *Claim, files []imageFile) {
	c.imgs = map[imageKey]imageFile{}
	n := 0
	for _, f := range files {
		c.imgs[imageKey{f.Message, f.ID}] = f
		if f.Why != "" {
			n++
		}
	}
	w.logf("run %d: %d images for Claude, %d unavailable", c.RunID, len(files), n)
}

// ensureImage makes sure the image's file is there and right, fetching it
// when it is not. It sets f.Why when the image is unavailable, else clears
// it. It reports whether it had to fetch.
func (w *Worker) ensureImage(ctx context.Context, runID int64, f *imageFile) (fetched bool) {
	f.Why = ""
	switch {
	case f.Path == "":
		f.Why = "its type " + strconv.Quote(f.Type) + " is not one the worker handles"
		return false
	case f.Size <= 0 || f.Size > maxImageSize || len(f.SHA256) != 64:
		f.Why = "the hub described it in a way the worker cannot trust"
		return false
	}
	if data, err := os.ReadFile(f.Path); err == nil && imageMatches(data, f) {
		return false
	}
	var why string
	for try := 0; try < imageTries; try++ {
		if try > 0 {
			w.sleepReal(ctx, time.Duration(try)*imagePause)
		}
		if ctx.Err() != nil {
			f.Why = "the run was stopped before it was fetched"
			return true
		}
		data, err := w.hub.image(ctx, runID, f.ID, f.Size)
		var gone *imageGone
		if errors.As(err, &gone) {
			f.Why = gone.why
			w.logf("run %d: image %d is unavailable: %s", runID, f.ID, gone.why)
			return true
		}
		if err != nil {
			why = "the hub could not be reached"
			w.logf("run %d: fetching image %d failed (try %d of %d): %v", runID, f.ID, try+1, imageTries, err)
			continue
		}
		if !imageMatches(data, f) {
			f.Why = "the file the hub sent did not match its size or checksum"
			w.logf("run %d: image %d is unavailable: %s", runID, f.ID, f.Why)
			return true
		}
		if err := writeImage(f.Path, data); err != nil {
			f.Why = "the worker could not store it"
			w.logf("run %d: image %d could not be stored: %v", runID, f.ID, err)
			return true
		}
		return true
	}
	f.Why = why
	return true
}

func imageMatches(data []byte, f *imageFile) bool {
	if int64(len(data)) != f.Size {
		return false
	}
	sum := sha256.Sum256(data)
	return strings.EqualFold(hex.EncodeToString(sum[:]), f.SHA256)
}

// writeImage stores data at path, whole or not at all. The folders are for
// the worker alone.
func writeImage(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// MkdirAll leaves a parent it found as it was; the run's folder is ours.
	os.Chmod(filepath.Dir(path), 0o700)
	tmp := path + ".part"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// imageGone is an answer of the hub that more tries will not change.
type imageGone struct{ why string }

func (e *imageGone) Error() string { return e.why }

// image fetches one image of a run: at most max bytes. Any answer but 200 is
// final; only a lost connection is an ordinary error, worth another try.
func (h *hub) image(ctx context.Context, runID, imageID, max int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, imageFetchTime)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/api/worker/runs/%d/images/%d", h.base, runID, imageID), nil)
	if err != nil {
		return nil, &imageGone{"the worker could not ask for it"}
	}
	req.Header.Set("Authorization", "Bearer "+h.token)
	resp, err := h.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusServiceUnavailable:
		return nil, &imageGone{"the hub could not read it from its image folder"}
	case resp.StatusCode != http.StatusOK:
		return nil, &imageGone{fmt.Sprintf("the hub refused it (%d)", resp.StatusCode)}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, &imageGone{"the hub sent more than the size it listed"}
	}
	return data, nil
}

// refreshImages is for a correction: it makes sure every file of the run is
// still there, fetching a missing one again to the same path, and says what
// changed so Claude can be told. It returns "" when nothing changed.
func (w *Worker) refreshImages(ctx context.Context, p *pending) string {
	if len(p.Images) == 0 {
		return ""
	}
	var lines, again []string
	want := runImageDir(w.cloneDir(p.ProjectID), p.RunID)
	for i := range p.Images {
		f := &p.Images[i]
		was := f.Why == ""
		if f.Path != "" && filepath.Dir(f.Path) != want {
			// Not a place this worker makes: do not write there.
			f.Why = "the saved path is not one of the worker's image folders"
			lines = append(lines, imageLine(f))
			continue
		}
		fetched := w.ensureImage(ctx, p.RunID, f)
		switch {
		case f.Why != "":
			lines = append(lines, imageLine(f))
		case fetched || !was:
			again = append(again, imageLine(f))
		}
	}
	if len(lines)+len(again) == 0 {
		return ""
	}
	note := "\n\nAbout the images in the conversation, as they are now:\n"
	if len(again) > 0 {
		note += "Open these again with the Read tool; their files are in place:\n" + strings.Join(again, "\n") + "\n"
	}
	if len(lines) > 0 {
		note += "These are unavailable; do not guess what they show:\n" + strings.Join(lines, "\n") + "\n"
	}
	return note
}

func (w *Worker) cloneDir(projectID int64) string {
	d := filepath.Join(w.cfg.Dir, "repos", strconv.FormatInt(projectID, 10))
	if abs, err := filepath.Abs(d); err == nil {
		return abs
	}
	return d
}

// imageLine is how the prompt names one image: its path, or that it is
// unavailable and why.
func imageLine(f *imageFile) string {
	if f.Why != "" {
		return fmt.Sprintf("- Image %d of message %d: unavailable (original name %q): %s", f.Number, f.Message, f.Name, f.Why)
	}
	return fmt.Sprintf("- Image %d of message %d: %s (original name %q)", f.Number, f.Message, f.Path, f.Name)
}

// savedRun is the run whose report is saved on disk, or 0.
func (w *Worker) savedRun() int64 {
	var p pending
	if ok, err := w.load(pendingFile, &p); !ok || err != nil {
		return 0
	}
	return p.RunID
}

var runImageName = regexp.MustCompile(`^run-[0-9]+$`)

// sweepImages removes the images of runs that are over: every run folder of
// every clone but the one of the saved report. Nothing else is removed.
func (w *Worker) sweepImages() {
	keep := w.savedRun()
	clones, _ := filepath.Glob(filepath.Join(w.cfg.Dir, "repos", "*", ".git", imagesDirName))
	for _, parent := range clones {
		es, err := os.ReadDir(parent)
		if err != nil {
			continue
		}
		for _, e := range es {
			if !runImageName.MatchString(e.Name()) || (keep != 0 && e.Name() == "run-"+strconv.FormatInt(keep, 10)) {
				continue
			}
			if err := os.RemoveAll(filepath.Join(parent, e.Name())); err != nil {
				w.logf("could not remove old images %s: %v", e.Name(), err)
			}
		}
		os.Remove(parent) // only when empty
	}
}

// dropRunImages removes a finished run's images, unless its report is still
// saved: a correction after a restart needs them.
func (w *Worker) dropRunImages(projectID, runID int64) {
	if runID == 0 || w.savedRun() == runID {
		return
	}
	dir := runImageDir(w.cloneDir(projectID), runID)
	if err := os.RemoveAll(dir); err != nil {
		w.logf("run %d: could not remove its images: %v", runID, err)
	}
	os.Remove(filepath.Dir(dir)) // only when empty
}
