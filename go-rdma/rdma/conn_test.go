//go:build linux

package rdma

import (
	"errors"
	"net"
	"os"
	"testing"
	"time"
)

// --- deadlineState ---

func TestDeadlineExpires(t *testing.T) {
	var d deadlineState
	d.set(time.Now().Add(60 * time.Millisecond))
	select {
	case <-d.expired():
	case <-time.After(300 * time.Millisecond):
		t.Fatal("deadline did not fire within 300ms")
	}
}

func TestDeadlineReset(t *testing.T) {
	var d deadlineState
	d.set(time.Now().Add(50 * time.Millisecond))
	time.Sleep(100 * time.Millisecond) // let it expire
	d.set(time.Now().Add(10 * time.Second))
	select {
	case <-d.expired():
		t.Fatal("reset deadline fired too early")
	case <-time.After(100 * time.Millisecond):
		// pass: did not fire
	}
}

func TestDeadlineZeroRemoves(t *testing.T) {
	var d deadlineState
	d.set(time.Now().Add(50 * time.Millisecond))
	d.set(time.Time{}) // zero = remove
	select {
	case <-d.expired():
		t.Fatal("zero deadline should not fire")
	case <-time.After(150 * time.Millisecond):
		// pass
	}
}

func TestDeadlinePastFiresImmediately(t *testing.T) {
	var d deadlineState
	d.set(time.Now().Add(-1 * time.Second)) // already past
	select {
	case <-d.expired():
		// pass
	case <-time.After(20 * time.Millisecond):
		t.Fatal("past deadline did not fire immediately")
	}
}

func TestDeadlineMultipleExpired(t *testing.T) {
	var d deadlineState
	d.set(time.Now().Add(30 * time.Millisecond))
	ch := d.expired()
	<-ch
	// calling expired again after expiry should return the same closed channel
	ch2 := d.expired()
	select {
	case <-ch2:
	default:
		t.Fatal("expired() after expiry should return closed channel")
	}
}

// --- OpError ---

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
