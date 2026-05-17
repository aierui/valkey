//go:build linux

package rdma

import (
	"context"
	"net"
	"time"
)

// Listen creates an RDMA listener on addr (host:port format).
func Listen(addr string) (net.Listener, error) {
	host, port, err := splitHostPort(addr)
	if err != nil {
		return nil, &OpError{Op: "listen", Net: "rdma", Err: err}
	}
	ctx := cCtxNew()
	if ctx == nil {
		return nil, &OpError{Op: "listen", Net: "rdma", Err: codeToErr(cErrResource)}
	}
	if err := cListen(ctx, host, port); err != nil {
		cCtxFree(ctx)
		return nil, &OpError{Op: "listen", Net: "rdma", Err: err}
	}
	cmFd := cCmFd(ctx)
	return &Listener{
		ctx:  ctx,
		cmFd: cmFd,
		pd:   globalPoller.add(cmFd),
		addr: &net.TCPAddr{IP: net.ParseIP(host), Port: port},
		done: make(chan struct{}),
	}, nil
}

// Dial connects to an RDMA server at addr (host:port).
func Dial(addr string) (net.Conn, error) {
	return DialTimeout(addr, 5*time.Second)
}

// DialTimeout connects with a timeout.
func DialTimeout(addr string, timeout time.Duration) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return DialContext(ctx, addr)
}

// DialContext connects with context support.
func DialContext(ctx context.Context, addr string) (net.Conn, error) {
	host, port, err := splitHostPort(addr)
	if err != nil {
		return nil, &OpError{Op: "dial", Net: "rdma", Err: err}
	}

	timeoutMs := 5000
	if dl, ok := ctx.Deadline(); ok {
		ms := int(time.Until(dl).Milliseconds())
		if ms <= 0 {
			return nil, &OpError{Op: "dial", Net: "rdma", Err: context.DeadlineExceeded}
		}
		timeoutMs = ms
	}

	rctx := cCtxNew()
	if rctx == nil {
		return nil, &OpError{Op: "dial", Net: "rdma", Err: codeToErr(cErrResource)}
	}

	type result struct {
		conn net.Conn
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		if err := cConnect(rctx, host, port, timeoutMs); err != nil {
			cCtxFree(rctx)
			ch <- result{nil, &OpError{Op: "dial", Net: "rdma", Err: err}}
			return
		}
		ch <- result{newConn(rctx), nil}
	}()

	select {
	case r := <-ch:
		return r.conn, r.err
	case <-ctx.Done():
		return nil, &OpError{Op: "dial", Net: "rdma", Err: ctx.Err()}
	}
}

func splitHostPort(addr string) (string, int, error) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return "", 0, err
	}
	port, err := net.LookupPort("tcp", portStr)
	if err != nil {
		return "", 0, err
	}
	return host, port, nil
}
