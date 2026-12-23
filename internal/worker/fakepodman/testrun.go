package main

import (
	"bytes"
	"context"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The test-run box (boxtestrun.go): the command runs in the workspace with
// FACTORY_RESULTS set, then each .xml file under it is sent as data, within
// box-init's limits, and test_done ends the run. /in in the command is the
// host folder. A fake chromium is first on PATH, with no Playwright path
// set, so the worker's real render script runs in tests.

const (
	fakeChromiumArg    = "--fake-chromium"
	maxResultFiles     = 200
	maxResultFileBytes = 1 << 20
	maxResultBytes     = 8 << 20
)

func testRun(st start) int {
	if err := workspace(st, st.Commit); err != nil {
		emit(event{Event: "error", Error: "workspace: " + msg(err)})
		return 3
	}
	limit, err := time.ParseDuration(st.Timeout)
	if err != nil || limit <= 0 || limit > 10*time.Minute {
		limit = 10 * time.Minute
	}
	results := filepath.Join(tmp, "results")
	bin := filepath.Join(tmp, "bin")
	os.MkdirAll(results, 0o755)
	os.MkdirAll(bin, 0o755)
	self, _ := os.Executable()
	os.WriteFile(filepath.Join(bin, "chromium"), []byte("#!/bin/sh\nexec '"+self+"' "+fakeChromiumArg+" \"$@\"\n"), 0o755)
	command := st.Command
	for box, h := range mounts {
		command = strings.ReplaceAll(command, box+"/", h+"/")
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.Command("sh", "-c", command)
	cmd.Dir = repo
	var e []string
	for _, kv := range env("CI=1", "FACTORY_RESULTS="+results) {
		if !strings.HasPrefix(kv, "PLAYWRIGHT_BROWSERS_PATH=") && !strings.HasPrefix(kv, "PATH=") {
			e = append(e, kv)
		}
	}
	cmd.Env = append(e, "PATH="+bin+":"+os.Getenv("PATH"), "FACTORY_RESULTS="+results)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var o bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &o
	done := event{Event: "test_done"}
	if err := cmd.Start(); err != nil {
		done.Exit, done.Output = 127, err.Error()
		emit(done)
		return 0
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case err = <-exited:
	case <-ctx.Done():
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		err = <-exited
		done.TimedOut = true
	}
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if x, ok := err.(*exec.ExitError); ok {
		done.Exit = x.ExitCode()
	}
	done.Output = o.String()
	n, total := 0, 0
	filepath.WalkDir(results, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !d.Type().IsRegular() || !strings.HasSuffix(strings.ToLower(path), ".xml") {
			return nil
		}
		rel, _ := filepath.Rel(results, path)
		info, err := d.Info()
		if n >= maxResultFiles {
			emit(event{Event: "result_skipped", Name: rel, Error: "more than " + strconv.Itoa(maxResultFiles) + " result files"})
			return nil
		}
		if err != nil || info.Size() > maxResultFileBytes || total+int(info.Size()) > maxResultBytes {
			emit(event{Event: "result_skipped", Name: rel, Error: "over the size limit"})
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		n++
		total += len(data)
		emit(event{Event: "result_file", Name: rel, Data: string(data)})
		return nil
	})
	emit(done)
	return 0
}

// fakeChromium takes the flags the render script gives a browser: it
// writes a real PNG of --window-size to --screenshot. A page with
// FAKE-FAIL makes it fail, FAKE-NOT-PNG makes it write words, FAKE-HUGE
// makes the picture over 1 MB.
func fakeChromium(args []string) int {
	w, h, shot, page := 800, 600, "", ""
	for _, a := range args {
		switch {
		case strings.HasPrefix(a, "--window-size="):
			ws, hs, _ := strings.Cut(strings.TrimPrefix(a, "--window-size="), ",")
			w, _ = strconv.Atoi(ws)
			h, _ = strconv.Atoi(hs)
		case strings.HasPrefix(a, "--screenshot="):
			shot = strings.TrimPrefix(a, "--screenshot=")
		case strings.HasPrefix(a, "file://"):
			page = strings.TrimPrefix(a, "file://")
		}
	}
	src, err := os.ReadFile(page)
	if err != nil || shot == "" {
		os.Stderr.WriteString("fake chromium: no page\n")
		return 1
	}
	text := string(src)
	switch {
	case strings.Contains(text, "FAKE-FAIL"):
		os.Stderr.WriteString("fake chromium: the page crashed\n")
		return 1
	case strings.Contains(text, "FAKE-NOT-PNG"):
		os.WriteFile(shot, []byte("these are words, not a picture"), 0o644)
		return 0
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 200, G: 220, B: 255, A: 255})
		}
	}
	var buf bytes.Buffer
	png.Encode(&buf, img)
	b := buf.Bytes()
	if strings.Contains(text, "FAKE-HUGE") {
		// An ancillary chunk of random-looking bytes, before IEND.
		junk := make([]byte, 1<<20)
		x := uint32(1)
		for i := range junk {
			x = x*1664525 + 1013904223
			junk[i] = byte(x >> 24)
		}
		b = append(b[:len(b)-12:len(b)-12], pngChunk("teXt", junk)...)
		b = append(b, pngChunk("IEND", nil)...)
	}
	os.WriteFile(shot, b, 0o644)
	return 0
}

func pngChunk(kind string, data []byte) []byte {
	var c bytes.Buffer
	n := uint32(len(data))
	c.Write([]byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)})
	body := append([]byte(kind), data...)
	c.Write(body)
	sum := crc32ieee(body)
	c.Write([]byte{byte(sum >> 24), byte(sum >> 16), byte(sum >> 8), byte(sum)})
	return c.Bytes()
}

func crc32ieee(b []byte) uint32 { return crc32.ChecksumIEEE(b) }
