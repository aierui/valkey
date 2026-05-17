package rdma

import (
	"sync"
	"time"
)

// deadlineState manages a per-direction deadline channel.
// Each call to set() rebuilds the channel so that goroutines parked on the
// old channel keep waiting safely while new ones see the updated deadline.
type deadlineState struct {
	mu    sync.Mutex
	timer *time.Timer
	ch    chan struct{}
}

func (d *deadlineState) set(t time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.timer != nil {
		d.timer.Stop()
		d.timer = nil
	}
	d.ch = make(chan struct{})
	if t.IsZero() {
		return
	}
	dur := time.Until(t)
	if dur <= 0 {
		close(d.ch)
		return
	}
	ch := d.ch
	d.timer = time.AfterFunc(dur, func() {
		d.mu.Lock()
		same := d.ch == ch
		d.mu.Unlock()
		if same {
			close(ch)
		}
	})
}

func (d *deadlineState) expired() <-chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ch == nil {
		d.ch = make(chan struct{})
	}
	return d.ch
}
