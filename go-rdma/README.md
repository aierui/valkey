# go-rdma

A production-oriented Go library that exposes RDMA networking as standard `net.Conn` / `net.Listener` interfaces, making it a near-zero-change drop-in for TCP.

**Module**: `github.com/aierui/go-rdma`  
**Requires**: Go 1.21+, Linux (kernel ≥ 4.14), libibverbs + librdmacm

---

## Contents

- [Overview](#overview)
- [Architecture](#architecture)
- [Protocol Design](#protocol-design)
- [Prerequisites](#prerequisites)
- [Build](#build)
- [Usage](#usage)
- [API Reference](#api-reference)
- [Testing](#testing)
- [Benchmark](#benchmark)
- [Known Limitations](#known-limitations)
- [Directory Structure](#directory-structure)

---

## Overview

RDMA (Remote Direct Memory Access) lets a NIC DMA data directly from one host's memory to another's, bypassing the OS kernel on the data path. This eliminates system calls, context switches, and kernel buffer copies — the same advantages that make kernel-bypass networking attractive in HPC and storage systems.

This library wraps the Linux `libibverbs` + `librdmacm` userspace RDMA stack in a Go-idiomatic API. The state machine lives entirely in C (`rdma.c`); Go handles fd integration, goroutine scheduling, and deadline propagation.

Key properties:

- **Drop-in for `net.Conn`/`net.Listener`** — swap `net.Dial` for `rdma.Dial`, nothing else changes.
- **Deadline support** — `SetDeadline`, `SetReadDeadline`, `SetWriteDeadline` are fully functional (not no-ops).
- **Single epoll goroutine** — one `epoll_wait` loop serves all connections; goroutines park on Go channels, not OS threads.
- **Kernel bypass on data path** — after connection setup, data moves with `IBV_WR_RDMA_WRITE_WITH_IMM` verbs, no syscalls per message.
- **macOS compile-safe** — builds cleanly on macOS; all public functions return `ErrNotSupported`.

---

## Architecture

```
┌──────────────────────────────────────────────────────┐
│                  Go Application                      │
│             net.Conn / net.Listener                  │
├──────────────────────────────────────────────────────┤
│   rdma.Dial  rdma.DialContext  rdma.Listen           │  Public API (dial.go)
├──────────────────────────────────────────────────────┤
│   Conn (conn.go)          Listener (listener.go)     │
│   ┌────────────────┐      ┌──────────────────┐       │
│   │ deadlineState  │      │ Accept() loop     │       │
│   │ Read / Write   │      │ cm_fd in poller   │       │
│   └───────┬────────┘      └────────┬─────────┘       │
│           │                        │                  │
│   ┌───────▼────────────────────────▼─────────┐       │
│   │          globalPoller (poller.go)         │       │  One goroutine
│   │    epoll_wait over all comp_fds           │       │  Linux-only
│   │    notify() → pd.readReady channel        │       │
│   └──────────────────────────────────────────┘       │
├──────────────────────────────────────────────────────┤
│   rdma_linux.go — CGO bindings (nonblocking)         │  Go ↔ C boundary
├──────────────────────────────────────────────────────┤
│   rdma.c — RDMA state machine                        │  C layer
│   ┌──────────────┐  ┌─────────────┐  ┌───────────┐  │
│   │ rdma_poll()  │  │ rdma_write()│  │ rdma_read()│  │
│   │ drain CQ     │  │ post send WR│  │ copy rx buf│  │
│   └──────────────┘  └─────────────┘  └───────────┘  │
├──────────────────────────────────────────────────────┤
│   libibverbs (ibv_*)    librdmacm (rdma_*)           │
└──────────────────────────────────────────────────────┘
```

### Layer responsibilities

| Layer | File(s) | Responsibility |
|-------|---------|----------------|
| Public API | `dial.go` | Parse `host:port`, allocate contexts, expose `net.Conn`/`net.Listener` |
| Conn | `conn.go`, `deadline.go` | Read/Write loops with `select`, deadline management |
| Listener | `listener.go` | Accept loop, cm_fd event dispatch |
| Poller | `poller.go` | Single `epoll_wait` goroutine, `readReady` channel dispatch |
| CGO bindings | `rdma_linux.go` | Thin nonblocking wrappers around C functions |
| C state machine | `rdma.c` | QP/CQ/PD lifecycle, buffer management, send/recv WR posting |
| Stubs | `rdma_darwin.go`, `cgo_others.go` | macOS / non-Linux no-ops |

---

## Protocol Design

### Connection setup

Both sides allocate a 1 MB mmap'd RX buffer and register it with the NIC (`ibv_reg_mr`). After the RDMA CM handshake establishes a Queue Pair, each side sends a `RegisterXferMemory` control frame (32 bytes, SEND verb) advertising its RX buffer address, rkey, and length to the peer. Only after this exchange can data flow.

```
Client                              Server
  │── rdma_resolve_addr ──────────────│
  │── rdma_resolve_route ─────────────│
  │── rdma_connect ──────────────────►│
  │◄── ESTABLISHED ──────────────────│
  │◄── RegisterXferMemory (rkey) ────│  server → client
  │── RegisterXferMemory (rkey) ────►│  client → server
  │  [data path open]                │
```

### Data path

Write operations use `IBV_WR_RDMA_WRITE_WITH_IMM`:

- The sender DMA-writes directly into the peer's registered RX buffer (no peer CPU involvement).
- `imm_data` encodes the byte count so the receiver knows how much was written.
- The receiver's CQ gets an `IBV_WC_RECV_RDMA_WITH_IMM` completion; `rdma_poll()` advances `rx.offset`.

### Flow control and buffer recycling

Each connection has one 1 MB TX buffer (local) and one 1 MB RX buffer (remote, accessed via RDMA write). When `rx.pos` reaches `rx.length` (buffer fully drained), the receiver resets both offsets and re-sends `RegisterXferMemory`, signaling the sender to reset `tx.offset` to 0.

```
  tx.offset ──► [  written  |  available  ]  (sender's view of remote RX)
  rx.pos    ──► [  consumed |  unread     ]  (receiver's view of own RX)
```

### Control frame format

```c
typedef struct {        // 32 bytes, packed, network byte order
    uint16_t opcode;    // CmdGetServerFeature=0, CmdSetClientFeature=1,
                        // CmdKeepalive=2, CmdRegisterXferMemory=3
    uint16_t flags;
    uint64_t addr;      // RX buffer virtual address
    uint32_t rkey;      // MR rkey
    uint32_t length;    // RX buffer size
    uint32_t offset;    // current write offset (used in RegisterXferMemory)
    uint8_t  pad[10];
} rdma_cmd_t;
```

---

## Prerequisites

### Linux (required for RDMA)

```bash
# Debian / Ubuntu
sudo apt-get install libibverbs-dev librdmacm-dev

# RHEL / CentOS / Fedora
sudo yum install libibverbs-devel rdma-core-devel

# Arch Linux
sudo pacman -S rdma-core
```

Additionally, set `RLIMIT_MEMLOCK` to `unlimited` — the default (64 KB) is too small for even a single connection (~2 MB pinned memory per connection):

```bash
# /etc/security/limits.conf (or equivalent)
*  soft  memlock  unlimited
*  hard  memlock  unlimited

# Verify
ulimit -l        # should show: unlimited
```

### macOS

No RDMA libraries needed. The package compiles cleanly; all functions return `rdma.ErrNotSupported` at runtime.

```bash
go build ./...   # works as-is on macOS
```

---

## Build

```bash
git clone https://github.com/aierui/go-rdma
cd go-rdma

# Compile everything (CGO_ENABLED=1 is the default)
go build ./...

# Or use the Makefile
make build
make vet
```

CGO must be enabled (it is by default). Cross-compilation to a Linux target from macOS is not currently supported because librdmacm is required at link time.

---

## Usage

### Server

```go
package main

import (
    "io"
    "log"

    "github.com/aierui/go-rdma/rdma"
)

func main() {
    ln, err := rdma.Listen("0.0.0.0:6379")
    if err != nil {
        log.Fatal(err)
    }
    defer ln.Close()

    for {
        conn, err := ln.Accept()
        if err != nil {
            log.Println("accept:", err)
            return
        }
        go io.Copy(conn, conn) // echo server
    }
}
```

### Client

```go
package main

import (
    "fmt"
    "log"
    "time"

    "github.com/aierui/go-rdma/rdma"
)

func main() {
    conn, err := rdma.Dial("192.168.1.1:6379")
    if err != nil {
        log.Fatal(err)
    }
    defer conn.Close()

    conn.SetDeadline(time.Now().Add(5 * time.Second))

    if _, err := conn.Write([]byte("hello")); err != nil {
        log.Fatal(err)
    }

    buf := make([]byte, 5)
    n, err := conn.Read(buf)
    if err != nil {
        log.Fatal(err)
    }
    fmt.Printf("received: %s\n", buf[:n])
}
```

### Dial with context

```go
ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
defer cancel()

conn, err := rdma.DialContext(ctx, "192.168.1.1:6379")
```

### Replacing TCP in existing code

```go
// Before
ln, err := net.Listen("tcp", addr)
conn, err := net.Dial("tcp", addr)

// After — everything else (Read/Write/Close/deadlines) stays the same
ln, err := rdma.Listen(addr)
conn, err := rdma.Dial(addr)
```

---

## API Reference

All functions are in package `rdma`.

### Dialing

```go
// Dial connects to an RDMA server. Default timeout: 5 seconds.
func Dial(addr string) (net.Conn, error)

// DialTimeout connects with an explicit timeout.
func DialTimeout(addr string, timeout time.Duration) (net.Conn, error)

// DialContext connects with context cancellation support.
// The C-level connection handshake runs in a goroutine; the context
// can cancel the Go-side wait but the CGO thread finishes on its own.
func DialContext(ctx context.Context, addr string) (net.Conn, error)
```

### Listening

```go
// Listen creates an RDMA listener. addr format: "host:port".
func Listen(addr string) (net.Listener, error)
```

### Conn methods (implements net.Conn)

```go
Read(b []byte) (n int, err error)
Write(b []byte) (n int, err error)
Close() error
LocalAddr() net.Addr
RemoteAddr() net.Addr

// All three deadlines are fully functional (not no-ops).
SetDeadline(t time.Time) error
SetReadDeadline(t time.Time) error
SetWriteDeadline(t time.Time) error
```

### Error handling

```go
// Check for timeout (deadline exceeded):
if ne, ok := err.(net.Error); ok && ne.Timeout() { ... }

// Check for closed connection:
if errors.Is(err, net.ErrClosed) { ... }

// Non-Linux platform:
if errors.Is(err, rdma.ErrNotSupported) { ... }
```

---

## Testing

### macOS — platform-independent unit tests

These run anywhere without any RDMA hardware or Linux kernel:

```bash
go test -v ./rdma/
# or
make test
```

Covers: `deadlineState` (set / reset / zero / past / concurrent), `OpError` (fields, timeout, string).

### Linux — full unit tests (no RDMA hardware needed)

`poller_test.go` uses `os.Pipe()` pairs to drive `epoll_wait` events without actual RDMA, so it runs on any Linux machine:

```bash
go test -v -timeout 60s ./rdma/
```

Covers additionally: `TestPollerWakesOnEvent`, `TestPollerMultipleConns`, `TestPollerDelRemovesEntry`.

### Linux — integration tests (SoftRoCE, no physical NIC needed)

SoftRoCE (`rdma_rxe`) is a kernel module that emulates an RDMA NIC over a standard Ethernet interface. Any Linux machine with a recent kernel (4.15+) can use it.

```bash
# One-time setup (requires root)
sudo bash scripts/setup_rxe.sh        # auto-detects default interface
# or explicitly:
sudo bash scripts/setup_rxe.sh eth0

# Verify SoftRoCE is active
rdma link show
# Expected: link rxe0/1 state ACTIVE ...

# Run integration tests
go test -v -tags integration -timeout 120s ./rdma/
```

Integration test coverage:

| Test | What it checks |
|------|----------------|
| `TestEcho` | Basic send/receive round-trip |
| `TestLargePayload` | 4 MB transfer (crosses buffer boundary) |
| `TestReadDeadline` | Deadline fires on blocked Read |
| `TestConcurrentConns` | 20 simultaneous connections |
| `TestGracefulClose` | Read returns error after Close |
| `TestListenerClose` | Accept returns error after Listener.Close |
| `TestDialContextCancel` | DialTimeout returns on unreachable server |

### macOS — integration tests via Lima VM

Docker Desktop on macOS cannot load kernel modules, so `rdma_rxe` is not available in containers. Use a Lima VM instead, which runs a full Ubuntu kernel:

```bash
brew install lima
limactl start scripts/lima_rdma.yaml   # creates Ubuntu 22.04 VM, installs Go + RDMA libs
# then inside the VM:
make lima-test
```

`lima_rdma.yaml` auto-loads `rdma_rxe` and attaches it to the default network interface at VM boot. Your macOS home directory is mounted read-write inside the VM, so edits are visible immediately.

---

## Benchmark

The `cmd/` directory contains a paired echo server and benchmark client that support both RDMA and TCP mode, making it straightforward to compare the two on the same machine.

### Build

```bash
go build -o server ./cmd/server
go build -o client ./cmd/client
```

### Run

```bash
# Terminal 1 — RDMA server
./server --mode rdma --port 6379

# Terminal 2 — RDMA client
./client --mode rdma --addr 127.0.0.1 --port 6379 \
    --conns 10 --size 4096 --duration 30 --pipeline 1
```

```bash
# TCP baseline (same payload, same machine)
./server --mode tcp --port 6380 &
./client --mode tcp --addr 127.0.0.1 --port 6380 \
    --conns 10 --size 4096 --duration 30 --pipeline 1
```

### Client flags

| Flag | Default | Description |
|------|---------|-------------|
| `--mode` | `tcp` | `tcp` or `rdma` |
| `--addr` | `127.0.0.1` | Server IP |
| `--port` | `6379` | Server port |
| `--conns` | `1` | Parallel connections |
| `--size` | `64` | Message size in bytes |
| `--duration` | `10` | Test duration in seconds |
| `--pipeline` | `1` | Outstanding requests per connection |
| `--interval` | `1` | Stats print interval in seconds |

### Example output

```
=== Benchmark Client ===
Mode: rdma
Server: 127.0.0.1:6379
Connections: 10
Message size: 4096 bytes
Pipeline depth: 1
Duration: 30 seconds

Time(s)    Conns      IOPS         Throughput   Avg Lat(us)     Total Ops    Errors
-----------------------------------------------------------------------
1.0        10         185432       724.34 MB    53.92           185432       0
2.0        10         187601       732.82 MB    53.30           373033       0
...

=== Final Results ===
Duration: 30.01 seconds
Total operations: 5612847
Total bytes: 21924.40 MB
IOPS: 187022.49 ops/sec
Throughput: 730.55 MB/s
Avg latency: 53.47 us
```

---

## Known Limitations

The following issues are tracked and will be addressed in future iterations.

### P0 — Data correctness / deadlock

| # | Issue | Impact |
|---|-------|--------|
| 1 | **`Write()` can deadlock when TX buffer is full** | `rdma_write()` returns `WOULDBLOCK` once 1 MB of data is in-flight and the remote has not yet recycled its RX buffer. `Write()` parks on `pd.writeReady`, which is never signalled. Result: `Write()` blocks indefinitely until deadline or `Close()`. Fix: return a TX_READY flag from `rdma_poll()` and signal `pd.writeReady` when `CmdRegisterXferMemory` is processed. |
| 2 | **C layer has no locking on shared fields** | `rdma_poll()` writes `rx.offset` / `remote_addr` / `tx.offset`; `rdma_read()` and `rdma_write()` read them concurrently. Multiple goroutines on the same `Conn` trigger a data race. Fix: add a mutex around all CGO calls, or add a spinlock to `rdma_ctx_t`. |

### P1 — Multi-client correctness

| # | Issue | Impact |
|---|-------|--------|
| 3 | **Accept() is head-of-line blocked** | `rdma_ctx_accept()` waits synchronously for `RDMA_CM_EVENT_ESTABLISHED` on each new connection before returning. Concurrent connection attempts are serialised. Fix: move the ESTABLISHED wait to a separate goroutine. |
| 4 | **Edge-triggered epoll drops concurrent connect requests** | The listener's `cm_fd` is registered with `EPOLLET`. When N clients connect simultaneously, only one epoll event fires; the remaining N-1 connections are lost until the next new connection. Fix: use level-triggered epoll (`EPOLLIN` without `EPOLLET`) for listener fds. |
| 5 | **Accept failure is silently discarded** | `rdma_ctx_accept()` returns `NULL` on error with no error code. `cAccept()` maps this to `(nil, nil)`, so `Listener.Accept()` retries silently and the failed connection is invisible to the caller. |

### P2 — Robustness

| # | Issue |
|---|-------|
| 6 | **No keepalive / remote-crash detection** — `rdma_is_connected()` only checks local state; a remote crash is not detected until the next `ibv_post_send` fails. |
| 7 | **Buffer size is hardcoded at 1 MB** — no API to tune per-connection buffer size. |
| 8 | **`DialContext` goroutine outlives context cancellation** — when the context is cancelled, the CGO thread running `cConnect()` continues until the C-level timeout (≤ 5 s). |
| 9 | **`poller.run()` exits silently** — a non-`EINTR` error from `epoll_wait` terminates the goroutine with no log or restart, causing all connections to stop receiving events. |

### P3 — Deployment requirements

- **`ulimit -l unlimited`** must be set before running. The default (64 KB) is insufficient for even one connection.
- **Linux-only** — macOS, Windows, and non-Linux BSDs are not supported at runtime.

---

## Directory Structure

```
go-rdma/
├── rdma/
│   ├── rdma.h                # C API: types, error codes, function declarations
│   ├── rdma.c                # RDMA state machine (Linux only, #ifdef __linux__)
│   ├── rdma_linux.go         # CGO bindings (//go:build linux)
│   ├── rdma_darwin.go        # Non-Linux stubs returning ErrNotSupported
│   ├── cgo_others.go         # Empty CGO import so rdma.c compiles on non-Linux
│   ├── deadline.go           # deadlineState: per-direction deadline channel (all platforms)
│   ├── errors.go             # OpError, ErrNotSupported, C error code mapping (all platforms)
│   ├── poller.go             # globalPoller: single epoll_wait goroutine (Linux)
│   ├── conn.go               # Conn type: Read/Write/Close/SetDeadline (Linux)
│   ├── listener.go           # Listener type: Accept/Close (Linux)
│   ├── dial.go               # Dial/DialTimeout/DialContext/Listen (Linux)
│   ├── doc.go                # Package doc comment
│   ├── deadline_test.go      # deadlineState unit tests (all platforms)
│   ├── errors_test.go        # OpError unit tests (all platforms)
│   ├── poller_test.go        # globalPoller unit tests using os.Pipe (Linux)
│   ├── conn_test.go          # (Linux build tag placeholder)
│   ├── integration_test.go   # End-to-end tests (build tag: integration, Linux+SoftRoCE)
│   └── Makefile              # C-only static library build
├── cmd/
│   ├── server/main.go        # Echo benchmark server (--mode tcp|rdma)
│   └── client/main.go        # Benchmark client with IOPS/throughput/latency stats
├── scripts/
│   ├── setup_rxe.sh          # Load rdma_rxe and bind to network interface
│   └── lima_rdma.yaml        # Lima VM config for macOS integration testing
├── Makefile                  # build / vet / test / lima-start / lima-test
└── go.mod                    # module github.com/aierui/go-rdma, go 1.21
```
