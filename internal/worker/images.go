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
	Message int64 `json:"message"`
	// Requirement and Version are set for a reference picture of a requirement
	// version: Message is then 0.
	Requirement int64 `json:"requirement,omitempty"`
	Version     int   `json:"version,omitempty"`
	// Feedback is set for an image of send-back feedback: Message is then the
	// feedback's 1-based number.
	Feedback bool `json:"feedback,omitempty"`
	// open makes the file readable for all, for a box (build.go); not saved.
	open   bool
	Number int    `json:"number"` // 1-based, within the message
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Type   string `json:"type"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Path   string `json:"path,omitempty"`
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
			why = whyHubDown
			w.logf("run %d: fetching image %d failed (try %d of %d): %v", runID, f.ID, try+1, imageTries, err)
			continue
		}
		if !imageMatches(data, f) {
			f.Why = "the file the hub sent did not match its size or checksum"
			w.logf("run %d: image %d is unavailable: %s", runID, f.ID, f.Why)
			return true
		}
		if err := writeImage(f.Path, data, f.open); err != nil {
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
func writeImage(path string, data []byte, open bool) error {
	dirMode, fileMode := os.FileMode(0o700), os.FileMode(0o600)
	if open {
		// A box reads it as another user.
		dirMode, fileMode = 0o755, 0o644
	}
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return err
	}
	// MkdirAll leaves a parent it found as it was; the run's folder is ours.
	os.Chmod(filepath.Dir(path), dirMode)
	tmp := path + ".part"
	if err := os.WriteFile(tmp, data, fileMode); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	os.Chmod(path, fileMode)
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
		return nil, &imageGone{whyFolderDown}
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
	note := "\n\nAbout the images in the conversation or the feedback, as they are now:\n"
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
	if f.Requirement != 0 {
		if f.Why != "" {
			return fmt.Sprintf("- Image %d of R%d version %d: unavailable (original name %q): %s", f.Number, f.Requirement, f.Version, f.Name, f.Why)
		}
		return fmt.Sprintf("- Image %d of R%d version %d: %s (original name %q)", f.Number, f.Requirement, f.Version, f.Path, f.Name)
	}
	if f.Feedback {
		if f.Why != "" {
			return fmt.Sprintf("- Image %d of feedback %d: unavailable (original name %q): %s", f.Number, f.Message, f.Name, f.Why)
		}
		return fmt.Sprintf("- Image %d of feedback %d: %s (original name %q)", f.Number, f.Message, f.Path, f.Name)
	}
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

// ClaimFeedbackImage is an image of the human's send-back feedback, as a
// split, check or build claim lists it. Feedback is the 1-based place of its
// text in the claim's feedback list.
type ClaimFeedbackImage struct {
	Feedback int `json:"feedback"`
	ClaimImage
}

// feedbackImages are the claim's images of send-back feedback; split, check
// and build claims have them, and an older hub sends none.
func (c *Claim) feedbackImages() []ClaimFeedbackImage {
	switch {
	case c.Split != nil:
		return c.Split.FeedbackImages
	case c.Check != nil:
		return c.Check.FeedbackImages
	case c.Build != nil:
		return c.Build.FeedbackImages
	}
	return nil
}

// feedbackTexts are the claim's feedback texts, oldest first.
func (c *Claim) feedbackTexts() []string {
	switch {
	case c.Split != nil:
		return c.Split.Feedback
	case c.Check != nil:
		return c.Check.Feedback
	case c.Build != nil:
		return c.Build.Feedback
	}
	return nil
}

// hasFeedbackImages says whether a split or check claim lists any image of
// its feedback: those runs fetch them into the clone like a write run.
func (c *Claim) hasFeedbackImages() bool {
	return (c.Kind == "split" || c.Kind == "check") && len(c.feedbackImages()) > 0
}

// planFeedbackImages lists the files of a claim's feedback images. Names
// come from the feedback's number and the image's number, never from the
// human's file name.
func planFeedbackImages(c *Claim, dir string) []imageFile {
	var out []imageFile
	count := map[int]int{}
	for _, im := range c.feedbackImages() {
		count[im.Feedback]++
		n := count[im.Feedback]
		f := imageFile{Message: int64(im.Feedback), Feedback: true, Number: n, ID: im.ID, Name: im.Name, Type: im.Type, Size: im.Size, SHA256: im.SHA256}
		if ext := imageExt(im.Type); ext != "" {
			f.Path = filepath.Join(dir, fmt.Sprintf("f%d-i%d.%s", im.Feedback, n, ext))
		}
		out = append(out, f)
	}
	return out
}

// fetchFeedbackImages fetches the feedback images of a split or check claim
// into the run's folder of the clone.
func (w *Worker) fetchFeedbackImages(ctx context.Context, c *Claim, clone string) []imageFile {
	abs, err := filepath.Abs(clone)
	if err != nil {
		abs = clone
	}
	files := planFeedbackImages(c, runImageDir(abs, c.RunID))
	for i := range files {
		w.ensureImage(ctx, c.RunID, &files[i])
	}
	w.noteFeedbackImages(c, files)
	return files
}

// noteFeedbackImages records on the claim what became of each image, for the
// prompt, and tells the log.
func (w *Worker) noteFeedbackImages(c *Claim, files []imageFile) {
	c.fbImgs = map[imageKey]imageFile{}
	n := 0
	for _, f := range files {
		c.fbImgs[imageKey{f.Message, f.ID}] = f
		if f.Why != "" {
			n++
		}
	}
	w.logf("run %d: %d feedback images for Claude, %d unavailable", c.RunID, len(files), n)
}

// feedbackSection is the prompt's part with the human's feedback, each text
// with its images right under it: the path to read, or that the image is
// unavailable and why. It is empty without feedback.
func (c *Claim) feedbackSection(heading, note, advice string) string {
	texts := c.feedbackTexts()
	if len(texts) == 0 {
		return ""
	}
	byFeedback := map[int][]ClaimFeedbackImage{}
	for _, im := range c.feedbackImages() {
		byFeedback[im.Feedback] = append(byFeedback[im.Feedback], im)
	}
	var b strings.Builder
	b.WriteString(heading + "\n\n")
	if note != "" {
		b.WriteString(note + "\n")
	}
	any := false
	for i, t := range texts {
		b.WriteString("- " + t + "\n")
		for j, im := range byFeedback[i+1] {
			f, ok := c.fbImgs[imageKey{int64(i + 1), im.ID}]
			if !ok {
				f = imageFile{Message: int64(i + 1), Feedback: true, Number: j + 1, Name: im.Name, Why: "the worker did not fetch it"}
			}
			b.WriteString(imageLine(&f) + "\n")
			any = true
		}
	}
	b.WriteString("\n")
	if any {
		b.WriteString(advice)
	}
	return b.String()
}

// feedbackImageAdvice follows the feedback when it holds images.
const feedbackImageAdvice = "The images above are read-only copies for this run. Open each with the Read tool. Do not guess what an unavailable image shows: say that you could not see it, and tell the human when it matters to your answer.\n\n"

// buildImageAdvice follows the feedback of a build run that has images. They
// lie in the box's read-only input folder, which Claude's file tools may not
// reach in every setup.
const buildImageAdvice = "The images above are read-only copies for this run. Open each with the Read tool. If Read refuses the path, copy the file to .git/factory-images/ in your workspace and read it there; never add it to the repository. Do not guess what an unavailable image shows: say that you could not see it, and tell the human when it matters.\n\n"

// buildImagesDir is the run's folder of feedback images on the host, and
// boxImagesDir the same folder as the box sees it, read-only.
func (r *buildRun) buildImagesDir() string { return filepath.Join(r.dir, "in", "images") }

const boxImagesDir = boxIn + "/images"

// fetchFeedbackImages puts the feedback's images into in/images/ of the
// run's folder before the box starts, readable for all. A failed fetch never
// stops the run: the prompt names the image as unavailable. It sets
// r.images when at least one is there.
func (r *buildRun) fetchFeedbackImages(ctx context.Context) {
	c := r.c
	if c.Build == nil || len(c.Build.FeedbackImages) == 0 {
		return
	}
	files := planFeedbackImages(c, r.buildImagesDir())
	c.fbImgs = map[imageKey]imageFile{}
	n := 0
	for i := range files {
		f := &files[i]
		f.open = true
		r.w.ensureImage(ctx, c.RunID, f)
		if f.Why == "" {
			r.images = true
		} else {
			n++
		}
		// The prompt gives the path the box sees.
		shown := *f
		if shown.Path != "" {
			shown.Path = boxImagesDir + "/" + filepath.Base(f.Path)
		}
		c.fbImgs[imageKey{f.Message, f.ID}] = shown
	}
	r.logf("%d feedback images for Claude, %d unavailable", len(files), n)
}
