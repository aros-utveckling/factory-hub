package worker

import (
	"context"
	"encoding/json"
	"fmt"
)

// Diagrams on proposed epics (WK-14, WK-16). A plan answer may give each
// epic images, by repo path or as a drawing, as a write answer does. The
// worker turns them into bytes before the report is saved, so a saved plan
// report is complete and is sent again after a restart as it is.

// planDrawKind is the kind name of a plan run whose schema offers
// drawings (claudeArgs only; reports and the hub keep the kind plan).
const planDrawKind = "plan-draw"

// planSchemaImages is an epic's optional images list; drawings (the
// answerSchemaDraw fields) are added only for a worker with a working box.
const planSchemaImages = `,"images":{"type":"array","description":"Optional diagrams with captions that help the human understand the epic.","items":{"type":"object","additionalProperties":false,"required":["caption"],"properties":{"caption":{"type":"string","description":"One short line."},"path":{"type":"string","description":"Path of a picture file in the project's repo."}`

const planSchemaImagesEnd = `}}}`

// reportEpic is an epic in a plan report: the answer's fields with the
// diagrams as data (docs/doc-worker-api.md). The outer Images shadows the
// answer's list, which a report never holds.
type reportEpic struct {
	PlanEpic
	Images []reportImage `json:"images,omitempty"`
}

func reportEpics(in []PlanEpic) []reportEpic {
	var out []reportEpic
	for _, e := range in {
		e.Images = nil
		out = append(out, reportEpic{PlanEpic: e})
	}
	return out
}

// attachPlanImages adds the diagrams of a plan answer to its report. Like
// attachImages it returns problems for Claude, and over when the run's
// context ended.
func (w *Worker) attachPlanImages(ctx context.Context, p *pending, dir string, res claudeResult, rep json.RawMessage) (json.RawMessage, []string, bool) {
	var a planAnswer
	var r report
	if json.Unmarshal(res.Output, &a) != nil || json.Unmarshal(rep, &r) != nil || r.Outcome != "success" || len(r.Epics) != len(a.Epics) {
		return rep, nil, false
	}
	any := false
	for _, e := range a.Epics {
		if len(e.Images) > 0 {
			any = true
		}
	}
	if !any {
		return rep, nil, false
	}
	pb := w.drawBox(p)
	var problems []string
	var jobs []drawJob
	type place struct{ epic, image int }
	var where []place // by global index
	total := 0
	for i, e := range a.Epics {
		if len(e.Images) == 0 {
			continue
		}
		imgs, js, ps := readAnswerImages(dir, e.Images, pb != nil)
		for _, s := range ps {
			problems = append(problems, fmt.Sprintf("epic %d, %s", i+1, s))
		}
		if len(ps) > 0 {
			continue
		}
		base := len(where)
		for k := range imgs {
			where = append(where, place{i, k})
			total += len(imgs[k].Data)
		}
		for _, j := range js {
			j.Index += base
			j.Label = fmt.Sprintf("epic %d, image %d", i+1, where[j.Index].image+1)
			jobs = append(jobs, j)
		}
		r.Epics[i].Images = imgs
	}
	if len(problems) == 0 && total > maxAnswerImagesSize {
		problems = append(problems, fmt.Sprintf("the pictures of all epics together are over %d MB", maxAnswerImagesSize>>20))
	}
	if len(problems) == 0 && len(jobs) > 0 {
		var png map[int][]byte
		png, problems = w.renderDrawings(ctx, p.RunID, pb, dir, jobs)
		for _, j := range jobs {
			if d := png[j.Index]; d != nil {
				pl := where[j.Index]
				r.Epics[pl.epic].Images[pl.image].Data = d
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
	b, err := json.Marshal(r)
	if err != nil {
		return nil, []string{"the diagrams could not be put in the report: " + err.Error()}, false
	}
	return b, nil, false
}

// planImageAdvice is added to a plan prompt: diagrams are optional.
const planImageAdvice = `
# Diagrams for an epic

You may add diagrams with captions to a proposed epic, to help the human understand the plan before approving it. They are optional: most epics need none. Add them to the epic's "images": each has a short one-line "caption" (at most 200 characters) and a "path" of a picture file in the project's repo (relative to your working folder, inside the repo; links, anything under .git and anything outside the repo are refused). A picture can be PNG, JPEG, WebP or GIF, at most 10 MB; at most 10 per epic and 100 MB in all. Add one when it helps: for a flow, a structure, a page layout or something else that is hard to explain in words, and not for decoration. Make it readable, and make it match the epic's text. If an image is refused you get the reason and may correct your answer.
`

// planDrawAdvice is added only when this worker can render drawings.
const planDrawAdvice = `
Instead of a "path", a diagram may be a drawing: give "html" (a whole page) or "svg" (the source), and optionally "width" and "height" in pixels (100 to 2000; default 1200 by 800). Give exactly one of path, html and svg per image. The worker draws it to a PNG picture in an isolated box with no network, so the drawing must be self-contained: no outside files, fonts or scripts. Keep the source under 200 KB and the picture under about 750 KB as PNG, so prefer flat colours. If a drawing can't be rendered you get the reason and may correct it or answer without it.
`

// planSchema is passed to --json-schema; planDrawSchema is the same with
// drawings (draw.go), for a worker that has a working box.
const planSchema = planSchemaA + planSchemaImages + planSchemaImagesEnd + planSchemaB
const planDrawSchema = planSchemaA + planSchemaImages + answerSchemaDraw + planSchemaImagesEnd + planSchemaB
