package rdma

import (
	"errors"
	"net"
	"os"
)

var (
	errWouldBlock    = errors.New("rdma: would block")
	errNotSupported  = errors.New("rdma: not supported on this platform")
)

// ErrNotSupported is returned on non-Linux platforms.
// Exported so callers can test with errors.Is.
var ErrNotSupported = errNotSupported

// C error code constants — mirror rdma.h defines.
const (
	cErrOk        = 0
	cErrWouldBlock = -1
	cErrTimeout   = -2
	cErrClosed    = -3
	cErrResource  = -4
	cErrConnect   = -5
	cErrInvalid   = -6
)

// codeToErr maps a C error code to a Go error.
func codeToErr(code int) error {
	switch code {
	case cErrWouldBlock:
		return errWouldBlock
	case cErrTimeout:
		return os.ErrDeadlineExceeded
	case cErrClosed:
		return net.ErrClosed
	case cErrResource:
		return errors.New("rdma: resource exhausted")
	case cErrConnect:
		return errors.New("rdma: connection failed")
	case cErrInvalid:
		return errors.New("rdma: invalid argument")
	default:
		return errors.New("rdma: unknown error")
	}
}

// OpError wraps an RDMA operation error, implementing net.Error.
type OpError struct {
	Op     string
	Net    string
	Source net.Addr
	Addr   net.Addr
	Err    error
}

func (e *OpError) Error() string {
	s := e.Op
	if e.Net != "" {
		s += " " + e.Net
	}
	if e.Source != nil {
		s += " " + e.Source.String()
	}
	if e.Addr != nil {
		s += "->" + e.Addr.String()
	}
	s += ": " + e.Err.Error()
	return s
}

func (e *OpError) Timeout() bool   { return errors.Is(e.Err, os.ErrDeadlineExceeded) }
func (e *OpError) Temporary() bool { return e.Timeout() }
func (e *OpError) Unwrap() error   { return e.Err }
