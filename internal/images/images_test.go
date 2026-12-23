package images

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"
)

func pngBytes(t testing.TB, w, h int) []byte {
	var b bytes.Buffer
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	im.Set(0, 0, color.RGBA{255, 0, 0, 255})
	if err := png.Encode(&b, im); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func webp(form string, w, h int) []byte {
	b := make([]byte, 30)
	copy(b, "RIFF")
	binary.LittleEndian.PutUint32(b[4:], 22)
	copy(b[8:], "WEBP")
	copy(b[12:], form)
	switch form {
	case "VP8 ":
		b[23], b[24], b[25] = 0x9d, 0x01, 0x2a
		binary.LittleEndian.PutUint16(b[26:], uint16(w))
		binary.LittleEndian.PutUint16(b[28:], uint16(h))
	case "VP8L":
		b[20] = 0x2f
		binary.LittleEndian.PutUint32(b[21:], uint32(w-1)|uint32(h-1)<<14)
	case "VP8X":
		b[24], b[25], b[26] = byte(w-1), byte((w-1)>>8), byte((w-1)>>16)
		b[27], b[28], b[29] = byte(h-1), byte((h-1)>>8), byte((h-1)>>16)
	}
	return b
}

func TestDetect(t *testing.T) {
	var jb, gb bytes.Buffer
	im := image.NewRGBA(image.Rect(0, 0, 5, 4))
	jpeg.Encode(&jb, im, nil)
	gif.Encode(&gb, image.NewPaletted(image.Rect(0, 0, 5, 4), color.Palette{color.Black, color.White}), nil)
	ok := map[string]struct {
		data []byte
		name string
		w, h int
	}{
		"png":  {pngBytes(t, 3, 2), "png", 3, 2},
		"jpeg": {jb.Bytes(), "jpeg", 5, 4},
		"gif":  {gb.Bytes(), "gif", 5, 4},
		"vp8":  {webp("VP8 ", 7, 6), "webp", 7, 6},
		"vp8l": {webp("VP8L", 9, 8), "webp", 9, 8},
		"vp8x": {webp("VP8X", 11, 10), "webp", 11, 10},
	}
	for n, c := range ok {
		k, err := Detect(c.data)
		if err != nil || k.Name != c.name || k.Width != c.w || k.Height != c.h || k.ContentType == "" || k.Ext == "" {
			t.Errorf("%s: %+v %v", n, k, err)
		}
	}
	bad := map[string][]byte{
		"text":      []byte("hello world, not a picture"),
		"svg":       []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="1" height="1"/>`),
		"heic":      append([]byte{0, 0, 0, 0x18}, []byte("ftypheic....")...),
		"empty":     nil,
		"badwebp":   append([]byte("RIFF\x16\x00\x00\x00WEBPXXXX"), make([]byte, 20)...),
		"shortwebp": []byte("RIFF\x04\x00\x00\x00WEBP"),
		"vp8 zero":  webp("VP8 ", 0, 5),
	}
	for n, d := range bad {
		if _, err := Detect(d); !errors.Is(err, ErrNotImage) {
			t.Errorf("%s: want ErrNotImage, got %v", n, err)
		}
	}
}

func newMarked(t *testing.T) *Folder {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, MarkerName), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	return New(dir)
}

func TestSaveRead(t *testing.T) {
	f := newMarked(t)
	data := pngBytes(t, 4, 4)
	s, err := f.Save(context.Background(), data, ".png")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if s.Size != int64(len(data)) || s.SHA256 != hex.EncodeToString(sum[:]) || filepath.Ext(s.Name) != ".png" {
		t.Fatalf("%+v", s)
	}
	got, err := f.Read(context.Background(), s.Name, 1<<20, s.Size)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("read: %v", err)
	}
	if _, err := f.Read(context.Background(), s.Name, 1<<20, s.Size+1); !errors.Is(err, ErrSizeMismatch) {
		t.Errorf("size: %v", err)
	}
	if _, err := f.Read(context.Background(), s.Name, 3, -1); !errors.Is(err, ErrTooBig) {
		t.Errorf("big: %v", err)
	}
	if _, err := f.Read(context.Background(), "../etc/passwd", 10, -1); !errors.Is(err, ErrBadName) {
		t.Errorf("name: %v", err)
	}
	if es, _ := os.ReadDir(f.Dir()); len(es) != 2 {
		t.Errorf("leftover files: %v", es)
	}
	if err := f.Discard(context.Background(), []string{s.Name}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Read(context.Background(), s.Name, 1<<20, -1); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("after discard: %v", err)
	}
}

func TestDefaultFolderAfterUpgrade(t *testing.T) {
	data := t.TempDir()
	os.WriteFile(filepath.Join(data, "factory-hub.db"), []byte("db"), 0o644)
	f, err := NewDefault(data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(data, "images", MarkerName)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Save(context.Background(), pngBytes(t, 2, 2), ".png"); err != nil {
		t.Fatal(err)
	}
}

func TestUnmountedFolderThenMounted(t *testing.T) {
	dir := t.TempDir()
	f := New(dir)
	ctx := context.Background()
	if _, err := f.Save(ctx, []byte("x"), ".png"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("save: %v", err)
	}
	if _, err := f.Read(ctx, "00000000000000000000000000000000.png", 10, -1); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("read: %v", err)
	}
	if es, _ := os.ReadDir(dir); len(es) != 0 {
		t.Fatalf("folder not empty: %v", es)
	}
	os.WriteFile(filepath.Join(dir, MarkerName), nil, 0o644)
	if _, err := f.Save(ctx, pngBytes(t, 2, 2), ".png"); err != nil {
		t.Fatalf("after mount: %v", err)
	}
}

func TestMissingFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "gone")
	f := New(dir)
	if _, err := f.Save(context.Background(), []byte("x"), ".png"); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("folder was created")
	}
	var nilF *Folder
	if _, err := nilF.Save(context.Background(), []byte("x"), ".png"); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
}

func TestManyReadsSlowHealthyFolder(t *testing.T) {
	f := newMarked(t)
	data := pngBytes(t, 4, 4)
	s, err := f.Save(context.Background(), data, ".png")
	if err != nil {
		t.Fatal(err)
	}
	f.delay = 30 * time.Millisecond
	var wg sync.WaitGroup
	for i := 0; i < 6*defaultSlots; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := f.Read(context.Background(), s.Name, 1<<20, s.Size)
			if err != nil || !bytes.Equal(got, data) {
				t.Errorf("read: %v", err)
			}
		}()
	}
	wg.Wait()
}

// fifo makes a named pipe: opening it for reading blocks like a dead mount.
func fifo(t *testing.T, path string) (release func()) {
	if err := syscall.Mkfifo(path, 0o644); err != nil {
		t.Skip("no fifo:", err)
	}
	var once sync.Once
	release = func() {
		once.Do(func() {
			// Open for writing and close: lets every blocked reader go.
			for i := 0; i < 50; i++ {
				fd, err := syscall.Open(path, syscall.O_WRONLY|syscall.O_NONBLOCK, 0)
				if err == nil {
					syscall.Close(fd)
				}
				time.Sleep(5 * time.Millisecond)
			}
		})
	}
	t.Cleanup(release)
	return release
}

func within(t *testing.T, max time.Duration, what string, fn func()) {
	t.Helper()
	start := time.Now()
	fn()
	if d := time.Since(start); d > max {
		t.Errorf("%s took %v", what, d)
	}
}

func TestHangingFolder(t *testing.T) {
	dir := t.TempDir()
	release := fifo(t, filepath.Join(dir, MarkerName))
	f := New(dir)
	f.readLimit = 300 * time.Millisecond
	f.writeLimit = 300 * time.Millisecond
	name := "00000000000000000000000000000000.png"
	ctx := context.Background()

	// Fill every slot, plus waiters, all within their limit.
	var wg sync.WaitGroup
	for i := 0; i < defaultSlots+3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			within(t, 800*time.Millisecond, "hanging read", func() {
				if _, err := f.Read(ctx, name, 10, -1); !errors.Is(err, ErrUnavailable) {
					t.Errorf("read: %v", err)
				}
			})
		}()
	}
	wg.Wait()
	// All slots are past their limit: calls fail at once.
	within(t, 50*time.Millisecond, "stuck read", func() {
		if _, err := f.Read(ctx, name, 10, -1); !errors.Is(err, ErrUnavailable) {
			t.Errorf("stuck: %v", err)
		}
	})
	within(t, 50*time.Millisecond, "stuck save", func() {
		if _, err := f.Save(ctx, []byte("x"), ".png"); !errors.Is(err, ErrUnavailable) {
			t.Errorf("stuck: %v", err)
		}
	})
	// The folder answers again.
	release()
	os.Remove(filepath.Join(dir, MarkerName))
	os.WriteFile(filepath.Join(dir, MarkerName), nil, 0o644)
	deadline := time.Now().Add(3 * time.Second)
	for {
		_, err := f.Save(ctx, pngBytes(t, 2, 2), ".png")
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("never recovered: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestHangingImageFile(t *testing.T) {
	f := newMarked(t)
	f.readLimit = 200 * time.Millisecond
	s, err := f.Save(context.Background(), pngBytes(t, 2, 2), ".png")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(f.Dir(), s.Name)
	os.Remove(p)
	fifo(t, p)
	within(t, 600*time.Millisecond, "hanging image", func() {
		if _, err := f.Read(context.Background(), s.Name, 10, -1); !errors.Is(err, ErrUnavailable) {
			t.Errorf("read: %v", err)
		}
	})
}

func TestCancelledWaitingCallNeverRuns(t *testing.T) {
	f := newMarked(t)
	f.delay = 200 * time.Millisecond
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < defaultSlots; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); f.Save(ctx, pngBytes(t, 2, 2), ".png") }()
	}
	time.Sleep(50 * time.Millisecond)
	cctx, cancel := context.WithCancel(ctx)
	go func() { time.Sleep(30 * time.Millisecond); cancel() }()
	within(t, 150*time.Millisecond, "cancelled", func() {
		if _, err := f.Save(cctx, pngBytes(t, 2, 2), ".png"); !errors.Is(err, ErrUnavailable) {
			t.Errorf("err: %v", err)
		}
	})
	wg.Wait()
	time.Sleep(300 * time.Millisecond)
	n := 0
	es, _ := os.ReadDir(f.Dir())
	for _, e := range es {
		if e.Name() != MarkerName {
			n++
		}
	}
	if n != defaultSlots {
		t.Errorf("want %d files, got %d", defaultSlots, n)
	}
}

func TestLateSaveIsCleanedUp(t *testing.T) {
	f := newMarked(t)
	f.writeLimit = 50 * time.Millisecond
	f.delay = 150 * time.Millisecond
	if _, err := f.Save(context.Background(), pngBytes(t, 2, 2), ".png"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err: %v", err)
	}
	time.Sleep(500 * time.Millisecond)
	es, _ := os.ReadDir(f.Dir())
	if len(es) != 1 || es[0].Name() != MarkerName {
		t.Errorf("leftovers: %v", es)
	}
}
