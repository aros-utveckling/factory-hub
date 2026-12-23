package worker

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Draft answers can carry reference pictures (docs/doc-worker.md). A picture
// is named by its hub image ID. The hub judges whether an image is allowed.

const (
	maxDraftPictures   = 10
	maxPictureCaption  = 200
	pictureOptionsHead = "# Images you can use on drafts\n\n"
)

// DraftPicture is a reference picture on a draft: a hub image ID and a caption.
type DraftPicture struct {
	Image   int64  `json:"image"`
	Caption string `json:"caption,omitempty"`
}

// checkPictures checks the form of a draft's pictures; label names the draft.
func checkPictures(label string, pics *[]DraftPicture) []string {
	if pics == nil {
		return nil
	}
	var p []string
	if len(*pics) > maxDraftPictures {
		p = append(p, fmt.Sprintf("%s: pictures: at most %d, and %d were given", label, maxDraftPictures, len(*pics)))
	}
	seen := map[int64]bool{}
	for i, pic := range *pics {
		l := fmt.Sprintf("%s: picture %d", label, i+1)
		if seen[pic.Image] {
			p = append(p, fmt.Sprintf("%s: image %d is given twice", l, pic.Image))
		}
		seen[pic.Image] = true
		switch {
		case strings.ContainsAny(pic.Caption, "\r\n"):
			p = append(p, l+": the caption must be one line")
		case utf8.RuneCountInString(pic.Caption) > maxPictureCaption:
			p = append(p, fmt.Sprintf("%s: the caption is over %d characters", l, maxPictureCaption))
		}
	}
	return p
}

// pickedIn says whether the human picked image id in message m.
func pickedIn(m ClaimMessage, id int64) bool {
	if m.Choice == nil {
		return false
	}
	for _, p := range m.Choice.Picked {
		if p == id {
			return true
		}
	}
	return false
}

// pictureOptions lists the images Claude can put on a draft. It is empty when
// there are none, so a prompt without images is unchanged.
func (c *Claim) pictureOptions() string {
	if c.Write == nil {
		return ""
	}
	var lines []string
	add := func(id int64, where, caption string, picked bool) {
		l := fmt.Sprintf("Image ID %d: %s", id, where)
		if caption != "" {
			l += `, caption "` + caption + `"`
		}
		if picked {
			l += ", picked by the human"
		}
		lines = append(lines, "* "+l)
	}
	for _, m := range c.Write.Messages {
		for i, im := range m.Images {
			add(im.ID, fmt.Sprintf("image %d of message %d", i+1, m.ID), im.Caption, pickedIn(m, im.ID))
		}
	}
	for _, r := range c.Write.Requirements {
		for _, v := range r.Versions {
			if v.State != "approved" && v.State != "draft" {
				continue
			}
			for _, im := range v.Pictures {
				add(im.ID, fmt.Sprintf("on R%d version %d", r.Number, v.Version), im.Caption, false)
			}
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return pictureOptionsHead + strings.Join(lines, "\n") + fmt.Sprintf(`

To put pictures on a draft, give "pictures" on it: a list of {"image": ID, "caption": "one line, optional"}. Leave "pictures" out to keep a requirement's pictures as they are. A list is the whole new list, so include the ones to keep, with their captions; an empty list removes them all. At most %d pictures per draft. Use only images of this session or pictures already on that requirement. Pictures made in this same answer cannot be used yet.

`, maxDraftPictures)
}
