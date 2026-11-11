package ewap

import "sync"

// workerSet tracks background goroutines so Stop can wait for them without
// racing with goroutines that are still starting. A plain sync.WaitGroup is not
// enough: Add must not run concurrently with Wait when the counter is zero.
type workerSet struct {
	mu     sync.Mutex
	cond   *sync.Cond
	n      int
	closed bool
}

func newWorkerSet() *workerSet {
	w := &workerSet{}
	w.cond = sync.NewCond(&w.mu)
	return w
}

// add registers a worker and reports whether it may start. It returns false
// after closeAndWait has been called, so late event handlers cannot resurrect
// work that Stop is trying to drain.
func (w *workerSet) add() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return false
	}
	w.n++
	return true
}

func (w *workerSet) done() {
	w.mu.Lock()
	w.n--
	if w.n == 0 {
		w.cond.Broadcast()
	}
	w.mu.Unlock()
}

// close refuses new workers. It does not wait, so callers can release their
// lifecycle lock before blocking on wait.
func (w *workerSet) close() {
	w.mu.Lock()
	w.closed = true
	w.cond.Broadcast()
	w.mu.Unlock()
}

// wait blocks until every running worker has called done.
func (w *workerSet) wait() {
	w.mu.Lock()
	for w.n > 0 {
		w.cond.Wait()
	}
	w.mu.Unlock()
}

// reopen allows workers to start again for a new session.
func (w *workerSet) reopen() {
	w.mu.Lock()
	w.closed = false
	w.mu.Unlock()
}
