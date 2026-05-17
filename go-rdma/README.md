# go-rdma

Go RDMA library — `net.Conn` / `net.Listener` over RDMA. Drop-in replacement for TCP.

Module: `github.com/valkey-io/go-rdma`

## Architecture

```
┌─────────────────────────────────────────────┐
│           Go Application                   │
│  net.Conn / net.Listener                   │
├─────────────────────────────────────────────┤
│  rdma.Dial / rdma.Listen / rdma.Conn       │  Go public API
├─────────────────────────────────────────────┤
│  globalPoller (one goroutine, epoll_wait)  │  comp_fd demultiplexer
├─────────────────────────────────────────────┤
│  rdma_linux.go (CGO bindings, nonblocking) │  Go↔C boundary
├─────────────────────────────────────────────┤
│  rdma.c (C RDMA state machine)             │  RDMA Write-with-IMM data path
├─────────────────────────────────────────────┤
│  libibverbs + librdmacm                     │
└─────────────────────────────────────────────┘
```

## Prerequisites (Linux)

```bash
# Debian/Ubuntu
apt-get install libibverbs-dev librdmacm-dev

# RHEL/CentOS
yum install libibverbs-devel rdma-core-devel
```

macOS: stubs return `ErrNotSupported` — useful for compile-time checks only.

## Build

```bash
# CGO must be enabled
CGO_ENABLED=1 go build ./...
```

## Usage

```go
import "github.com/valkey-io/go-rdma/rdma"

// Server
ln, err := rdma.Listen("0.0.0.0:6379")
for {
    conn, err := ln.Accept()
    go handleConn(conn)
}

// Client
conn, err := rdma.Dial("192.168.1.1:6379")
conn.SetDeadline(time.Now().Add(5 * time.Second))
conn.Write([]byte("hello"))

// With context
conn, err := rdma.DialContext(ctx, "192.168.1.1:6379")
```

## Tests

```bash
# Unit tests (no RDMA hardware required)
go test ./rdma/...

# Integration tests (requires SoftRoCE — Linux only)
sudo bash scripts/setup_rxe.sh
go test -v -tags integration -timeout 60s ./rdma/...
```

## Benchmark

```bash
CGO_ENABLED=1 go build -o server ./cmd/server
CGO_ENABLED=1 go build -o client ./cmd/client

# RDMA mode
./server --mode rdma --port 6379 &
./client --mode rdma --addr 127.0.0.1 --port 6379 \
    --conns 10 --size 4096 --duration 30

# TCP mode (baseline)
./server --mode tcp --port 6380 &
./client --mode tcp --addr 127.0.0.1 --port 6380 \
    --conns 10 --size 4096 --duration 30
```

## Key Design Decisions

- **Thick C layer**: RDMA state machine lives in `rdma.c`. Go only does fd integration.
- **globalPoller**: One goroutine runs `epoll_wait` over all `comp_channel_fd`s. Goroutines park on channels, not OS threads.
- **True deadlines**: `SetDeadline`/`SetReadDeadline`/`SetWriteDeadline` use `time.AfterFunc` + channel rebuild — fully functional.
- **Data path**: RDMA Write with IMM (`IBV_WR_RDMA_WRITE_WITH_IMM`). `imm_data` encodes byte count. No kernel involvement after connection setup.

## Directory Structure

```
go-rdma/
├── rdma/
│   ├── rdma.h               # C API declarations
│   ├── rdma.c               # C RDMA state machine
│   ├── rdma_linux.go        # CGO bindings (Linux only)
│   ├── rdma_darwin.go       # Non-Linux stub
│   ├── cgo_others.go        # Empty CGO import for non-Linux builds
│   ├── poller.go            # globalPoller: epoll manager
│   ├── conn.go              # Conn type + deadlineState
│   ├── listener.go          # Listener type
│   ├── dial.go              # Dial/DialContext/Listen
│   ├── errors.go            # OpError + error mapping
│   ├── poller_test.go       # Unit tests (pipe mock)
│   ├── conn_test.go         # Unit tests (deadline, errors)
│   └── integration_test.go  # Integration tests (build tag: integration)
├── cmd/
│   ├── server/main.go       # Echo server
│   └── client/main.go       # Benchmark client (P50/P99 latency)
├── scripts/
│   └── setup_rxe.sh         # SoftRoCE setup
└── go.mod
```
