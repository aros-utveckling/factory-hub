package worker

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Reference pictures of requirements (docs/doc-worker.md). A claim lists them
// on each requirement version it holds. Host runs fetch them into the run's
// folder in the clone, together with the other images of the run; box runs
// fetch them into in/images. Names come from the requirement's number, the
// version and the picture's place, never from the human's file name.

// pictureKey names one picture of one version of a requirement.
type pictureKey struct {
	req int64
	ver int
	id  int64
}

// pictureGroup is the pictures of one requirement version.
type pictureGroup struct {
	req  int64
	ver  int
	pics []ClaimImage
}

// pictureGroups lists the versions of the claim that have pictures. A write
// run only counts the versions its prompt shows: approved and draft.
func (c *Claim) pictureGroups() []pictureGroup {
	var reqs []ClaimRequirement
	switch {
	case c.Plan != nil:
		reqs = append(append(reqs, c.Plan.ToPlan...), c.Plan.Others...)
	case c.Split != nil:
		reqs = c.Split.Requirements
	case c.Check != nil:
		reqs = c.Check.Requirements
	case c.Build != nil:
		reqs = c.Build.Requirements
	case c.Review != nil:
		reqs = c.Review.Requirements
	}
	var out []pictureGroup
	seen := map[[2]int64]bool{}
	add := func(number int64, v ClaimVersion) {
		k := [2]int64{number, int64(v.Version)}
		if len(v.Pictures) == 0 || seen[k] {
			return
		}
		seen[k] = true
		out = append(out, pictureGroup{number, v.Version, v.Pictures})
	}
	for _, r := range reqs {
		for _, v := range r.Versions {
			add(r.Number, v)
		}
	}
	if c.Write != nil {
		for _, r := range c.Write.Requirements {
			for _, v := range r.Versions {
				if v.State == "approved" || v.State == "draft" {
					add(r.Number, v)
				}
			}
		}
	}
	return out
}

// hasPictures says whether the claim lists any reference picture to fetch.
func (c *Claim) hasPictures() bool { return len(c.pictureGroups()) > 0 }

// planPictures lists the files of the claim's reference pictures in dir.
func planPictures(c *Claim, dir string) []imageFile {
	var out []imageFile
	for _, g := range c.pictureGroups() {
		for i, im := range g.pics {
			f := imageFile{Requirement: g.req, Version: g.ver, Number: i + 1, ID: im.ID, Name: im.Name, Type: im.Type, Size: im.Size, SHA256: im.SHA256}
			if ext := imageExt(im.Type); ext != "" {
				f.Path = filepath.Join(dir, fmt.Sprintf("r%d-v%d-i%d.%s", g.req, g.ver, i+1, ext))
			}
			out = append(out, f)
		}
	}
	return out
}

// hubUnreachable says whether why is a reason that says the hub or its image
// folder cannot be reached, which another picture will not change.
func hubUnreachable(why string) bool {
	return why == whyHubDown || why == whyFolderDown
}

const (
	whyHubDown    = "the hub could not be reached"
	whyFolderDown = "the hub could not read it from its image folder"
	// pictureStop is how many pictures in a row may be unreachable before the
	// worker stops asking: each try can take 10 seconds.
	pictureStop = 3
)

// ensurePictures fetches the files in turn. The same image is fetched once:
// a second place for it is a copy of the first. After pictureStop pictures in
// a row that the hub could not give, the rest are marked unavailable with the
// same reason without asking. open makes the files readable for all (a box).
func (w *Worker) ensurePictures(ctx context.Context, runID int64, files []imageFile, open bool) {
	first := map[int64]*imageFile{}
	run, last := 0, ""
	for i := range files {
		f := &files[i]
		f.open = open
		if o, ok := first[f.ID]; ok {
			if o.Why != "" {
				f.Why = o.Why
				continue
			}
			if data, err := os.ReadFile(o.Path); err == nil && f.Path != "" && imageMatches(data, f) && writeImage(f.Path, data, open) == nil {
				f.Why = ""
				continue
			}
		}
		if run >= pictureStop && f.Path != "" {
			f.Why = last
			continue
		}
		w.ensureImage(ctx, runID, f)
		if _, ok := first[f.ID]; !ok {
			first[f.ID] = f
		}
		if hubUnreachable(f.Why) {
			run, last = run+1, f.Why
		} else {
			run = 0
		}
	}
}

// fetchPictures fetches the claim's reference pictures into the run's folder
// of the clone and records the result on the claim for the prompt.
func (w *Worker) fetchPictures(ctx context.Context, c *Claim, clone string) []imageFile {
	abs, err := filepath.Abs(clone)
	if err != nil {
		abs = clone
	}
	files := planPictures(c, runImageDir(abs, c.RunID))
	w.ensurePictures(ctx, c.RunID, files, false)
	w.notePictures(c, files, nil)
	return files
}

// notePictures records what became of each picture on the claim. shown, when
// set, gives the path as the prompt names it.
func (w *Worker) notePictures(c *Claim, files []imageFile, shown func(imageFile) imageFile) {
	c.pics = map[pictureKey]imageFile{}
	n := 0
	for _, f := range files {
		if f.Why != "" {
			n++
		}
		if shown != nil {
			f = shown(f)
		}
		c.pics[pictureKey{f.Requirement, f.Version, f.ID}] = f
	}
	w.logf("run %d: %d reference pictures for Claude, %d unavailable", c.RunID, len(files), n)
}

// fetchPictures puts the claim's reference pictures into in/images/ of the
// run's folder before the box starts, readable for all. A failed fetch never
// stops the run. It sets r.images when at least one is there.
func (r *buildRun) fetchPictures(ctx context.Context) {
	c := r.c
	if !c.hasPictures() {
		return
	}
	files := planPictures(c, r.buildImagesDir())
	r.w.ensurePictures(ctx, c.RunID, files, true)
	for _, f := range files {
		if f.Why == "" {
			r.images = true
		}
	}
	r.w.notePictures(c, files, func(f imageFile) imageFile {
		// The prompt gives the path the box sees.
		if f.Path != "" {
			f.Path = boxImagesDir + "/" + filepath.Base(f.Path)
		}
		return f
	})
}

// pictureLines names the pictures of one version under it: the path to read,
// or that the picture is unavailable and why, each with its caption.
func (c *Claim) pictureLines(req int64, v ClaimVersion) string {
	if c == nil || len(v.Pictures) == 0 {
		return ""
	}
	var b strings.Builder
	for i, im := range v.Pictures {
		f, ok := c.pics[pictureKey{req, v.Version, im.ID}]
		if !ok {
			f = imageFile{Requirement: req, Version: v.Version, Number: i + 1, Name: im.Name, Why: "the worker did not fetch it"}
		}
		b.WriteString(imageLine(&f) + "\n")
		if im.Caption != "" {
			b.WriteString("  Caption: " + im.Caption + "\n")
		}
	}
	return b.String()
}

const (
	pictureAdviceHost = "The images under the requirements above are the human's reference pictures: they show what the requirement means. They are read-only copies for this run. Open each with the Read tool. Do not guess what an unavailable image shows: say that you could not see it, and tell the human when it matters to your answer.\n\n"
	pictureAdviceBox  = "The images under the requirements above are the human's reference pictures: they show what the requirement means. They are read-only copies for this run. Open each with the Read tool. If Read refuses the path, copy the file to .git/factory-images/ in your workspace and read it there; never add it to the repository. Do not guess what an unavailable image shows: say that you could not see it, and tell the human when it matters.\n\n"
)

// pictureAdvice follows the requirements when they hold pictures. It is empty
// without any.
func (c *Claim) pictureAdvice() string {
	if !c.hasPictures() {
		return ""
	}
	if c.Kind == "build" || c.Kind == "review" {
		return pictureAdviceBox
	}
	return pictureAdviceHost
}
