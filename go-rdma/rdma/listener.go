//go:build linux

package rdma

import (
	"net"
	"sync"
	"unsafe"
)

// Listener implements net.Listener over RDMA.
type Listener struct {
	ctx       unsafe.Pointer
	cmFd      int
	pd        *pollDesc
	addr      net.Addr
	done      chan struct{}
	closeOnce sync.Once
}

func (ln *Listener) Accept() (net.Conn, error) {
	for {
		newCtx, err := cAccept(ln.ctx)
		if err != nil {
			return nil, &OpError{Op: "accept", Net: "rdma", Addr: ln.addr, Err: err}
		}
		if newCtx != nil {
			return newConn(newCtx), nil
		}
		select {
		case <-ln.pd.readReady:
		case <-ln.done:
			return nil, &OpError{Op: "accept", Net: "rdma", Addr: ln.addr, Err: net.ErrClosed}
		}
	}
}

func (ln *Listener) Close() error {
	ln.closeOnce.Do(func() {
		close(ln.done)
		globalPoller.del(ln.cmFd)
		cCtxFree(ln.ctx)
		ln.ctx = nil
	})
	return nil
}

func (ln *Listener) Addr() net.Addr { return ln.addr }
