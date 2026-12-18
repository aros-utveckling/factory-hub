package web

import "sync"

// waiters lets a waiting claim sleep until something may have given its
// worker work. It lives in memory: after a restart a waiting worker simply
// claims again.
type waiters struct {
	mu sync.Mutex
	m  map[int64]chan struct{}
}

func newWaiters() *waiters { return &waiters{m: map[int64]chan struct{}{}} }

// channel returns a channel that is closed at the worker's next wake-up.
func (w *waiters) channel(workerID int64) <-chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	ch, ok := w.m[workerID]
	if !ok {
		ch = make(chan struct{})
		w.m[workerID] = ch
	}
	return ch
}

// wakeAll wakes every waiting claim, after a change that may give any
// worker new work.
func (w *waiters) wakeAll() {
	w.mu.Lock()
	defer w.mu.Unlock()
	for id, ch := range w.m {
		close(ch)
		delete(w.m, id)
	}
}

// wake wakes every claim the worker has waiting.
func (w *waiters) wake(workerID int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if ch, ok := w.m[workerID]; ok {
		close(ch)
		delete(w.m, workerID)
	}
}
