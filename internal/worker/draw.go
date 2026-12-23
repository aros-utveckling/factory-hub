package worker

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Drawings in a write answer (WK-14, WK-16, WK-35). An image may be html or
// svg source instead of a path. The worker renders it to PNG in a box: the
// test-run box, with no network, no login and no Claude, never on the
// host. The PNG comes back base64-encoded in a .xml result file, because
// only .xml files, and only as text, leave that box.

const (
	// drawKind is the kind name of a write run whose schema offers drawings
	// (claudeArgs only; reports and the hub keep the kind write).
	drawKind = "write-draw"

	maxDrawSource = 200 << 10
	minDrawSide   = 100
	maxDrawSide   = 2000
	defDrawWidth  = 1200
	defDrawHeight = 800
	// perDrawing is the time the script gives each screenshot.
	perDrawing = 30 * time.Second
	// maxPNGSide is the largest side of a result the worker accepts.
	maxPNGSide = 4000
)

// drawJob is one drawing to render. Index is its place in the answer's
// images; N is its number in the box (from 1).
type drawJob struct {
	Index   int
	N       int
	Caption string
	Page    string
	W, H    int
	// Label names the image in a problem when "image N" is not enough.
	Label string
}

// drawBox returns the project's box if this worker can render drawings for
// the run: the same check as workingBox, and the worker's own program to
// run in it. A pending report saved without a repo URL has none.
func (w *Worker) drawBox(p *pending) *ProjectBox {
	if p.RepoURL == "" || w.cfg.Self == "" {
		return nil
	}
	pb, _ := w.workingBoxFor(p.ProjectID, p.RepoURL)
	return pb
}

// argKind is the kind for claudeArgs: write runs of a worker that can
// render drawings get the schema that offers them.
func (w *Worker) argKind(p *pending) string {
	if p.Kind == "plan" && w.drawBox(p) != nil {
		return planDrawKind
	}
	if (p.Kind == "write" || p.Kind == "") && w.drawBox(p) != nil {
		return drawKind
	}
	return p.Kind
}

// drawJobOf judges an image's sources. It returns the job when the image is
// a drawing, or why the image is wrong.
func drawJobOf(im AnswerImage, index int, canDraw bool) (job drawJob, drawing bool, why string) {
	n := 0
	for _, s := range []string{im.Path, im.HTML, im.SVG} {
		if strings.TrimSpace(s) != "" {
			n++
		}
	}
	if n != 1 {
		if canDraw {
			return job, false, "give exactly one of path, html and svg"
		}
		return job, false, "give the picture's path in the repo"
	}
	if strings.TrimSpace(im.Path) != "" {
		return job, false, ""
	}
	if !canDraw {
		return job, false, "drawings (html, svg) are not possible here; give a picture's path in the repo, or answer without it"
	}
	w, h := im.Width, im.Height
	if w == 0 {
		w = defDrawWidth
	}
	if h == 0 {
		h = defDrawHeight
	}
	if w < minDrawSide || w > maxDrawSide || h < minDrawSide || h > maxDrawSide {
		return job, false, fmt.Sprintf("width and height must be %d to %d pixels", minDrawSide, maxDrawSide)
	}
	src, kind := im.HTML, "html"
	if strings.TrimSpace(im.SVG) != "" {
		src, kind = im.SVG, "svg"
	}
	if len(src) > maxDrawSource {
		return job, false, fmt.Sprintf("the %s source is %d KB; at most %d KB are allowed", kind, len(src)>>10, maxDrawSource>>10)
	}
	page := src
	if kind == "svg" {
		page = "<!doctype html><html><head><meta charset=\"utf-8\"><style>html,body{margin:0;background:#fff}svg{display:block}</style></head><body>" + src + "</body></html>"
	}
	return drawJob{Index: index, Page: page, W: w, H: h}, true, ""
}

// drawScript runs in the box as `sh /in/draw/render.sh`. It finds the
// pages and the list of sizes next to itself, takes one screenshot of each
// and writes the PNG base64-encoded to $FACTORY_RESULTS/d<n>.xml. The
// browser's own sandbox is off: the box is the sandbox.
const drawScript = `#!/bin/sh
here=$(cd "$(dirname "$0")" && pwd)
out=${FACTORY_RESULTS:-/tmp/factory-results}
mkdir -p "$out"
tmp=$(mktemp -d) || exit 1
browser=
if [ -n "$PLAYWRIGHT_BROWSERS_PATH" ] && [ -d "$PLAYWRIGHT_BROWSERS_PATH" ]; then
  for name in headless_shell chrome; do
    browser=$(find "$PLAYWRIGHT_BROWSERS_PATH" -type f -name "$name" 2>/dev/null | sort | head -n 1)
    [ -n "$browser" ] && break
  done
fi
if [ -z "$browser" ]; then
  for name in chromium chromium-browser; do
    browser=$(command -v "$name") && break
  done
fi
status=0
while read -r n w h; do
  [ -n "$n" ] || continue
  if [ -z "$browser" ]; then
    echo "drawing $n: no browser (Chromium) in the box" >&2
    status=1
    continue
  fi
  png="$tmp/$n.png"
  timeout 30 "$browser" --headless --no-sandbox --disable-gpu --disable-dev-shm-usage --hide-scrollbars \
    --force-device-scale-factor=1 --window-size="$w,$h" --user-data-dir="$tmp/profile$n" \
    --screenshot="$png" "file://$here/$n.html" >"$tmp/log$n" 2>&1
  rc=$?
  if [ "$rc" -eq 124 ]; then
    echo "drawing $n: the browser took over 30 seconds" >&2
    status=1
    continue
  fi
  if [ ! -s "$png" ]; then
    echo "drawing $n: the browser made no picture (exit $rc): $(tail -c 300 "$tmp/log$n" | tr '\n' ' ')" >&2
    status=1
    continue
  fi
  base64 < "$png" | tr -d '\n' > "$out/d$n.xml"
done < "$here/list"
exit $status
`

// renderDrawings renders the jobs in one box and returns the PNG of each,
// by its answer index, or the problems for Claude. A cancelled ctx gives
// neither.
func (w *Worker) renderDrawings(ctx context.Context, runID int64, pb *ProjectBox, repo string, jobs []drawJob) (map[int][]byte, []string) {
	for i := range jobs {
		jobs[i].N = i + 1
	}
	problem := func(j drawJob, why string) string {
		l := fmt.Sprintf("image %d", j.Index+1)
		if j.Label != "" {
			l = j.Label
		}
		return fmt.Sprintf("%s: the drawing could not be rendered: %s. You can answer without this drawing, or give a corrected one.", l, why)
	}
	failAll := func(why string) (map[int][]byte, []string) {
		var ps []string
		for _, j := range jobs {
			ps = append(ps, problem(j, why))
		}
		return nil, ps
	}
	commit, err := w.gitOut(ctx, repo, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil
		}
		return failAll("the repo's current commit could not be found")
	}
	s := &suiteRun{w: w, pb: pb, repo: repo, runID: runID, noNet: true,
		dir: filepath.Join(w.cfg.Dir, "b", strconv.FormatInt(runID, 10)+"-draw")}
	defer s.cleanup()
	if err := writeDrawSources(s.dir, jobs); err != nil {
		return failAll("the box could not be prepared: " + clip(cleanErr(err), 200))
	}
	limit := time.Duration(len(jobs))*perDrawing + time.Minute
	s.logf("rendering %d drawings in a box", len(jobs))
	files, end, err := s.run(ctx, commit, "sh "+boxIn+"/draw/render.sh", limit)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil
		}
		s.logf("the drawing box could not run: %v", err)
		return failAll("the box could not start: " + clip(cleanErr(err), 200))
	}
	if ctx.Err() != nil {
		return nil, nil
	}
	byName := map[string][]byte{}
	for _, f := range files {
		byName[f.Name] = f.Data
	}
	out := map[int][]byte{}
	var ps []string
	for _, j := range jobs {
		name := "d" + strconv.Itoa(j.N) + ".xml"
		data, ok := byName[name]
		if !ok {
			ps = append(ps, problem(j, drawWhyMissing(j, name, end)))
			continue
		}
		pngData, err := decodeDrawResult(data)
		if err != nil {
			ps = append(ps, problem(j, err.Error()))
			continue
		}
		out[j.Index] = pngData
	}
	if len(ps) > 0 {
		return nil, ps
	}
	return out, nil
}

// writeDrawSources writes the pages, the list of sizes and the script into
// the run's in/draw folder, readable by the box's user.
func writeDrawSources(dir string, jobs []drawJob) error {
	d := filepath.Join(dir, "in", "draw")
	if err := os.MkdirAll(d, 0o755); err != nil {
		return err
	}
	os.Chmod(filepath.Join(dir, "in"), 0o755)
	os.Chmod(d, 0o755)
	var list strings.Builder
	for _, j := range jobs {
		n := strconv.Itoa(j.N)
		if err := os.WriteFile(filepath.Join(d, n+".html"), []byte(j.Page), 0o644); err != nil {
			return err
		}
		fmt.Fprintf(&list, "%d %d %d\n", j.N, j.W, j.H)
	}
	if err := os.WriteFile(filepath.Join(d, "list"), []byte(list.String()), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(d, "render.sh"), []byte(drawScript), 0o644)
}

// drawWhyMissing says why a drawing has no result file.
func drawWhyMissing(j drawJob, name string, end testRunEnd) string {
	for _, p := range end.Problems {
		if strings.HasPrefix(p, name+" was refused") {
			if strings.Contains(p, "size limit") || strings.Contains(p, "too many") {
				return fmt.Sprintf("the picture is too big (at most %d KB as PNG)", maxResultFileBytes*3/4>>10)
			}
			return "the box refused the result: " + clip(p, 200)
		}
	}
	switch {
	case end.TimedOut:
		return "time ran out in the box"
	case end.OOM:
		return "the box ran out of memory"
	case end.DiskFull:
		return "the box ran out of disk space"
	}
	prefix := "drawing " + strconv.Itoa(j.N) + ": "
	for _, line := range strings.Split(end.Output, "\n") {
		if r, ok := strings.CutPrefix(strings.TrimSpace(line), prefix); ok {
			return clip(r, 300)
		}
	}
	last := ""
	if lines := strings.Split(strings.TrimSpace(end.Output), "\n"); len(lines) > 0 {
		last = lines[len(lines)-1]
	}
	if last != "" {
		return fmt.Sprintf("the box made no picture (exit %d): %s", end.Exit, clip(last, 200))
	}
	return fmt.Sprintf("the box made no picture (exit %d)", end.Exit)
}

// decodeDrawResult checks a result file from the box, which is trusted
// with nothing: strict base64, then a real PNG of a sensible size.
func decodeDrawResult(data []byte) ([]byte, error) {
	raw, err := base64.StdEncoding.Strict().DecodeString(string(data))
	// The decoder skips line breaks; a result with one is not strict.
	if err != nil || bytes.ContainsAny(data, "\r\n") {
		return nil, fmt.Errorf("the result is not valid base64")
	}
	if len(raw) == 0 || len(raw) > maxResultFileBytes {
		return nil, fmt.Errorf("the result is empty or too big")
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("the result is not a PNG picture")
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxPNGSide || cfg.Height > maxPNGSide {
		return nil, fmt.Errorf("the picture's size %dx%d is not sensible", cfg.Width, cfg.Height)
	}
	if !bytes.HasSuffix(raw, []byte("IEND\xaeB`\x82")) {
		return nil, fmt.Errorf("the result is not a whole PNG picture")
	}
	return raw, nil
}

// drawAdvice is added to a write prompt only when this worker can render
// drawings.
const drawAdvice = `
# Drawings

Instead of a "path", an image may be a drawing: give "html" (a whole page) or "svg" (the source), and optionally "width" and "height" in pixels (100 to 2000; default 1200 by 800). Give exactly one of path, html and svg per image. The worker draws it to a PNG picture in an isolated box. The drawing must be self-contained: it has no network, so it can't load outside files, fonts or scripts from the web. Keep the source under 200 KB and the picture under about 750 KB as PNG, so prefer flat colours over photos. Use drawings for mockups and diagrams that help the human; most replies need none. If a drawing can't be rendered you get the reason and may correct it or answer without it.
`
