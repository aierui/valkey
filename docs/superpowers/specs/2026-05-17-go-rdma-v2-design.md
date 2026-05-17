# go-rdma v2 设计规格

**日期**: 2026-05-17  
**状态**: 待实现  
**目标**: 从零重写 `go-rdma/`，生产可用的通用 Go RDMA 库

---

## 一、目标与范围

### 目标

提供一个通用 Go RDMA 网络库，让任何 Go 程序可以无缝用 RDMA 替代 TCP：

- 实现标准 `net.Conn` / `net.Listener` 接口，调用方零改动
- API 对齐 `net` 标准库（`Dial` / `Listen` / `DialContext`）
- 完整 Deadline 支持（`SetDeadline` / `SetReadDeadline` / `SetWriteDeadline` 真正生效）
- 高并发：单个 goroutine 服务所有连接的完成事件（全局 epoll 管理器）
- C 层厚实现：RDMA 状态机在 C，Go 只做 fd 集成与上层抽象

### 不在范围内

- RDMA 多播（Multicast）
- RDMA Read 操作（仅使用 RDMA Write with IMM 做数据传输）
- Windows 支持（RDMA 仅 Linux）
- Busy-polling 模式（当前版本使用 event-driven，预留接口扩展）

### 参考基准

C 实现参考 `src/rdma.c`（Valkey 项目），移除 Valkey 特定依赖（`server.h`、`aeEventLoop`），保留核心 RDMA 状态机逻辑。

---

## 二、旧版本问题总结

| 问题 | 旧版本表现 | v2 修复 |
|------|------------|---------|
| OS thread 独占 | `pollCQ()` goroutine 持锁调 blocking C 函数 | 全局 epoll manager，goroutine park 在 channel |
| Deadline 不工作 | `SetDeadline` 系列全部 `return nil` | `deadlineState` + `time.AfterFunc` 真正生效 |
| 粗粒度锁 | 单 `sync.Mutex` 覆盖整个 Conn | Read/Write 独立 deadline channel，无全局锁 |
| 错误信息丢失 | `errors.New("read error")` | `*OpError{Op,Source,Addr,Err}` 实现 `net.Error` |
| Module 路径错误 | `git.xiaojukeji.com/shijinrong/go-rdma` | `github.com/valkey-io/go-rdma` |
| C 调试代码残留 | `fflush(stderr)` / `fprintf(stderr, "ERROR:")` | 清理，统一用 `rdma_log()` 宏 |

---

## 三、整体架构

### 分层图

```
┌─────────────────────────────────────────────────────────┐
│             调用方（使用 net.Conn / net.Listener）        │
├─────────────────────────────────────────────────────────┤
│   rdma.Dial() / rdma.DialContext() / rdma.Listen()      │  Go Public API
├───────────────────┬─────────────────────────────────────┤
│  Conn             │  Listener                           │  Go Types
│  Read()           │  Accept()                           │
│  Write()          │  Close()                            │
│  SetDeadline()    │  Addr()                             │
├───────────────────┴─────────────────────────────────────┤
│         globalPoller（一个 goroutine，服务所有连接）      │  epoll demultiplexer
│  epoll_wait(comp_fd[N]) → notify conn.pd.readReady      │
├─────────────────────────────────────────────────────────┤
│         cgo_linux.go（CGO 绑定，nonblocking 调用）       │  Go↔C boundary
├─────────────────────────────────────────────────────────┤
│         rdma.c（厚 C 状态机）                            │  RDMA state machine
│  连接握手 / MR 注册 / CQ 轮询 / Write-with-IMM 数据路径  │
├─────────────────────────────────────────────────────────┤
│         libibverbs + librdmacm                          │  OS RDMA stack
└─────────────────────────────────────────────────────────┘
```

### 目录结构

```
go-rdma/
├── rdma/
│   ├── rdma.h               # C 头文件：所有 C→Go 暴露的 API（nonblocking）
│   ├── rdma.c               # C 实现：完整 RDMA 状态机
│   ├── cgo_linux.go         # CGO import "C"；所有 C 函数的 Go wrapper
│   ├── stub_others.go       # 非 Linux：全部返回 ErrNotSupported
│   ├── poller.go            # globalPoller：epoll manager goroutine
│   ├── conn.go              # Conn 类型：Read/Write/SetDeadline
│   ├── listener.go          # Listener 类型：Accept/Close/Addr
│   ├── dial.go              # Dial / DialContext / DialTimeout
│   ├── errors.go            # 错误类型：OpError / 哨兵错误
│   ├── conn_test.go         # 单元测试：deadline、error（无硬件）
│   ├── poller_test.go       # 单元测试：epoll manager（pipe 模拟）
│   └── integration_test.go  # 集成测试（build tag: integration，需 SoftRoCE）
├── cmd/
│   ├── server/main.go       # Echo server（rdma + tcp 双模式）
│   └── client/main.go       # Benchmark client（IOPS / 吞吐 / P99 延迟）
├── scripts/
│   └── setup_rxe.sh         # SoftRoCE 环境一键配置
├── go.mod                   # module github.com/valkey-io/go-rdma
└── README.md
```

---

## 四、C 层设计（rdma.h / rdma.c）

### 核心数据结构

```c
/* RDMA 上下文，一个连接对应一个实例 */
struct rdma_ctx {
    struct rdma_cm_id         *cm_id;
    struct ibv_pd             *pd;
    struct ibv_cq             *cq;
    struct ibv_comp_channel   *comp_channel;  /* comp_fd = comp_channel->fd */
    struct rdma_event_channel *cm_channel;    /* cm_fd = cm_channel->fd */

    rdma_xfer_t rx;           /* 本地 RX buffer：对端写入此处 */
    rdma_xfer_t tx;           /* 本地 TX buffer：RDMA Write 的数据源 */

    uint64_t remote_addr;     /* 对端 RX buffer 地址（RegisterXferMemory 交换） */
    uint32_t remote_rkey;     /* 对端 RX buffer rkey */
    uint32_t remote_length;   /* 对端 RX buffer 大小 */

    void    *cmd_buf;         /* Send/Recv 控制帧 buffer */
    struct ibv_mr *cmd_mr;

    rdma_state_t state;
    int fd;                   /* = comp_channel->fd，供 epoll 注册 */
    char *ip;
    int port;
    int keepalive_ms;
};

/* 传输 buffer（TX 和 RX 各一份） */
typedef struct {
    struct ibv_mr *mr;
    char          *addr;
    uint32_t       length;
    uint32_t       offset;   /* 已写入（RX）或已消费（TX）的字节数 */
    uint32_t       pos;      /* 应用层已读取的字节数（仅 RX 使用） */
} rdma_xfer_t;
```

### 对外 API（全部 nonblocking）

```c
/* 生命周期 */
rdma_ctx_t *rdma_ctx_new(void);
void        rdma_ctx_free(rdma_ctx_t *ctx);

/* fd 供 Go epoll 注册 */
int rdma_ctx_comp_fd(rdma_ctx_t *ctx);   /* comp_channel->fd：数据完成通知 */
int rdma_ctx_cm_fd(rdma_ctx_t *ctx);     /* cm_channel->fd（握手阶段使用） */

/* 服务端 */
int         rdma_listen(rdma_ctx_t *ctx, const char *addr, int port);
rdma_ctx_t *rdma_accept(rdma_ctx_t *listener);  /* nonblocking：无请求返回 NULL */

/* 客户端（内部用 poll 等待，Go 侧在独立 goroutine 里调） */
int rdma_connect(rdma_ctx_t *ctx, const char *addr, int port, int timeout_ms);

/* 数据路径（全部 nonblocking） */
int     rdma_poll(rdma_ctx_t *ctx);                           /* epoll fire 后调 */
ssize_t rdma_write(rdma_ctx_t *ctx, const void *buf, size_t len);
ssize_t rdma_read(rdma_ctx_t *ctx, void *buf, size_t len);
size_t  rdma_readable(rdma_ctx_t *ctx);                       /* RX 可读字节数 */

/* 状态 */
int  rdma_is_connected(rdma_ctx_t *ctx);
void rdma_disconnect(rdma_ctx_t *ctx);
void rdma_local_addr(rdma_ctx_t *ctx, char *ip, int len, int *port);
void rdma_remote_addr(rdma_ctx_t *ctx, char *ip, int len, int *port);
```

### 错误码

```c
#define RDMA_ERR_OK          0
#define RDMA_ERR_WOULDBLOCK -1   /* nonblocking 调用无数据，Go 侧重试 */
#define RDMA_ERR_TIMEOUT    -2
#define RDMA_ERR_CLOSED     -3
#define RDMA_ERR_RESOURCE   -4
#define RDMA_ERR_CONNECT    -5
#define RDMA_ERR_INVALID    -6
```

### 控制协议（与 src/rdma.c 对齐）

连接建立后，双方通过 Send/Recv WR 交换控制帧，帧格式：

```
ValkeyRdmaCmd（32 bytes，网络字节序）：
  opcode=0: GetServerFeature  — 客户端请求服务端 feature
  opcode=1: SetClientFeature  — 服务端回复 feature
  opcode=2: Keepalive         — 心跳（每 3000ms 一次）
  opcode=3: RegisterXferMemory — 注册 RX buffer（addr + length + rkey）
```

`RegisterXferMemory` 是数据流的关键：双方各发一次，交换 RX buffer 的 `addr/rkey/length`，之后用 RDMA Write with IMM 直接写对端 buffer。

### 数据传输路径

**发送方（Write）**：
```
rdma_write(ctx, buf, len)
  → 将 buf 拷贝到 ctx->tx.addr + tx.offset
  → ibv_post_send(IBV_WR_RDMA_WRITE_WITH_IMM)
      rkey      = ctx->remote_rkey
      remote_va = ctx->remote_addr + remote_offset
      imm_data  = htonl(len)   ← 告知对端写了多少字节
  → 立即返回（NIC 异步 DMA）
```

**接收方（Read）**：
```
comp_channel->fd 变可读（epoll 触发）
  → rdma_poll(ctx)
      ibv_get_cq_event + ibv_poll_cq
      IBV_WC_RECV_RDMA_WITH_IMM:
          ctx->rx.offset += ntohl(wc.imm_data)
          重新 post recv WR
  → Go 侧 readReady channel 收到信号
  → rdma_read(ctx, buf, len)
      memcpy(buf, ctx->rx.addr + rx.pos, n)
      rx.pos += n
      if rx.pos == rx.length: connRdmaRegisterRx()  /* 重新注册 RX buffer */
```

---

## 五、Go 层设计

### globalPoller（poller.go）

```go
type poller struct {
    epfd int
    mu   sync.RWMutex
    pds  map[int]*pollDesc  // comp_fd → pollDesc
}

type pollDesc struct {
    readReady  chan struct{}  // buffered(1)：有数据可读
    writeReady chan struct{}  // buffered(1)：TX buffer 重新可用
}

// 程序启动时初始化，永久运行
func (p *poller) run() {
    events := make([]unix.EpollEvent, 128)
    for {
        n, _ := unix.EpollWait(p.epfd, events, -1)
        for i := 0; i < n; i++ {
            fd := int(events[i].Fd)
            p.notify(fd)
        }
    }
}

// notify 向 pd.readReady 发信号（非阻塞写，已有信号则跳过）
func (p *poller) notify(fd int) {
    p.mu.RLock()
    pd, ok := p.pds[fd]
    p.mu.RUnlock()
    if !ok { return }
    select {
    case pd.readReady <- struct{}{}:
    default:
    }
}
```

### Conn（conn.go）

```go
type Conn struct {
    ctx        unsafe.Pointer  // *C.rdma_ctx_t，由 cgo_linux.go 持有
    compFd     int
    pd         *pollDesc

    readDL     deadlineState
    writeDL    deadlineState

    closeOnce  sync.Once
    done       chan struct{}

    localAddr  net.Addr
    remoteAddr net.Addr
}

func (c *Conn) Read(b []byte) (int, error) {
    for {
        // 1. 先调 nonblocking C read
        n, err := cRead(c.ctx, b)
        if n > 0 { return n, nil }
        if err != nil && err != errWouldBlock {
            return 0, c.wrapErr("read", err)
        }
        // 2. 无数据，park 等待事件或 deadline
        select {
        case <-c.pd.readReady:
            cPoll(c.ctx)  // 处理 CQ，更新 rx.offset
        case <-c.readDL.expired():
            return 0, c.wrapErr("read", os.ErrDeadlineExceeded)
        case <-c.done:
            return 0, c.wrapErr("read", net.ErrClosed)
        }
    }
}

func (c *Conn) Write(b []byte) (int, error) {
    written := 0
    for written < len(b) {
        n, err := cWrite(c.ctx, b[written:])
        if n > 0 { written += n; continue }
        if err != nil && err != errWouldBlock {
            return written, c.wrapErr("write", err)
        }
        // TX buffer 满（罕见），等对端重新注册 RX
        select {
        case <-c.pd.writeReady:
        case <-c.writeDL.expired():
            return written, c.wrapErr("write", os.ErrDeadlineExceeded)
        case <-c.done:
            return written, c.wrapErr("write", net.ErrClosed)
        }
    }
    return written, nil
}

func (c *Conn) SetDeadline(t time.Time) error {
    c.readDL.set(t)
    c.writeDL.set(t)
    return nil
}

func (c *Conn) SetReadDeadline(t time.Time) error  { c.readDL.set(t); return nil }
func (c *Conn) SetWriteDeadline(t time.Time) error { c.writeDL.set(t); return nil }

func (c *Conn) Close() error {
    c.closeOnce.Do(func() {
        close(c.done)
        globalPoller.del(c.compFd)
        cDisconnect(c.ctx)
        cFree(c.ctx)
    })
    return nil
}
```

### deadlineState

```go
type deadlineState struct {
    mu    sync.Mutex
    timer *time.Timer
    ch    chan struct{}
}

// set 设置或重置 deadline
func (d *deadlineState) set(t time.Time) {
    d.mu.Lock()
    defer d.mu.Unlock()
    if d.timer != nil {
        d.timer.Stop()
        d.timer = nil
    }
    d.ch = make(chan struct{})  // 每次 set 都重建，旧 ch 保留让旧 select 退出
    if t.IsZero() { return }
    d.timer = time.AfterFunc(time.Until(t), func() {
        d.mu.Lock()
        ch := d.ch
        d.mu.Unlock()
        select {
        case <-ch:  // 已经关闭
        default:
            close(ch)
        }
    })
}

// expired 返回当前 deadline channel（select 监听此 chan）
func (d *deadlineState) expired() <-chan struct{} {
    d.mu.Lock()
    defer d.mu.Unlock()
    if d.ch == nil {
        d.ch = make(chan struct{})
    }
    return d.ch
}
```

### Listener（listener.go）

```go
type Listener struct {
    ctx      unsafe.Pointer  // *C.rdma_ctx_t (listen context)
    cmFd     int             // cm_channel->fd，监听连接请求
    addr     net.Addr
    done     chan struct{}
    closeOnce sync.Once
}

func (ln *Listener) Accept() (net.Conn, error) {
    for {
        // rdma_accept 是 nonblocking：有请求返回新 ctx，无请求返回 NULL
        newCtx, err := cAccept(ln.ctx)
        if err != nil { return nil, err }
        if newCtx != nil {
            return newConn(newCtx), nil
        }
        // 无连接请求，等 cm_channel->fd 可读（复用 globalPoller）
        // 注：Listener 的 cm_fd 也注册到 globalPoller
        select {
        case <-ln.pd.readReady:
        case <-ln.done:
            return nil, net.ErrClosed
        }
    }
}
```

### Public API（dial.go）

```go
// 对齐 net.Dial
func Dial(addr string) (net.Conn, error)
func DialTimeout(addr string, timeout time.Duration) (net.Conn, error)
func DialContext(ctx context.Context, addr string) (net.Conn, error)

// 对齐 net.Listen  
func Listen(addr string) (net.Listener, error)

// addr 格式：host:port，与 net 标准库一致
// 示例：rdma.Dial("192.168.1.1:6379")
//       rdma.Listen("0.0.0.0:6379")
```

---

## 六、错误处理

### 错误类型

```go
// OpError 实现 net.Error 接口，结构与 net.OpError 一致
type OpError struct {
    Op     string   // "read" / "write" / "connect" / "accept" / "listen"
    Net    string   // 固定为 "rdma"
    Source net.Addr // 本地地址（可为 nil）
    Addr   net.Addr // 远端地址（可为 nil）
    Err    error
}

func (e *OpError) Error() string   { ... }
func (e *OpError) Timeout() bool   { return errors.Is(e.Err, os.ErrDeadlineExceeded) }
func (e *OpError) Temporary() bool { return e.Timeout() }
func (e *OpError) Unwrap() error   { return e.Err }
```

### C 错误码映射

| C 错误码 | Go 错误 | 是否透出给用户 |
|---------|---------|--------------|
| `RDMA_ERR_OK` | `nil` | — |
| `RDMA_ERR_WOULDBLOCK` | `errWouldBlock`（包内私有） | 否（触发 select 重试） |
| `RDMA_ERR_TIMEOUT` | `os.ErrDeadlineExceeded` | 是（wrapped in OpError） |
| `RDMA_ERR_CLOSED` | `net.ErrClosed` | 是 |
| `RDMA_ERR_RESOURCE` | `errors.New("rdma: resource exhausted")` | 是 |
| `RDMA_ERR_CONNECT` | `errors.New("rdma: connection failed")` | 是 |
| `RDMA_ERR_INVALID` | `errors.New("rdma: invalid argument")` | 是 |

### Deadline 精确语义

| 操作 | 行为 |
|------|------|
| `SetDeadline(zero time)` | 移除 deadline，重建 ch，不再超时 |
| `SetDeadline(past time)` | 立刻关闭 ch，当前 block 的 Read/Write 立刻返回 `ErrDeadlineExceeded` |
| `SetDeadline(future time)` | `time.AfterFunc` 到期时关闭 ch |
| 到期后调 Read/Write | 继续返回 `ErrDeadlineExceeded`，直到重新 `SetDeadline` |
| Read/Write deadline 独立 | `readDL` 和 `writeDL` 分开管理，互不影响 |

---

## 七、测试策略

### Layer 1：纯 Go 单元测试（无硬件，CI 直接跑）

**测试范围**：deadline 状态机、globalPoller、错误类型、Close 语义。  
**技术手段**：用 `os.Pipe()` 的 fd 代替 `comp_channel->fd` 注册到 globalPoller。

关键测试用例：
- `TestDeadlineExpires`：deadline 到期后 expired() channel 关闭
- `TestDeadlineReset`：Set → 到期 → Reset → 不再超时
- `TestDeadlineZeroRemoves`：SetDeadline(zero) 后永不超时
- `TestPollerWakesOnEvent`：pipe 写入 → globalPoller 触发 readReady channel
- `TestPollerMultipleConns`：N 个 pipe fd 同时注册，各自独立唤醒
- `TestCloseUnblocksRead`：Close 后 blocked Read 立刻返回 `net.ErrClosed`
- `TestErrorOpName`：Read 错误的 `OpError.Op == "read"`

### Layer 2：SoftRoCE 集成测试（build tag: `integration`）

**环境**：Linux kernel ≥ 4.8，加载 `rdma_rxe` 模块。

```bash
# 环境准备
modprobe rdma_rxe
rdma link add rxe0 type rxe netdev eth0

# 运行
go test -v -tags integration ./rdma/...
```

关键测试用例：
- `TestEcho`：client 发 → server echo → client 验证内容一致
- `TestLargePayload`：4MB 数据传输，验证 RX buffer 重新注册流程
- `TestReadDeadline`：建连后不发数据，Read 100ms 超时
- `TestWriteDeadline`：写端被阻塞时，Write deadline 正确触发
- `TestConcurrentConns`：100 并发连接同时 echo，globalPoller 正确 demux
- `TestGracefulClose`：Close 后远端 Read 返回 `io.EOF`
- `TestListenerClose`：Listener Close 后 Accept 立刻返回 `net.ErrClosed`
- `TestDialContextCancel`：Dial 期间 ctx.Cancel，立刻返回

### Layer 3：Benchmark（cmd/client + cmd/server）

指标：IOPS、吞吐量（MB/s）、P50/P99/P999 延迟，与 TCP 对照。

---

## 八、构建说明

```bash
# 依赖
apt-get install libibverbs-dev librdmacm-dev  # Debian/Ubuntu

# 构建（CGO 必须启用）
CGO_ENABLED=1 go build ./...

# 单元测试（无硬件）
go test ./rdma/...

# 集成测试（需 SoftRoCE）
go test -tags integration ./rdma/...

# Benchmark
CGO_ENABLED=1 go build -o server ./cmd/server
CGO_ENABLED=1 go build -o client ./cmd/client
./server --mode rdma --port 6379 &
./client --mode rdma --addr 127.0.0.1 --port 6379 --conns 10 --size 4096 --duration 30
```

---

## 九、实现顺序

1. **骨架**：目录、`go.mod`、`rdma.h`（API 声明）、build tags
2. **C 层**：`rdma.c` 完整实现（基于 `src/rdma.c` 移植，去 Valkey 依赖）
3. **CGO 绑定**：`cgo_linux.go` 包装所有 C 函数，验证编译
4. **globalPoller**：`poller.go` + `poller_test.go`（pipe mock 测试）
5. **deadlineState**：`errors.go` + deadline 状态机 + `conn_test.go`
6. **Conn**：`conn.go` Read/Write/Close/SetDeadline
7. **Listener + Dial**：`listener.go` + `dial.go`
8. **集成测试**：`integration_test.go`（SoftRoCE）
9. **Benchmark cmd**：`cmd/server` + `cmd/client`，输出 P99 延迟对比
