package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"
)

// Pictures in a write answer (WK-14, WK-16). Claude names them; the worker
// turns each into bytes before the report is saved, so a saved report is
// complete and is sent again after a restart without reading files again.
// The hub judges the file kind, not the worker.

const (
	maxAnswerImages     = 10
	maxAnswerImagesSize = 100 << 20
	maxCaptionLen       = 200
)

// AnswerImage is a picture of an answer: exactly one of Path (a file in the
// repo), HTML or SVG (a drawing the worker renders, draw.go).
type AnswerImage struct {
	Caption string `json:"caption"`
	Path    string `json:"path,omitempty"`
	HTML    string `json:"html,omitempty"`
	SVG     string `json:"svg,omitempty"`
	Width   int    `json:"width,omitempty"`
	Height  int    `json:"height,omitempty"`
}

// reportImage is a picture in a report, as docs/doc-worker-api.md says.
type reportImage struct {
	Name    string `json:"name,omitempty"`
	Caption string `json:"caption"`
	Data    []byte `json:"data"`
}

// attachImages adds the answer's pictures to a successful write report. It
// returns problems for Claude to correct. over is true when the run's
// context ended: the run is given back and no report is sent.
func (w *Worker) attachImages(ctx context.Context, p *pending, dir string, res claudeResult, rep json.RawMessage) (json.RawMessage, []string, bool) {
	if p.Kind == "plan" {
		return w.attachPlanImages(ctx, p, dir, res, rep)
	}
	if p.Kind != "write" && p.Kind != "" {
		return rep, nil, false
	}
	var a Answer
	var r report
	if json.Unmarshal(res.Output, &a) != nil || len(a.Images) == 0 || json.Unmarshal(rep, &r) != nil || r.Outcome != "success" {
		return rep, nil, false
	}
	pb := w.drawBox(p)
	imgs, jobs, problems := readAnswerImages(dir, a.Images, pb != nil)
	if len(problems) == 0 && len(jobs) > 0 {
		var png map[int][]byte
		png, problems = w.renderDrawings(ctx, p.RunID, pb, dir, jobs)
		for _, j := range jobs {
			if png[j.Index] != nil {
				imgs[j.Index].Data = png[j.Index]
			}
		}
	}
	if ctx.Err() != nil {
		w.ended(ctx, p.RunID)
		return nil, nil, true
	}
	if len(problems) > 0 {
		return nil, problems, false
	}
	r.Images = imgs
	b, err := json.Marshal(r)
	if err != nil {
		return nil, []string{"the pictures could not be put in the report: " + err.Error()}, false
	}
	return b, nil, false
}

// readAnswerImages reads every named picture, or says what is wrong. A
// drawing (when canDraw) is not read: its place in the result has no data,
// and it is returned as a job to render.
func readAnswerImages(dir string, in []AnswerImage, canDraw bool) ([]reportImage, []drawJob, []string) {
	var p []string
	var jobs []drawJob
	if len(in) > maxAnswerImages {
		return nil, nil, []string{fmt.Sprintf("images: %d pictures; at most %d are allowed in a reply", len(in), maxAnswerImages)}
	}
	var out []reportImage
	total := 0
	for i, im := range in {
		l := fmt.Sprintf("image %d", i+1)
		c := strings.TrimSpace(im.Caption)
		switch {
		case c == "":
			p = append(p, l+": the caption is required")
		case strings.ContainsAny(c, "\r\n"):
			p = append(p, l+": the caption must be one line")
		case utf8.RuneCountInString(c) > maxCaptionLen:
			p = append(p, fmt.Sprintf("%s: the caption has %d characters; at most %d are allowed", l, utf8.RuneCountInString(c), maxCaptionLen))
		}
		if job, drawing, why := drawJobOf(im, len(out), canDraw); why != "" {
			p = append(p, l+": "+why)
			continue
		} else if drawing {
			jobs = append(jobs, job)
			out = append(out, reportImage{Name: "drawing-" + strconv.Itoa(i+1) + ".png", Caption: c})
			continue
		}
		data, err := readRepoFile(dir, im.Path)
		if err != nil {
			p = append(p, fmt.Sprintf("%s: %s: %v", l, im.Path, err))
			continue
		}
		total += len(data)
		if total > maxAnswerImagesSize {
			p = append(p, fmt.Sprintf("%s: the pictures together are over %d MB", l, maxAnswerImagesSize>>20))
			continue
		}
		out = append(out, reportImage{Name: filepath.Base(filepath.Clean(im.Path)), Caption: c, Data: data})
	}
	if len(p) > 0 {
		return nil, nil, p
	}
	return out, jobs, nil
}

// repoRel turns a path into one relative to the clone, or says why not.
func repoRel(dir, path string) (string, error) {
	rel := path
	if filepath.IsAbs(path) {
		root := filepath.Clean(dir)
		r, err := filepath.Rel(root, filepath.Clean(path))
		if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
			real, e2 := filepath.EvalSymlinks(root)
			if e2 != nil {
				return "", fmt.Errorf("the path is outside the project's repo")
			}
			r, err = filepath.Rel(real, filepath.Clean(path))
		}
		if err != nil {
			return "", fmt.Errorf("the path is outside the project's repo")
		}
		rel = r
	}
	rel = filepath.Clean(rel)
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("the path is outside the project's repo")
	}
	if rel == "." {
		return "", fmt.Errorf("the path is a folder, not a file")
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if strings.EqualFold(part, ".git") {
			return "", fmt.Errorf("a path under .git is not allowed")
		}
	}
	return rel, nil
}

// readRepoFile reads a plain file inside the clone. It follows no link, not
// even a linked folder on the way, and does not wait on a pipe.
func readRepoFile(dir, path string) ([]byte, error) {
	rel, err := repoRel(dir, path)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("the repo could not be opened")
	}
	defer root.Close()
	parts := strings.Split(rel, string(filepath.Separator))
	for i := range parts {
		fi, err := root.Lstat(filepath.Join(parts[:i+1]...))
		if err != nil {
			if os.IsNotExist(err) {
				return nil, fmt.Errorf("no such file in the repo")
			}
			return nil, fmt.Errorf("the file could not be read")
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return nil, fmt.Errorf("links are not allowed")
		}
		if i < len(parts)-1 && !fi.IsDir() {
			return nil, fmt.Errorf("no such file in the repo")
		}
	}
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("the file could not be opened")
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("the file could not be read")
	}
	if !fi.Mode().IsRegular() {
		if fi.IsDir() {
			return nil, fmt.Errorf("the path is a folder, not a file")
		}
		return nil, fmt.Errorf("not a plain file")
	}
	if fi.Size() > maxImageSize {
		return nil, fmt.Errorf("the file is over %d MB", maxImageSize>>20)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxImageSize+1))
	if err != nil {
		return nil, fmt.Errorf("the file could not be read")
	}
	if len(data) > maxImageSize {
		return nil, fmt.Errorf("the file is over %d MB", maxImageSize>>20)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("the file is empty")
	}
	return data, nil
}
