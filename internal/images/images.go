// Package images is the only code that touches the image folder (R37). The
// folder can be on a NAS that is away or hangs, so every operation:
//
//   - opens the folder with os.OpenRoot and reads the marker file through that
//     root, then works through the same root, so a mount cannot change between
//     the check and the write;
//   - runs in its own goroutine under a time limit and a small number of slots,
//     so a hanging folder never hangs a page.
//
// Nothing here deletes an image that became part of a message.
package images

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"sync"
	"time"
)

// MarkerName is the file that proves the folder is the right, mounted one.
const MarkerName = ".factory-hub-images"

// ErrUnavailable means the folder is missing, has no marker, hangs, or the
// call ran out of time. Nothing was written.
var ErrUnavailable = errors.New("image folder unavailable")

// ErrBadName is returned for a name that Save did not produce.
var ErrBadName = errors.New("bad image name")

// ErrSizeMismatch is returned by Read when the file's size is not the
// expected one.
var ErrSizeMismatch = errors.New("image size is not as expected")

// ErrTooBig is returned by Read when the file is bigger than the limit.
var ErrTooBig = errors.New("image is bigger than the limit")

const (
	defaultSlots      = 4
	defaultReadLimit  = 10 * time.Second
	defaultWriteLimit = 30 * time.Second
)

var nameRE = regexp.MustCompile(`^[0-9a-f]{32}\.(png|jpg|gif|webp)$`)

// Saved describes a file that Save wrote.
type Saved struct {
	Name   string // relative name inside the folder
	Size   int64
	SHA256 string // hex
}

// Folder is the image folder. A nil *Folder is always unavailable.
type Folder struct {
	dir string

	readLimit  time.Duration
	writeLimit time.Duration
	delay      time.Duration // test hook: slowness inside each operation

	sem chan struct{}

	mu     sync.Mutex
	nextID uint64
	active map[uint64]time.Time // slot holders -> their full time limit
}

// New returns a Folder for a folder set by the human. It never creates the
// folder or the marker and does not touch the disk.
func New(dir string) *Folder {
	return &Folder{
		dir:        dir,
		readLimit:  defaultReadLimit,
		writeLimit: defaultWriteLimit,
		sem:        make(chan struct{}, defaultSlots),
		active:     map[uint64]time.Time{},
	}
}

// NewDefault returns a Folder for the hub's own folder, <dataDir>/images, and
// creates the folder and the marker. If that fails it returns the Folder and
// the error; the Folder then reports unavailable until the problem is gone.
func NewDefault(dataDir string) (*Folder, error) {
	f := New(dataDir + string(os.PathSeparator) + "images")
	if err := os.MkdirAll(f.dir, 0o755); err != nil {
		return f, err
	}
	m := f.dir + string(os.PathSeparator) + MarkerName
	if _, err := os.Stat(m); err != nil {
		if err := os.WriteFile(m, []byte("factory-hub image folder\n"), 0o644); err != nil {
			return f, err
		}
	}
	return f, nil
}

// SetLimits sets the time limit of a read and of a write. Call it before the
// folder is used; it is meant for tests.
func (f *Folder) SetLimits(read, write time.Duration) {
	f.readLimit, f.writeLimit = read, write
}

// Dir returns the folder's path.
func (f *Folder) Dir() string {
	if f == nil {
		return ""
	}
	return f.dir
}

func unavailable(reason string, err error) error {
	if err != nil {
		return fmt.Errorf("%w: %s: %v", ErrUnavailable, reason, err)
	}
	return fmt.Errorf("%w: %s", ErrUnavailable, reason)
}

// openRoot opens the folder and proves the marker is there by reading it.
func (f *Folder) openRoot() (*os.Root, error) {
	root, err := os.OpenRoot(f.dir)
	if err != nil {
		return nil, unavailable("cannot open the folder", err)
	}
	m, err := root.Open(MarkerName)
	if err != nil {
		root.Close()
		return nil, unavailable("the folder has no marker file "+MarkerName+" (is the NAS mounted?)", nil)
	}
	_, err = io.Copy(io.Discard, io.LimitReader(m, 4096))
	m.Close()
	if err != nil {
		root.Close()
		return nil, unavailable("cannot read the marker file", err)
	}
	return root, nil
}

// allStuck reports whether every slot is held by an operation that is past
// its full time limit. The caller holds f.mu.
func (f *Folder) allStuck(now time.Time) bool {
	if len(f.active) < cap(f.sem) {
		return false
	}
	for _, dl := range f.active {
		if !now.After(dl) {
			return false
		}
	}
	return true
}

// run does op under a slot and a time limit that covers waiting and working.
// abandon is called, in the operation's goroutine, if op finished after the
// caller had given up; it gets op's result.
func (f *Folder) run(ctx context.Context, limit time.Duration, op func(*os.Root) (any, error), abandon func(any)) (any, error) {
	if f == nil {
		return nil, unavailable("no image folder is set up", nil)
	}
	f.mu.Lock()
	if f.allStuck(time.Now()) {
		f.mu.Unlock()
		return nil, unavailable("the folder does not answer", nil)
	}
	f.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	select {
	case f.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, unavailable("no answer in time", ctx.Err())
	}
	// Both ready: prefer giving up, so a gone caller never starts the work.
	if ctx.Err() != nil {
		<-f.sem
		return nil, unavailable("no answer in time", ctx.Err())
	}

	f.mu.Lock()
	f.nextID++
	id := f.nextID
	f.active[id] = time.Now().Add(limit)
	f.mu.Unlock()

	type result struct {
		v   any
		err error
	}
	var (
		smu       sync.Mutex
		abandoned bool
		delivered bool
	)
	ch := make(chan result, 1)
	go func() {
		var res result
		defer func() {
			f.mu.Lock()
			delete(f.active, id)
			f.mu.Unlock()
			<-f.sem
		}()
		if f.delay > 0 {
			time.Sleep(f.delay)
		}
		root, err := f.openRoot()
		if err != nil {
			res.err = err
		} else {
			res.v, res.err = op(root)
			root.Close()
		}
		smu.Lock()
		if abandoned {
			smu.Unlock()
			if res.err == nil && abandon != nil {
				abandon(res.v)
			}
			return
		}
		delivered = true
		smu.Unlock()
		ch <- res
	}()

	select {
	case r := <-ch:
		return r.v, r.err
	case <-ctx.Done():
		smu.Lock()
		if delivered {
			smu.Unlock()
			r := <-ch
			return r.v, r.err
		}
		abandoned = true
		smu.Unlock()
		return nil, unavailable("no answer in time", ctx.Err())
	}
}

// Save writes data under a new random name with extension ext (as in
// Kind.Ext). It writes a temporary file, syncs, closes and renames.
func (f *Folder) Save(ctx context.Context, data []byte, ext string) (Saved, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return Saved{}, err
	}
	name := hex.EncodeToString(b[:]) + ext
	if !nameRE.MatchString(name) {
		return Saved{}, ErrBadName
	}
	sum := sha256.Sum256(data)
	saved := Saved{Name: name, Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}
	tmp := ".tmp-" + name
	v, err := f.run(ctx, f.writeLimitOrDefault(), func(root *os.Root) (any, error) {
		w, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return nil, err
		}
		_, err = w.Write(data)
		if err == nil {
			err = w.Sync()
		}
		if cerr := w.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			err = root.Rename(tmp, name)
		}
		if err != nil {
			root.Remove(tmp)
			return nil, err
		}
		return name, nil
	}, func(any) {
		// The caller gave up: remove our own file. Opens the folder again,
		// in this goroutine's own time.
		if root, err := f.openRoot(); err == nil {
			root.Remove(name)
			root.Close()
		}
	})
	if err != nil {
		return Saved{}, err
	}
	_ = v
	return saved, nil
}

func (f *Folder) writeLimitOrDefault() time.Duration {
	if f == nil {
		return defaultWriteLimit
	}
	return f.writeLimit
}

func (f *Folder) readLimitOrDefault() time.Duration {
	if f == nil {
		return defaultReadLimit
	}
	return f.readLimit
}

// Read returns the content of an image. It fails with ErrTooBig if the file is
// over max bytes, and with ErrSizeMismatch if wantSize >= 0 and the size
// differs. A missing file gives an error that wraps fs.ErrNotExist. The slot
// is free again when Read returns, before anything goes to a browser.
func (f *Folder) Read(ctx context.Context, name string, max int64, wantSize int64) ([]byte, error) {
	if !nameRE.MatchString(name) {
		return nil, ErrBadName
	}
	v, err := f.run(ctx, f.readLimitOrDefault(), func(root *os.Root) (any, error) {
		r, err := root.Open(name)
		if err != nil {
			return nil, err
		}
		defer r.Close()
		if st, err := r.Stat(); err == nil && st.Size() > max {
			return nil, ErrTooBig
		}
		data, err := io.ReadAll(io.LimitReader(r, max+1))
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > max {
			return nil, ErrTooBig
		}
		if wantSize >= 0 && int64(len(data)) != wantSize {
			return nil, ErrSizeMismatch
		}
		return data, nil
	}, nil)
	if err != nil {
		return nil, err
	}
	return v.([]byte), nil
}

// Discard removes files of an upload that never became a message. Nothing else
// may call it: no image that belongs to a message is ever deleted (R37).
func (f *Folder) Discard(ctx context.Context, names []string) error {
	_, err := f.run(ctx, f.writeLimitOrDefault(), func(root *os.Root) (any, error) {
		for _, n := range names {
			if nameRE.MatchString(n) {
				root.Remove(n)
			}
		}
		return nil, nil
	}, nil)
	return err
}
