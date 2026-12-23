package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/images"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

const (
	maxImageBytes    = 10 << 20  // per image
	maxImagesPerSend = 10        // per message
	maxUploadBytes   = 120 << 20 // the whole upload body
	maxTextBytes     = 1 << 20   // the written text

	uploadReadTime  = 10 * time.Minute
	uploadWriteTime = 15 * time.Minute
	imageWriteTime  = 2 * time.Minute

	// imageBox is the side of the box a small picture is fitted into.
	imageBox = 240
)

// fitImage scales a stored size down to fit the box, never up, never under
// 1 px. The page gives it as width and height, so it does not jump.
func fitImage(w, h int) (int, int) {
	if w <= 0 || h <= 0 {
		return imageBox, imageBox
	}
	if w <= imageBox && h <= imageBox {
		return w, h
	}
	scale := float64(imageBox) / float64(max(w, h))
	return max(1, int(float64(w)*scale+0.5)), max(1, int(float64(h)*scale+0.5))
}

// refuse answers a send that did not happen. The plain form gets the session
// page (422) with the text kept. An htmx send gets 200 with the problems for
// the box by the form and a header that stops the form from resetting.
func (s *Server) refuse(w http.ResponseWriter, r *http.Request, id int64, problems []string, text string) {
	if r.Header.Get("HX-Request") != "" {
		h := w.Header()
		h.Set("HX-Retarget", "#send-problems")
		h.Set("HX-Reswap", "innerHTML")
		h.Set("X-Send-Refused", "1")
		render(w, s.sessionTmpl, "problems", problems)
		return
	}
	s.renderSessionText(w, r, id, problems, text)
}

func (s *Server) handleSessionMessage(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "session")
	if !ok {
		return
	}
	who := store.UserActor(sessionFromContext(r.Context()).UserID)
	var text string
	var files []string // temporary files, in order
	var names []string
	mt, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mt == "multipart/form-data" && params["boundary"] != "" {
		ss, err := s.store.Session(id)
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			serverError(w, err)
			return
		}
		if !ss.Open() {
			s.refuse(w, r, id, []string{"the session is closed; reopen it to send messages"}, "")
			return
		}
		var problems []string
		var cleanup func()
		text, files, names, problems, cleanup, err = s.readMultipart(w, r, "text")
		defer cleanup()
		if err != nil {
			serverError(w, err)
			return
		}
		if len(problems) > 0 {
			s.refuse(w, r, id, problems, text)
			return
		}
	} else {
		text = r.PostFormValue("text")
	}

	imgs, saved, problems, err := s.saveUploads(r, files, names)
	if err != nil {
		if errors.Is(err, images.ErrUnavailable) {
			s.refuse(w, r, id, []string{imagesAway}, text)
			return
		}
		serverError(w, err)
		return
	}
	if len(problems) > 0 {
		s.refuse(w, r, id, problems, text)
		return
	}

	workerID, err := s.store.SendMessageImages(id, who, text, imgs)
	if err != nil && len(saved) > 0 {
		s.cfg.Images.Discard(context.WithoutCancel(r.Context()), saved)
	}
	var verr *store.ValidationError
	var cerr *store.ConflictError
	switch {
	case errors.As(err, &verr):
		s.refuse(w, r, id, verr.Problems, text)
		return
	case errors.As(err, &cerr):
		s.refuse(w, r, id, []string{cerr.Reason}, text)
		return
	case err != nil:
		actionError(w, r, err)
		return
	}
	s.waiters.wake(workerID)
	if r.Header.Get("HX-Request") != "" {
		// Only the live region: the page's own poll adds or removes forms.
		v, err := s.loadSessionView(id)
		if err != nil {
			serverError(w, err)
			return
		}
		v.Stamp, _ = s.liveStamp(v)
		s.renderLive(w, v, nil, nil)
		return
	}
	redirect(w, r, fmt.Sprintf("/sessions/%d", id))
}

func reason(err error) string {
	return err.Error()
}

// readUpload reads the multipart body as a stream: the text, and each file
// into dir. A file that is too big is skipped, so every wrong file is named.
func readUpload(r *http.Request, dir, field string) (text string, files, names, problems []string) {
	mr, err := r.MultipartReader()
	if err != nil {
		return "", nil, nil, []string{"the message could not be read"}
	}
	count := 0
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				problems = append(problems, fmt.Sprintf("the pictures are more than %d MB in total", mbe.Limit>>20))
			} else {
				problems = append(problems, "the upload was cut off before it ended; try again")
			}
			return text, nil, nil, problems
		}
		switch {
		case part.FileName() == "" && part.FormName() == field:
			b, _ := io.ReadAll(io.LimitReader(part, maxTextBytes))
			text = string(b)
			io.Copy(io.Discard, part)
		case part.FileName() == "":
			io.Copy(io.Discard, part)
		default:
			name := store.CleanImageName(part.FileName())
			count++
			if count > maxImagesPerSend {
				io.Copy(io.Discard, part)
				continue
			}
			f, err := os.Create(filepath.Join(dir, strconv.Itoa(count)))
			if err != nil {
				problems = append(problems, name+": could not be handled")
				io.Copy(io.Discard, part)
				continue
			}
			n, err := io.Copy(f, io.LimitReader(part, maxImageBytes+1))
			f.Close()
			if n > maxImageBytes {
				problems = append(problems, fmt.Sprintf("%s: the image is bigger than %d MB", name, maxImageBytes>>20))
				os.Remove(f.Name())
				io.Copy(io.Discard, part)
				continue
			}
			if err != nil {
				var mbe *http.MaxBytesError
				if errors.As(err, &mbe) {
					problems = append(problems, fmt.Sprintf("the pictures are more than %d MB in total", mbe.Limit>>20))
				} else {
					problems = append(problems, "the upload was cut off before it ended; try again")
				}
				return text, nil, nil, problems
			}
			files = append(files, f.Name())
			names = append(names, name)
		}
	}
	if count > maxImagesPerSend {
		problems = append(problems, fmt.Sprintf("a message can have %d images at most, and %d were sent", maxImagesPerSend, count))
	}
	return text, files, names, problems
}

// handleSessionImage returns one image of a session. The page itself never
// touches the folder; only this does.
func (s *Server) handleSessionImage(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathID(w, r, "session")
	if !ok {
		return
	}
	iid, ok := pathID(w, r, "image")
	if !ok {
		return
	}
	im, err := s.store.SessionImage(sid, iid)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	s.serveImage(w, r, im)
}

// handleEpicImage returns one diagram of an epic, or a picture of its review. Like the session's, the
// page never touches the folder; only this does.
func (s *Server) handleEpicImage(w http.ResponseWriter, r *http.Request) {
	eid, ok := pathID(w, r, "epic")
	if !ok {
		return
	}
	iid, ok := pathID(w, r, "image")
	if !ok {
		return
	}
	im, err := s.store.EpicImage(eid, iid)
	if errors.Is(err, store.ErrNotFound) {
		im, err = s.store.ReviewImage(eid, iid)
	}
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	s.serveImage(w, r, im)
}

// serveImage writes a stored image with the safe headers, or 503 when the
// folder cannot give it.
func (s *Server) serveImage(w http.ResponseWriter, r *http.Request, im store.Image) {
	http.NewResponseController(w).SetWriteDeadline(time.Now().Add(imageWriteTime))
	data, err := s.cfg.Images.Read(r.Context(), im.File, maxImageBytes, im.Size)
	h := w.Header()
	if err != nil {
		h.Set("Cache-Control", "no-store")
		h.Set("Content-Type", "text/plain; charset=utf-8")
		h.Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusServiceUnavailable)
		io.WriteString(w, "This image is not available right now.\n")
		return
	}
	h.Set("Content-Type", im.ContentType)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; style-src 'none'; sandbox")
	h.Set("Cache-Control", "private, max-age=31536000, immutable")
	h.Set("Content-Length", strconv.Itoa(len(data)))
	io.Copy(w, bytes.NewReader(data))
}

// imagesAway is the reason given when the image folder cannot take a file.
const imagesAway = "the image folder is not available right now, so nothing was sent; try again later, or send the text without images"

// saveUploads checks the kind of each uploaded file and saves them to the
// image folder. Wrong files come back as problems, naming each. A folder
// error comes back as err (ErrUnavailable when the folder is away); files
// saved before it are discarded.
func (s *Server) saveUploads(r *http.Request, files, names []string) (imgs []store.Image, saved, problems []string, err error) {
	if len(files) == 0 {
		return nil, nil, nil, nil
	}
	kinds := make([]images.Kind, len(files))
	for i, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return nil, nil, nil, err
		}
		k, err := images.Detect(data)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %s", names[i], reason(err)))
		}
		kinds[i] = k
	}
	if len(problems) > 0 {
		return nil, nil, problems, nil
	}
	for i, f := range files {
		data, err := os.ReadFile(f)
		if err == nil {
			var sv images.Saved
			sv, err = s.cfg.Images.Save(r.Context(), data, kinds[i].Ext)
			if err == nil {
				saved = append(saved, sv.Name)
				imgs = append(imgs, store.Image{File: sv.Name, Name: names[i], ContentType: kinds[i].ContentType,
					Size: sv.Size, Width: kinds[i].Width, Height: kinds[i].Height, SHA256: sv.SHA256})
			}
		}
		if err != nil {
			s.cfg.Images.Discard(context.WithoutCancel(r.Context()), saved)
			return nil, nil, nil, err
		}
	}
	return imgs, saved, nil, nil
}

// readMultipart reads a multipart upload with the text in the given field
// and the files in temporary files under a new folder, with the upload
// deadlines and size limit. The caller removes the folder (cleanup).
func (s *Server) readMultipart(w http.ResponseWriter, r *http.Request, field string) (text string, files, names, problems []string, cleanup func(), err error) {
	rc := http.NewResponseController(w)
	rc.SetReadDeadline(time.Now().Add(uploadReadTime))
	rc.SetWriteDeadline(time.Now().Add(uploadWriteTime))
	tmp, err := os.MkdirTemp("", "factory-upload-")
	if err != nil {
		return "", nil, nil, nil, func() {}, err
	}
	cleanup = func() { os.RemoveAll(tmp) }
	r.Body = http.MaxBytesReader(w, r.Body, s.uploadLimit)
	text, files, names, problems = readUpload(r, tmp, field)
	return text, files, names, problems, cleanup, nil
}

func isMultipart(r *http.Request) bool {
	mt, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return mt == "multipart/form-data" && params["boundary"] != ""
}

// handleSendBack sends an epic back with feedback and, optionally, images.
// It takes multipart (feedback, images) or a plain urlencoded form.
func (s *Server) handleSendBack(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "epic")
	if !ok {
		return
	}
	who := store.UserActor(sessionFromContext(r.Context()).UserID)
	var text string
	var files, names []string
	if isMultipart(r) {
		e, err := s.store.Epic(id)
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			serverError(w, err)
			return
		}
		if e.State != store.EpicReview && e.State != store.EpicAccepted {
			s.renderEpic(w, r, id, []string{fmt.Sprintf("epic E%d is %s and cannot become %s", e.Number, e.State, store.EpicApproved)}, http.StatusConflict)
			return
		}
		var problems []string
		var cleanup func()
		text, files, names, problems, cleanup, err = s.readMultipart(w, r, "feedback")
		defer cleanup()
		if err != nil {
			serverError(w, err)
			return
		}
		if len(problems) > 0 {
			s.renderEpicText(w, r, id, problems, http.StatusUnprocessableEntity, text)
			return
		}
	} else {
		text = r.PostFormValue("feedback")
	}
	imgs, saved, problems, err := s.saveUploads(r, files, names)
	if err != nil {
		if errors.Is(err, images.ErrUnavailable) {
			s.renderEpicText(w, r, id, []string{imagesAway}, http.StatusUnprocessableEntity, text)
			return
		}
		serverError(w, err)
		return
	}
	if len(problems) > 0 {
		s.renderEpicText(w, r, id, problems, http.StatusUnprocessableEntity, text)
		return
	}
	err = s.store.SendBackEpicImages(id, text, who, imgs)
	if err != nil && len(saved) > 0 {
		s.cfg.Images.Discard(context.WithoutCancel(r.Context()), saved)
	}
	var verr *store.ValidationError
	var cerr *store.ConflictError
	switch {
	case errors.As(err, &verr):
		s.renderEpicText(w, r, id, verr.Problems, http.StatusUnprocessableEntity, text)
		return
	case errors.As(err, &cerr):
		s.renderEpicText(w, r, id, []string{cerr.Reason}, http.StatusConflict, text)
		return
	case err != nil:
		actionError(w, r, err)
		return
	}
	s.waiters.wakeAll()
	redirect(w, r, fmt.Sprintf("/epics/%d", id))
}
