//go:build linux

package rdma

import (
	"os"
	"testing"
	"time"
)

func TestPollerWakesOnEvent(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	pd := globalPoller.add(int(r.Fd()))
	defer globalPoller.del(int(r.Fd()))

	if _, err := w.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}

	select {
	case <-pd.readReady:
		// pass
	case <-time.After(500 * time.Millisecond):
		t.Fatal("poller did not wake within 500ms")
	}
}

func TestPollerMultipleConns(t *testing.T) {
	const N = 8
	var readers [N]*os.File
	var writers [N]*os.File
	var pds [N]*pollDesc

	for i := 0; i < N; i++ {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		readers[i] = r
		writers[i] = w
		pds[i] = globalPoller.add(int(r.Fd()))
	}
	defer func() {
		for i := 0; i < N; i++ {
			globalPoller.del(int(readers[i].Fd()))
			readers[i].Close()
			writers[i].Close()
		}
	}()

	for i := 0; i < N; i++ {
		writers[i].Write([]byte("x")) //nolint:errcheck
	}

	for i := 0; i < N; i++ {
		select {
		case <-pds[i].readReady:
		case <-time.After(500 * time.Millisecond):
			t.Fatalf("conn %d was not woken", i)
		}
	}
}

func TestPollerDelRemovesEntry(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	pd := globalPoller.add(int(r.Fd()))
	globalPoller.del(int(r.Fd()))

	w.Write([]byte("x")) //nolint:errcheck

	select {
	case <-pd.readReady:
		t.Fatal("deleted fd should not receive notifications")
	case <-time.After(100 * time.Millisecond):
		// pass: no wake after del
	}
}
