package rdma

import (
	"errors"
	"net"
	"os"
	"testing"
)

func TestOpErrorFields(t *testing.T) {
	err := &OpError{Op: "read", Net: "rdma", Err: net.ErrClosed}
	if !errors.Is(err, net.ErrClosed) {
		t.Fatal("errors.Is unwrap failed for net.ErrClosed")
	}
	if err.Timeout() {
		t.Fatal("net.ErrClosed should not be Timeout()")
	}
	if err.Op != "read" {
		t.Fatalf("Op = %q, want %q", err.Op, "read")
	}
}

func TestOpErrorTimeout(t *testing.T) {
	err := &OpError{Op: "read", Net: "rdma", Err: os.ErrDeadlineExceeded}
	if !err.Timeout() {
		t.Fatal("ErrDeadlineExceeded should be Timeout()")
	}
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("errors.Is unwrap failed for ErrDeadlineExceeded")
	}
}

func TestOpErrorString(t *testing.T) {
	err := &OpError{Op: "connect", Net: "rdma", Err: errors.New("connection failed")}
	s := err.Error()
	if s == "" {
		t.Fatal("Error() returned empty string")
	}
}
