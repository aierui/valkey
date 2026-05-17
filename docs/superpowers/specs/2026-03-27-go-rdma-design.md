# go-rdma 项目规格说明书

## 概述

go-rdma 是一个独立的 Go RDMA 库，通过 cgo 调用 C 语言实现的 RDMA 核心功能，向上层 Go 应用提供 `net.Conn` 和 `net.Listener` 接口。

## 项目结构

```
go-rdma/
├── rdma/                      # C 核心实现
│   ├── rdma.c                 # 核心 RDMA 实现
│   ├── rdma.h                 # C 头文件，导出 cgo 接口
│   ├── rdma_memory.c          # 内存管理
│   ├── rdma_cm.c              # 连接管理
│   ├── rdma_transport.c       # 数据传输
│   └── Makefile               # 编译 C 代码
│
├── conn/                      # Go net.Conn 接口实现
│   ├── conn.go                # 核心连接类型
│   ├── listener.go            # Listener 实现
│   └── doc.go                 # 包文档
│
├── cmd/                       # 命令行工具
│   ├── server/                # Benchmark Server
│   │   └── main.go
│   └── client/                # Benchmark Client
│       └── main.go
│
├── go.mod
├── go.sum
└── README.md
```

## 接口规格

### C 头文件 (rdma.h)

```c
#ifndef RDMA_H
#define RDMA_H

#include <stdint.h>
#include <stddef.h>
#include <sys/types.h>

#ifdef __cplusplus
extern "C" {
#endif

/* ===== 类型定义 ===== */

typedef struct rdma_ctx rdma_ctx_t;
typedef struct rdma_event rdma_event_t;
typedef struct rdma_buffer rdma_buffer_t;

typedef enum {
    RDMA_STATE_INIT = 0,
    RDMA_STATE_CONNECTING,
    RDMA_STATE_CONNECTED,
    RDMA_STATE_DISCONNECTED,
    RDMA_STATE_ERROR,
} rdma_state_t;

typedef enum {
    RDMA_EVENT_CONNECT_REQUEST,      // 收到连接请求
    RDMA_EVENT_ESTABLISHED,         // 连接建立完成
    RDMA_EVENT_DISCONNECTED,        // 连接断开
    RDMA_EVENT_ERROR,               // 错误
    RDMA_EVENT_WRITE_COMPLETE,       // 写完成
    RDMA_EVENT_READ_COMPLETE,        // 读完成（收到远程读请求）
} rdma_event_type_t;

/* ===== 错误码 ===== */
#define RDMA_ERR_OK           0
#define RDMA_ERR_RESOURCE    -1   // 资源分配失败
#define RDMA_ERR_CONNECT     -2   // 连接失败
#define RDMA_ERR_TIMEOUT     -3   // 超时
#define RDMA_ERR_CLOSED      -4   // 连接已关闭
#define RDMA_ERR_WOULDBLOCK  -5   // 资源暂时不可用
#define RDMA_ERR_INVALID     -6   // 参数无效

/* ===== 上下文管理 ===== */

// 创建/销毁 RDMA 上下文
rdma_ctx_t* rdma_ctx_new(void);
void rdma_ctx_free(rdma_ctx_t* ctx);

// 获取底层文件描述符（用于接入 Go 的事件循环）
int rdma_ctx_get_fd(rdma_ctx_t* ctx);

// 获取 CQ 完成通道 fd（可单独 poll）
int rdma_ctx_get_cq_fd(rdma_ctx_t* ctx);

// 处理 RDMA 事件（需在 fd 可读时调用）
int rdma_ctx_poll(rdma_ctx_t* ctx);

// 获取下一个事件（需在 poll 后调用）
rdma_event_t* rdma_ctx_next_event(rdma_ctx_t* ctx);
void rdma_event_free(rdma_event_t* event);

/* ===== 内存管理 ===== */

// 分配并注册 RDMA 内存
rdma_buffer_t* rdma_buffer_register(rdma_ctx_t* ctx, void* addr, size_t length, int access);
void rdma_buffer_unregister(rdma_buffer_t* buf);

// 分配页对齐的 RDMA 内存（带 guard pages）
rdma_buffer_t* rdma_buffer_alloc(rdma_ctx_t* ctx, size_t length);
void rdma_buffer_free(rdma_buffer_t* buf);

// 获取 buffer 信息（供对端使用）
void* rdma_buffer_get_addr(rdma_buffer_t* buf);
uint32_t rdma_buffer_get_length(rdma_buffer_t* buf);
uint32_t rdma_buffer_get_rkey(rdma_buffer_t* buf);

// 获取本地 buffer 供应用读取
void* rdma_buffer_get_data_ptr(rdma_buffer_t* buf);

/* ===== 服务端监听 ===== */

// 在指定地址端口监听
int rdma_listen(rdma_ctx_t* ctx, const char* addr, int port);
int rdma_listen_ex(rdma_ctx_t* ctx, const char* addr, int port, 
                   size_t rx_buffer_size, int completion_vector);

// 接受连接（同步版本，返回新连接上下文）
rdma_ctx_t* rdma_accept(rdma_ctx_t* listener_ctx);

// 异步接受：设置监听上下文的事件回调
typedef void (*rdma_accept_callback_t)(rdma_ctx_t* new_ctx, void* user_data);
void rdma_set_accept_callback(rdma_ctx_t* ctx, rdma_accept_callback_t cb, void* user_data);

/* ===== 客户端连接 ===== */

// 连接到远程地址
int rdma_connect(rdma_ctx_t* ctx, const char* addr, int port);
int rdma_connect_ex(rdma_ctx_t* ctx, const char* addr, int port,
                    rdma_buffer_t* rx_buf, size_t rx_buffer_size);

// 阻塞等待连接建立
int rdma_wait_connected(rdma_ctx_t* ctx, int timeout_ms);

// 断开连接
void rdma_disconnect(rdma_ctx_t* ctx);

/* ===== 数据传输 ===== */

// 异步写数据到远程
ssize_t rdma_write(rdma_ctx_t* ctx, const void* data, size_t len);

// 同步写（等待完成）
ssize_t rdma_write_sync(rdma_ctx_t* ctx, const void* data, size_t len, int timeout_ms);

// 批量写入（gather scatter）
ssize_t rdma_writev(rdma_ctx_t* ctx, const struct iovec* iov, int iovcnt);

// 读取本地接收缓冲区的数据
ssize_t rdma_read(rdma_ctx_t* ctx, void* buf, size_t len);

// 获取可读数据量
size_t rdma_readable(rdma_ctx_t* ctx);

/* ===== 状态查询 ===== */

rdma_state_t rdma_get_state(rdma_ctx_t* ctx);
const char* rdma_get_remote_addr(rdma_ctx_t* ctx, int* port);
const char* rdma_get_local_addr(rdma_ctx_t* ctx, int* port);
int rdma_get_error(rdma_ctx_t* ctx, char* err, size_t len);

/* ===== 配置 ===== */

// 设置 keepalive 间隔（毫秒，0=禁用）
void rdma_set_keepalive(rdma_ctx_t* ctx, int interval_ms);

// 设置连接参数
typedef struct rdma_conn_param {
    uint8_t  responder_resources;
    uint8_t  initiator_depth;
    uint8_t  retry_count;
    uint8_t  rnr_retry_count;
} rdma_conn_param_t;

void rdma_set_conn_param(rdma_ctx_t* ctx, const rdma_conn_param_t* param);

#ifdef __cplusplus
}
#endif

#endif /* RDMA_H */
```

### Go 接口

```go
package rdma

import (
    "net"
    "time"
)

// 连接类型，实现 net.Conn 接口
type Conn struct {
    // ...
}

func (c *Conn) Read(b []byte) (n int, err error)
func (c *Conn) Write(b []byte) (n int, err error)
func (c *Conn) Close() error
func (c *Conn) LocalAddr() net.Addr
func (c *Conn) RemoteAddr() net.Addr
func (c *Conn) SetDeadline(t time.Time) error
func (c *Conn) SetReadDeadline(t time.Time) error
func (c *Conn) SetWriteDeadline(t time.Time) error

// 监听器类型，实现 net.Listener 接口
type Listener struct {
    // ...
}

func Listen(addr string, port int) (*Listener, error)
func (ln *Listener) Accept() (net.Conn, error)
func (ln *Listener) Close() error
func (ln *Listener) Addr() net.Addr

// 客户端连接
func Dial(addr string, port int) (*Conn, error)
```

## 实现任务

### Task 1: 项目骨架搭建
- 创建 `go-rdma/` 目录结构
- 创建 `go.mod`
- 创建 `rdma/Makefile`
- 创建 `rdma/rdma.h` 头文件骨架

### Task 2: C 核心实现
- 抽取 Valkey rdma.c 核心逻辑
- 实现内存管理（rdma_memory.c）
- 实现连接管理（rdma_cm.c）
- 实现数据传输（rdma_transport.c）
- 编译验证

### Task 3: cgo 绑定层
- 实现 `Conn` 类型
- 实现 `Listener` 类型
- 实现 `Dial()` / `Listen()` 函数

### Task 4: Benchmark Server
- 实现 Echo Server
- 支持并发连接
- 统计连接数/吞吐量

### Task 5: Benchmark Client
- 实现 Echo Client
- 支持并发连接数配置
- 支持消息大小配置
- 输出延迟/吞吐量统计

## 验收标准

1. **编译通过**: C 代码和 Go 代码都能成功编译
2. **接口完整**: 实现了完整的 `net.Conn` 和 `net.Listener` 接口
3. **基本功能**: Server-Client 端到端通信正常
4. **性能可测**: Benchmark 工具可运行并输出统计数据

## 参考实现

Valkey 项目中的 RDMA 实现位于 `src/rdma.c`，本项目基于该实现抽取核心逻辑，移除 Valkey 特定依赖。
