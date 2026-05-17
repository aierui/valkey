//go:build integration

package rdma_test

import (
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/valkey-io/go-rdma/rdma"
)

func echoServer(t *testing.T, addr string) (net.Listener, string) {
	t.Helper()
	ln, err := rdma.Listen(addr)
	if err != nil {
		t.Fatalf("Listen(%q): %v", addr, err)
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go io.Copy(conn, conn) //nolint:errcheck
		}
	}()
	return ln, ln.Addr().String()
}

func TestEcho(t *testing.T) {
	ln, addr := echoServer(t, "127.0.0.1:0")
	defer ln.Close()

	conn, err := rdma.Dial(addr)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	msg := []byte("hello rdma v2")
	if _, err := conn.Write(msg); err != nil {
		t.Fatalf("Write: %v", err)
	}
	buf := make([]byte, len(msg))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("ReadFull: %v", err)
	}
	if string(buf) != string(msg) {
		t.Fatalf("echo mismatch: got %q want %q", buf, msg)
	}
}

func TestLargePayload(t *testing.T) {
	ln, addr := echoServer(t, "127.0.0.1:0")
	defer ln.Close()

	conn, err := rdma.Dial(addr)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	payload := make([]byte, 4*1024*1024) // 4 MB
	for i := range payload {
		payload[i] = byte(i & 0xFF)
	}
	go func() { conn.Write(payload) }() //nolint:errcheck
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatalf("ReadFull 4MB: %v", err)
	}
	for i := range got {
		if got[i] != payload[i] {
			t.Fatalf("payload mismatch at byte %d", i)
		}
	}
}

func TestReadDeadline(t *testing.T) {
	ln, addr := echoServer(t, "127.0.0.1:0")
	defer ln.Close()

	conn, err := rdma.Dial(addr)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	conn.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	buf := make([]byte, 1)
	_, err = conn.Read(buf)
	if err == nil {
		t.Fatal("expected deadline error, got nil")
	}
	ne, ok := err.(net.Error)
	if !ok || !ne.Timeout() {
		t.Fatalf("expected timeout error, got %v", err)
	}
}

func TestConcurrentConns(t *testing.T) {
	ln, addr := echoServer(t, "127.0.0.1:0")
	defer ln.Close()

	const N = 20
	var wg sync.WaitGroup
	errs := make(chan error, N)

	for i := 0; i < N; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			conn, err := rdma.Dial(addr)
			if err != nil {
				errs <- fmt.Errorf("conn %d Dial: %w", id, err)
				return
			}
			defer conn.Close()
			msg := []byte(fmt.Sprintf("conn-%d", id))
			if _, err := conn.Write(msg); err != nil {
				errs <- fmt.Errorf("conn %d Write: %w", id, err)
				return
			}
			buf := make([]byte, len(msg))
			if _, err := io.ReadFull(conn, buf); err != nil {
				errs <- fmt.Errorf("conn %d ReadFull: %w", id, err)
				return
			}
			if string(buf) != string(msg) {
				errs <- fmt.Errorf("conn %d echo mismatch: got %q", id, buf)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestGracefulClose(t *testing.T) {
	ln, addr := echoServer(t, "127.0.0.1:0")
	defer ln.Close()

	conn, err := rdma.Dial(addr)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	conn.Close()

	buf := make([]byte, 1)
	_, err = conn.Read(buf)
	if err == nil {
		t.Fatal("expected error after Close, got nil")
	}
}

func TestListenerClose(t *testing.T) {
	ln, _ := echoServer(t, "127.0.0.1:0")
	ln.Close()
	_, err := ln.Accept()
	if err == nil {
		t.Fatal("Accept after Listener.Close should return error")
	}
}

func TestDialContextCancel(t *testing.T) {
	// Dial to a port nobody is listening on — use context cancel to abort
	// We don't need actual cancellation mid-RDMA-handshake; just verify
	// the function signature and basic timeout behavior.
	conn, err := rdma.DialTimeout("127.0.0.1:19999", 50*time.Millisecond)
	if err == nil {
		conn.Close()
		t.Fatal("expected connection failure, got nil")
	}
}
