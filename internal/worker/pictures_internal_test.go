package worker

import (
	"strings"
	"testing"
)

func TestPicturePromptLines(t *testing.T) {
	r := ClaimRequirement{Number: 41, Versions: []ClaimVersion{{Version: 2, State: "approved", Title: "Looks", Text: "Nice.", Priority: 3}}}

	t.Run("a prompt without pictures is unchanged", func(t *testing.T) {
		c := &Claim{Kind: "build", Build: &BuildClaim{Requirements: []ClaimRequirement{r}}}
		var plain, with strings.Builder
		writeRequirement(&plain, r)
		writeRequirementPictures(&with, r, c)
		if plain.String() != with.String() || c.pictureAdvice() != "" {
			t.Errorf("a version without pictures changed the prompt:\n%s", with.String())
		}
	})

	t.Run("the lines name the requirement, version and caption", func(t *testing.T) {
		r.Versions[0].Pictures = []ClaimImage{{ID: 7, Name: "x.png", Type: "image/png", Caption: "the red mark"}, {ID: 8, Name: "y.png", Type: "image/png"}}
		c := &Claim{Kind: "plan", Plan: &PlanClaim{ToPlan: []ClaimRequirement{r}}}
		c.pics = map[pictureKey]imageFile{
			{41, 2, 7}: {Requirement: 41, Version: 2, Number: 1, ID: 7, Name: "x.png", Path: "/p/r41-v2-i1.png"},
			{41, 2, 8}: {Requirement: 41, Version: 2, Number: 2, ID: 8, Name: "y.png", Why: "the hub could not be reached"},
		}
		var b strings.Builder
		writeRequirementPictures(&b, r, c)
		for _, want := range []string{
			"- Image 1 of R41 version 2: /p/r41-v2-i1.png (original name \"x.png\")\n  Caption: the red mark\n",
			"- Image 2 of R41 version 2: unavailable (original name \"y.png\"): the hub could not be reached\n",
		} {
			if !strings.Contains(b.String(), want) {
				t.Errorf("lacks %q:\n%s", want, b.String())
			}
		}
		if !strings.Contains(c.pictureAdvice(), "reference pictures") || strings.Contains(c.pictureAdvice(), "factory-images") {
			t.Errorf("host advice: %q", c.pictureAdvice())
		}
		c.Kind = "review"
		c.Plan = nil
		c.Review = &ReviewClaim{Requirements: []ClaimRequirement{r}}
		if !strings.Contains(c.pictureAdvice(), "factory-images") {
			t.Errorf("box advice: %q", c.pictureAdvice())
		}
	})

	t.Run("a write claim counts only the versions its prompt shows", func(t *testing.T) {
		c := &Claim{Kind: "write", Write: &WriteClaim{}}
		c.Write.Requirements = append(c.Write.Requirements, struct {
			Number   int64          `json:"number"`
			Progress string         `json:"progress"`
			Retired  bool           `json:"retired"`
			Versions []ClaimVersion `json:"versions"`
		}{Number: 5, Versions: []ClaimVersion{
			{Version: 1, State: "superseded", Pictures: []ClaimImage{{ID: 1}}},
			{Version: 2, State: "approved", Pictures: []ClaimImage{{ID: 2}}},
		}})
		g := c.pictureGroups()
		if len(g) != 1 || g[0].ver != 2 {
			t.Errorf("groups %+v", g)
		}
	})
}
