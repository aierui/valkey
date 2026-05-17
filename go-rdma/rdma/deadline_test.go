package rdma

import (
	"testing"
	"time"
)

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
	time.Sleep(100 * time.Millisecond)
	d.set(time.Now().Add(10 * time.Second))
	select {
	case <-d.expired():
		t.Fatal("reset deadline fired too early")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestDeadlineZeroRemoves(t *testing.T) {
	var d deadlineState
	d.set(time.Now().Add(50 * time.Millisecond))
	d.set(time.Time{})
	select {
	case <-d.expired():
		t.Fatal("zero deadline should not fire")
	case <-time.After(150 * time.Millisecond):
	}
}

func TestDeadlinePastFiresImmediately(t *testing.T) {
	var d deadlineState
	d.set(time.Now().Add(-1 * time.Second))
	select {
	case <-d.expired():
	case <-time.After(20 * time.Millisecond):
		t.Fatal("past deadline did not fire immediately")
	}
}

func TestDeadlineMultipleExpired(t *testing.T) {
	var d deadlineState
	d.set(time.Now().Add(30 * time.Millisecond))
	ch := d.expired()
	<-ch
	ch2 := d.expired()
	select {
	case <-ch2:
	default:
		t.Fatal("expired() after expiry should return closed channel")
	}
}
