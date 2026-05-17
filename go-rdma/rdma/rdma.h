#ifndef RDMA_H
#define RDMA_H

#include <stddef.h>
#include <stdint.h>
#include <sys/types.h>
#include <arpa/inet.h>
#include <rdma/rdma_cma.h>

#ifdef __cplusplus
extern "C" {
#endif

/* ===== Error codes ===== */
#define RDMA_ERR_OK          0
#define RDMA_ERR_WOULDBLOCK -1
#define RDMA_ERR_TIMEOUT    -2
#define RDMA_ERR_CLOSED     -3
#define RDMA_ERR_RESOURCE   -4
#define RDMA_ERR_CONNECT    -5
#define RDMA_ERR_INVALID    -6

/* ===== State ===== */
typedef enum {
    RDMA_STATE_INIT = 0,
    RDMA_STATE_LISTENING,
    RDMA_STATE_CONNECTING,
    RDMA_STATE_CONNECTED,
    RDMA_STATE_DISCONNECTED,
    RDMA_STATE_ERROR,
} rdma_state_t;

/* ===== Transfer buffer ===== */
typedef struct {
    struct ibv_mr *mr;
    char          *addr;
    uint32_t       length;
    uint32_t       offset;
    uint32_t       pos;
} rdma_xfer_t;

/* ===== Context (one per connection or listener) ===== */
typedef struct rdma_ctx {
    struct rdma_cm_id         *cm_id;
    struct ibv_pd             *pd;
    struct ibv_cq             *cq;
    struct ibv_comp_channel   *comp_channel;
    struct rdma_event_channel *cm_channel;

    rdma_xfer_t rx;
    rdma_xfer_t tx;

    uint64_t remote_addr;
    uint32_t remote_rkey;
    uint32_t remote_length;

    void           *cmd_buf;
    struct ibv_mr  *cmd_mr;

    rdma_state_t state;
    int          is_listener;
} rdma_ctx_t;

/* ===== Lifecycle ===== */
rdma_ctx_t *rdma_ctx_new(void);
void        rdma_ctx_free(rdma_ctx_t *ctx);

/* ===== fd accessors ===== */
int rdma_ctx_comp_fd(rdma_ctx_t *ctx);
int rdma_ctx_cm_fd(rdma_ctx_t *ctx);

/* ===== Server ===== */
int         rdma_ctx_listen(rdma_ctx_t *ctx, const char *addr, int port);
rdma_ctx_t *rdma_ctx_accept(rdma_ctx_t *listener); /* nonblocking; NULL if no request */

/* ===== Client ===== */
int rdma_ctx_connect(rdma_ctx_t *ctx, const char *addr, int port, int timeout_ms);

/* ===== Data path (all nonblocking) ===== */
int     rdma_poll(rdma_ctx_t *ctx);
ssize_t rdma_write(rdma_ctx_t *ctx, const void *buf, size_t len);
ssize_t rdma_read(rdma_ctx_t *ctx, void *buf, size_t len);
size_t  rdma_readable(rdma_ctx_t *ctx);

/* ===== State queries ===== */
int  rdma_is_connected(rdma_ctx_t *ctx);
void rdma_ctx_disconnect(rdma_ctx_t *ctx);
void rdma_local_addr(rdma_ctx_t *ctx, char *ip, int iplen, int *port);
void rdma_remote_addr(rdma_ctx_t *ctx, char *ip, int iplen, int *port);

#ifdef __cplusplus
}
#endif
#endif /* RDMA_H */
