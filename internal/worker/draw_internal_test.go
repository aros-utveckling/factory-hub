package worker

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"strings"
	"testing"
)

func TestDrawSchemas(t *testing.T) {
	for name, s := range map[string]string{"plain": answerSchema, "draw": answerDrawSchema} {
		var v map[string]any
		if err := json.Unmarshal([]byte(s), &v); err != nil {
			t.Fatalf("%s schema is not JSON: %v", name, err)
		}
	}
	if strings.Contains(answerSchema, `"html"`) || strings.Contains(answerSchema, `"svg"`) || strings.Contains(answerSchema, "drawing") {
		t.Error("the plain schema offers drawings")
	}
	for _, w := range []string{`"html"`, `"svg"`, `"width"`, `"height"`} {
		if !strings.Contains(answerDrawSchema, w) {
			t.Errorf("the draw schema lacks %s", w)
		}
	}
	if specOf(drawKind).schema != answerDrawSchema || specOf("write").schema != answerSchema {
		t.Error("kinds map")
	}
	for _, k := range AIKinds {
		if k == drawKind {
			t.Error("the draw kind is for the command line only")
		}
	}
}

func TestDrawJobOf(t *testing.T) {
	big := strings.Repeat("x", maxDrawSource+1)
	cases := []struct {
		name string
		im   AnswerImage
		can  bool
		why  string // part of the reason; empty is a drawing or a path
		draw bool
	}{
		{"path", AnswerImage{Path: "a.png"}, true, "", false},
		{"html", AnswerImage{HTML: "<p>x</p>"}, true, "", true},
		{"svg", AnswerImage{SVG: "<svg/>"}, true, "", true},
		{"path and html", AnswerImage{Path: "a.png", HTML: "<p/>"}, true, "exactly one", false},
		{"html and svg", AnswerImage{SVG: "<svg/>", HTML: "<p/>"}, true, "exactly one", false},
		{"none", AnswerImage{}, true, "exactly one", false},
		{"too wide", AnswerImage{HTML: "x", Width: 2001, Height: 200}, true, "100 to 2000", false},
		{"too small", AnswerImage{HTML: "x", Width: 200, Height: 99}, true, "100 to 2000", false},
		{"edges", AnswerImage{HTML: "x", Width: 100, Height: 2000}, true, "", true},
		{"source over 200 KB", AnswerImage{HTML: big}, true, "200 KB", false},
		{"source at 200 KB", AnswerImage{HTML: big[1:]}, true, "", true},
		{"no box: svg", AnswerImage{SVG: "<svg/>"}, false, "not possible", false},
		{"no box: path", AnswerImage{Path: "a.png"}, false, "", false},
		{"no box: none", AnswerImage{}, false, "path", false},
	}
	for _, c := range cases {
		job, draw, why := drawJobOf(c.im, 3, c.can)
		if draw != c.draw || (c.why == "") != (why == "") || !strings.Contains(why, c.why) {
			t.Errorf("%s: drawing %v, why %q", c.name, draw, why)
		}
		if draw && job.Index != 3 {
			t.Errorf("%s: index %d", c.name, job.Index)
		}
	}
	job, _, _ := drawJobOf(AnswerImage{HTML: "x"}, 0, true)
	if job.W != 1200 || job.H != 800 {
		t.Errorf("default size %dx%d", job.W, job.H)
	}
	job, _, _ = drawJobOf(AnswerImage{SVG: "<svg id=a/>"}, 0, true)
	if !strings.Contains(job.Page, "<body><svg id=a/></body>") || !strings.HasPrefix(job.Page, "<!doctype html>") {
		t.Errorf("an svg is wrapped in a page: %s", job.Page)
	}
}

func pngBytes(w, h int) []byte {
	var b bytes.Buffer
	png.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h)))
	return b.Bytes()
}

func TestDecodeDrawResult(t *testing.T) {
	enc := func(b []byte) []byte { return []byte(base64.StdEncoding.EncodeToString(b)) }
	good := pngBytes(30, 20)
	if got, err := decodeDrawResult(enc(good)); err != nil || !bytes.Equal(got, good) {
		t.Fatalf("a good PNG: %v", err)
	}
	for name, c := range map[string]struct {
		data []byte
		want string
	}{
		"not base64":      {[]byte("***not base64***"), "base64"},
		"newline":         {append(enc(good), '\n'), "base64"},
		"empty":           {nil, "empty"},
		"words":           {enc([]byte("hello there")), "not a PNG"},
		"truncated":       {enc(good[:len(good)-20]), "whole PNG"},
		"too wide":        {enc(pngBytes(maxPNGSide+1, 1)), "not sensible"},
		"png and trailer": {enc(append(append([]byte{}, good...), 'x')), "whole PNG"},
	} {
		if _, err := decodeDrawResult(c.data); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestDrawWhyMissing(t *testing.T) {
	j := drawJob{N: 2}
	for name, c := range map[string]struct {
		end  testRunEnd
		want string
	}{
		"too big":    {testRunEnd{Problems: []string{"d2.xml was refused: over the size limit"}}, "too big"},
		"time":       {testRunEnd{TimedOut: true}, "time ran out"},
		"memory":     {testRunEnd{OOM: true}, "out of memory"},
		"disk":       {testRunEnd{DiskFull: true}, "disk"},
		"no browser": {testRunEnd{Exit: 1, Output: "drawing 1: other\ndrawing 2: no browser (Chromium) in the box\n"}, "no browser"},
		"other":      {testRunEnd{Exit: 7, Output: "boom"}, "exit 7"},
	} {
		if got := drawWhyMissing(j, "d2.xml", c.end); !strings.Contains(got, c.want) {
			t.Errorf("%s: %q", name, got)
		}
	}
}
