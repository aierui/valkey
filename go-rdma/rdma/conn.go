//go:build linux

package rdma

import (
	"net"
	"os"
	"sync"
	"time"
	"unsafe"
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

// Conn implements net.Conn over RDMA.
type Conn struct {
	ctx    unsafe.Pointer
	compFd int
	pd     *pollDesc

	readDL  deadlineState
	writeDL deadlineState

	closeOnce sync.Once
	done      chan struct{}

	localAddr  net.Addr
	remoteAddr net.Addr
}

func newConn(ctx unsafe.Pointer) *Conn {
	compFd := cCompFd(ctx)
	return &Conn{
		ctx:        ctx,
		compFd:     compFd,
		pd:         globalPoller.add(compFd),
		done:       make(chan struct{}),
		localAddr:  cLocalAddr(ctx),
		remoteAddr: cRemoteAddr(ctx),
	}
}

func (c *Conn) Read(b []byte) (int, error) {
	for {
		n, err := cRead(c.ctx, b)
		if n > 0 {
			return n, nil
		}
		if err != nil && err != errWouldBlock {
			return 0, c.wrapErr("read", err)
		}
		select {
		case <-c.pd.readReady:
			cPoll(c.ctx)
		case <-c.readDL.expired():
			return 0, c.wrapErr("read", os.ErrDeadlineExceeded)
		case <-c.done:
			return 0, c.wrapErr("read", net.ErrClosed)
		}
	}
}

func (c *Conn) Write(b []byte) (int, error) {
	written := 0
	for written < len(b) {
		n, err := cWrite(c.ctx, b[written:])
		if n > 0 {
			written += n
			continue
		}
		if err != nil && err != errWouldBlock {
			return written, c.wrapErr("write", err)
		}
		select {
		case <-c.pd.writeReady:
		case <-c.writeDL.expired():
			return written, c.wrapErr("write", os.ErrDeadlineExceeded)
		case <-c.done:
			return written, c.wrapErr("write", net.ErrClosed)
		}
	}
	return written, nil
}

func (c *Conn) Close() error {
	c.closeOnce.Do(func() {
		close(c.done)
		globalPoller.del(c.compFd)
		cDisconnect(c.ctx)
		cCtxFree(c.ctx)
		c.ctx = nil
	})
	return nil
}

func (c *Conn) SetDeadline(t time.Time) error {
	c.readDL.set(t)
	c.writeDL.set(t)
	return nil
}

func (c *Conn) SetReadDeadline(t time.Time) error  { c.readDL.set(t); return nil }
func (c *Conn) SetWriteDeadline(t time.Time) error { c.writeDL.set(t); return nil }

func (c *Conn) LocalAddr() net.Addr  { return c.localAddr }
func (c *Conn) RemoteAddr() net.Addr { return c.remoteAddr }

func (c *Conn) wrapErr(op string, err error) error {
	return &OpError{Op: op, Net: "rdma", Source: c.localAddr, Addr: c.remoteAddr, Err: err}
}
