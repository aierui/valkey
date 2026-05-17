#ifdef __linux__

#include <errno.h>
#include <endian.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include <arpa/inet.h>
#include <sys/mman.h>
#include <sys/select.h>
#include <infiniband/verbs.h>
#include <rdma/rdma_cma.h>

#include "rdma.h"

#define RDMA_DEFAULT_BUF_SIZE  (1024 * 1024)
#define RDMA_MAX_INLINE        236
#define RDMA_RECV_WR_COUNT     4
#define RDMA_SEND_WR_COUNT     4
#define RDMA_CMD_BUF_COUNT     (RDMA_RECV_WR_COUNT + RDMA_SEND_WR_COUNT)

/* ===== Control protocol ===== */

typedef enum {
    CmdGetServerFeature   = 0,
    CmdSetClientFeature   = 1,
    CmdKeepalive          = 2,
    CmdRegisterXferMemory = 3,
} rdma_cmd_opcode_t;

#pragma pack(push, 1)
typedef struct {
    uint16_t opcode;
    uint16_t flags;
    uint64_t addr;
    uint32_t rkey;
    uint32_t length;
    uint32_t offset;
    uint8_t  pad[10];
} rdma_cmd_t;
#pragma pack(pop)

/* compile-time size check */
typedef char rdma_cmd_size_check[(sizeof(rdma_cmd_t) == 32) ? 1 : -1];

/* ===== Internal helpers ===== */

static char *rdma_alloc_buf(size_t size) {
    void *p = mmap(NULL, size, PROT_READ | PROT_WRITE,
                   MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
    return (p == MAP_FAILED) ? NULL : (char *)p;
}

static void rdma_free_xfer(rdma_xfer_t *x) {
    if (x->mr)   { ibv_dereg_mr(x->mr);       x->mr = NULL; }
    if (x->addr) { munmap(x->addr, x->length); x->addr = NULL; }
    x->length = x->offset = x->pos = 0;
}

static int rdma_setup_xfer(rdma_ctx_t *ctx, rdma_xfer_t *x, size_t sz) {
    x->addr = rdma_alloc_buf(sz);
    if (!x->addr) return RDMA_ERR_RESOURCE;
    x->length = (uint32_t)sz;
    x->offset = x->pos = 0;
    x->mr = ibv_reg_mr(ctx->pd, x->addr, sz,
                       IBV_ACCESS_LOCAL_WRITE | IBV_ACCESS_REMOTE_WRITE);
    if (!x->mr) { munmap(x->addr, sz); x->addr = NULL; return RDMA_ERR_RESOURCE; }
    return RDMA_ERR_OK;
}

static int rdma_create_qp_internal(rdma_ctx_t *ctx) {
    struct ibv_qp_init_attr attr = {
        .qp_type          = IBV_QPT_RC,
        .sq_sig_all       = 0,
        .send_cq          = ctx->cq,
        .recv_cq          = ctx->cq,
        .cap = {
            .max_send_wr     = RDMA_SEND_WR_COUNT,
            .max_recv_wr     = RDMA_RECV_WR_COUNT,
            .max_send_sge    = 1,
            .max_recv_sge    = 1,
            .max_inline_data = RDMA_MAX_INLINE,
        },
    };
    return rdma_create_qp(ctx->cm_id, ctx->pd, &attr);
}

static int rdma_post_recv_slot(rdma_ctx_t *ctx, int slot) {
    rdma_cmd_t *cmd = (rdma_cmd_t *)ctx->cmd_buf + slot;
    struct ibv_recv_wr wr = {0}, *bad_wr;
    struct ibv_sge sge = {
        .addr   = (uint64_t)(uintptr_t)cmd,
        .length = sizeof(rdma_cmd_t),
        .lkey   = ctx->cmd_mr->lkey,
    };
    wr.wr_id   = (uint64_t)slot;
    wr.sg_list = &sge;
    wr.num_sge = 1;
    return ibv_post_recv(ctx->cm_id->qp, &wr, &bad_wr);
}

static int rdma_send_cmd_internal(rdma_ctx_t *ctx, rdma_cmd_t *cmd) {
    rdma_cmd_t *slot = (rdma_cmd_t *)ctx->cmd_buf + RDMA_RECV_WR_COUNT;
    memcpy(slot, cmd, sizeof(rdma_cmd_t));
    struct ibv_send_wr wr = {0}, *bad_wr;
    struct ibv_sge sge = {
        .addr   = (uint64_t)(uintptr_t)slot,
        .length = sizeof(rdma_cmd_t),
        .lkey   = ctx->cmd_mr->lkey,
    };
    wr.opcode     = IBV_WR_SEND;
    wr.send_flags = IBV_SEND_SIGNALED;
    wr.sg_list    = &sge;
    wr.num_sge    = 1;
    return ibv_post_send(ctx->cm_id->qp, &wr, &bad_wr);
}

static int rdma_send_register_rx(rdma_ctx_t *ctx) {
    rdma_cmd_t cmd;
    memset(&cmd, 0, sizeof(cmd));
    cmd.opcode = htons(CmdRegisterXferMemory);
    cmd.addr   = htobe64((uint64_t)(uintptr_t)ctx->rx.addr);
    cmd.rkey   = htonl(ctx->rx.mr->rkey);
    cmd.length = htonl(ctx->rx.length);
    cmd.offset = 0;
    return rdma_send_cmd_internal(ctx, &cmd);
}

static int rdma_setup_conn_resources(rdma_ctx_t *ctx) {
    ctx->comp_channel = ibv_create_comp_channel(ctx->cm_id->verbs);
    if (!ctx->comp_channel) return RDMA_ERR_RESOURCE;

    ctx->pd = ibv_alloc_pd(ctx->cm_id->verbs);
    if (!ctx->pd) return RDMA_ERR_RESOURCE;

    ctx->cq = ibv_create_cq(ctx->cm_id->verbs, 128, ctx, ctx->comp_channel, 0);
    if (!ctx->cq) return RDMA_ERR_RESOURCE;

    if (ibv_req_notify_cq(ctx->cq, 0)) return RDMA_ERR_RESOURCE;

    if (rdma_create_qp_internal(ctx)) return RDMA_ERR_RESOURCE;

    ctx->cmd_buf = calloc(RDMA_CMD_BUF_COUNT, sizeof(rdma_cmd_t));
    if (!ctx->cmd_buf) return RDMA_ERR_RESOURCE;

    ctx->cmd_mr = ibv_reg_mr(ctx->pd, ctx->cmd_buf,
                             RDMA_CMD_BUF_COUNT * sizeof(rdma_cmd_t),
                             IBV_ACCESS_LOCAL_WRITE);
    if (!ctx->cmd_mr) return RDMA_ERR_RESOURCE;

    if (rdma_setup_xfer(ctx, &ctx->rx, RDMA_DEFAULT_BUF_SIZE) != RDMA_ERR_OK) return RDMA_ERR_RESOURCE;
    if (rdma_setup_xfer(ctx, &ctx->tx, RDMA_DEFAULT_BUF_SIZE) != RDMA_ERR_OK) return RDMA_ERR_RESOURCE;

    for (int i = 0; i < RDMA_RECV_WR_COUNT; i++)
        if (rdma_post_recv_slot(ctx, i)) return RDMA_ERR_RESOURCE;

    return RDMA_ERR_OK;
}

/* ===== Public API ===== */

rdma_ctx_t *rdma_ctx_new(void) {
    rdma_ctx_t *ctx = calloc(1, sizeof(rdma_ctx_t));
    if (ctx) ctx->state = RDMA_STATE_INIT;
    return ctx;
}

void rdma_ctx_free(rdma_ctx_t *ctx) {
    if (!ctx) return;
    rdma_free_xfer(&ctx->rx);
    rdma_free_xfer(&ctx->tx);
    if (ctx->cmd_mr)       { ibv_dereg_mr(ctx->cmd_mr);                    ctx->cmd_mr = NULL; }
    if (ctx->cmd_buf)      { free(ctx->cmd_buf);                            ctx->cmd_buf = NULL; }
    if (ctx->cq)           { ibv_destroy_cq(ctx->cq);                      ctx->cq = NULL; }
    if (ctx->comp_channel) { ibv_destroy_comp_channel(ctx->comp_channel);  ctx->comp_channel = NULL; }
    if (ctx->pd)           { ibv_dealloc_pd(ctx->pd);                      ctx->pd = NULL; }
    if (ctx->cm_id)        { rdma_destroy_id(ctx->cm_id);                  ctx->cm_id = NULL; }
    if (ctx->cm_channel)   { rdma_destroy_event_channel(ctx->cm_channel);  ctx->cm_channel = NULL; }
    free(ctx);
}

int rdma_ctx_comp_fd(rdma_ctx_t *ctx) {
    return (ctx && ctx->comp_channel) ? ctx->comp_channel->fd : -1;
}

int rdma_ctx_cm_fd(rdma_ctx_t *ctx) {
    return (ctx && ctx->cm_channel) ? ctx->cm_channel->fd : -1;
}

/* ===== Listen ===== */

int rdma_ctx_listen(rdma_ctx_t *ctx, const char *addr, int port) {
    ctx->cm_channel = rdma_create_event_channel();
    if (!ctx->cm_channel) return RDMA_ERR_RESOURCE;

    if (rdma_create_id(ctx->cm_channel, &ctx->cm_id, ctx, RDMA_PS_TCP))
        return RDMA_ERR_RESOURCE;

    struct sockaddr_in sin;
    memset(&sin, 0, sizeof(sin));
    sin.sin_family = AF_INET;
    sin.sin_port   = htons((uint16_t)port);
    if (!addr || !addr[0] || strcmp(addr, "0.0.0.0") == 0) {
        sin.sin_addr.s_addr = INADDR_ANY;
    } else if (inet_pton(AF_INET, addr, &sin.sin_addr) <= 0) {
        return RDMA_ERR_INVALID;
    }

    if (rdma_bind_addr(ctx->cm_id, (struct sockaddr *)&sin))
        return RDMA_ERR_CONNECT;

    /* call librdmacm's rdma_listen — different signature from our rdma_ctx_listen */
    extern int rdma_listen(struct rdma_cm_id *, int);
    if (rdma_listen(ctx->cm_id, 128))
        return RDMA_ERR_CONNECT;

    ctx->state       = RDMA_STATE_LISTENING;
    ctx->is_listener = 1;
    return RDMA_ERR_OK;
}

/* ===== Accept ===== */

rdma_ctx_t *rdma_ctx_accept(rdma_ctx_t *listener) {
    int cm_fd = listener->cm_channel->fd;
    fd_set rfds;
    FD_ZERO(&rfds);
    FD_SET(cm_fd, &rfds);
    struct timeval tv = {0, 0};
    if (select(cm_fd + 1, &rfds, NULL, NULL, &tv) <= 0) return NULL;

    struct rdma_cm_event *event = NULL;
    if (rdma_get_cm_event(listener->cm_channel, &event)) return NULL;
    if (event->event != RDMA_CM_EVENT_CONNECT_REQUEST) {
        rdma_ack_cm_event(event);
        return NULL;
    }

    rdma_ctx_t *ctx = rdma_ctx_new();
    if (!ctx) { rdma_ack_cm_event(event); return NULL; }

    ctx->cm_channel = rdma_create_event_channel();
    if (!ctx->cm_channel) goto fail;

    ctx->cm_id = event->id;
    rdma_ack_cm_event(event);
    event = NULL;

    if (rdma_migrate_id(ctx->cm_id, ctx->cm_channel)) goto fail;
    if (rdma_setup_conn_resources(ctx) != RDMA_ERR_OK) goto fail;

    {
        struct rdma_conn_param param;
        memset(&param, 0, sizeof(param));
        param.responder_resources = 1;
        param.initiator_depth     = 1;
        /* call librdmacm's rdma_accept — different from our rdma_ctx_accept */
        extern int rdma_accept(struct rdma_cm_id *, struct rdma_conn_param *);
        if (rdma_accept(ctx->cm_id, &param)) goto fail;
    }

    if (rdma_get_cm_event(ctx->cm_channel, &event)) goto fail;
    if (event->event != RDMA_CM_EVENT_ESTABLISHED) {
        rdma_ack_cm_event(event);
        goto fail;
    }
    rdma_ack_cm_event(event);

    if (rdma_send_register_rx(ctx)) goto fail;

    ctx->state = RDMA_STATE_CONNECTED;
    return ctx;

fail:
    if (event) rdma_ack_cm_event(event);
    rdma_ctx_free(ctx);
    return NULL;
}

/* ===== Connect ===== */

int rdma_ctx_connect(rdma_ctx_t *ctx, const char *addr, int port, int timeout_ms) {
    ctx->cm_channel = rdma_create_event_channel();
    if (!ctx->cm_channel) return RDMA_ERR_RESOURCE;

    if (rdma_create_id(ctx->cm_channel, &ctx->cm_id, ctx, RDMA_PS_TCP))
        return RDMA_ERR_RESOURCE;

    char port_str[16];
    snprintf(port_str, sizeof(port_str), "%d", port);

    int tms = (timeout_ms > 0) ? timeout_ms : 2000;

    struct rdma_addrinfo hints, *res = NULL;
    memset(&hints, 0, sizeof(hints));
    hints.ai_port_space = RDMA_PS_TCP;
    if (rdma_getaddrinfo(addr, port_str, &hints, &res)) return RDMA_ERR_CONNECT;

    int rc = rdma_resolve_addr(ctx->cm_id, NULL, res->ai_dst_addr, tms);
    rdma_freeaddrinfo(res);
    if (rc) return RDMA_ERR_CONNECT;

    struct rdma_cm_event *event = NULL;
    if (rdma_get_cm_event(ctx->cm_channel, &event)) return RDMA_ERR_TIMEOUT;
    if (event->event != RDMA_CM_EVENT_ADDR_RESOLVED) { rdma_ack_cm_event(event); return RDMA_ERR_CONNECT; }
    rdma_ack_cm_event(event);

    if (rdma_resolve_route(ctx->cm_id, tms)) return RDMA_ERR_CONNECT;

    if (rdma_get_cm_event(ctx->cm_channel, &event)) return RDMA_ERR_TIMEOUT;
    if (event->event != RDMA_CM_EVENT_ROUTE_RESOLVED) { rdma_ack_cm_event(event); return RDMA_ERR_CONNECT; }
    rdma_ack_cm_event(event);

    if (rdma_setup_conn_resources(ctx) != RDMA_ERR_OK) return RDMA_ERR_RESOURCE;

    {
        struct rdma_conn_param param;
        memset(&param, 0, sizeof(param));
        param.responder_resources = 1;
        param.initiator_depth     = 1;
        /* call librdmacm's rdma_connect — different from our rdma_ctx_connect */
        extern int rdma_connect(struct rdma_cm_id *, struct rdma_conn_param *);
        if (rdma_connect(ctx->cm_id, &param)) return RDMA_ERR_CONNECT;
    }

    if (rdma_get_cm_event(ctx->cm_channel, &event)) return RDMA_ERR_TIMEOUT;
    if (event->event != RDMA_CM_EVENT_ESTABLISHED) { rdma_ack_cm_event(event); return RDMA_ERR_CONNECT; }
    rdma_ack_cm_event(event);

    if (rdma_send_register_rx(ctx)) return RDMA_ERR_RESOURCE;

    ctx->state = RDMA_STATE_CONNECTED;
    return RDMA_ERR_OK;
}

/* ===== Data path ===== */

int rdma_poll(rdma_ctx_t *ctx) {
    struct ibv_cq *cq    = NULL;
    void          *cqctx = NULL;

    if (ibv_get_cq_event(ctx->comp_channel, &cq, &cqctx))
        return RDMA_ERR_WOULDBLOCK;

    ibv_ack_cq_events(cq, 1);
    if (ibv_req_notify_cq(cq, 0)) return RDMA_ERR_RESOURCE;

    struct ibv_wc wcs[32];
    int n;
    while ((n = ibv_poll_cq(cq, 32, wcs)) > 0) {
        for (int i = 0; i < n; i++) {
            struct ibv_wc *wc = &wcs[i];
            if (wc->status != IBV_WC_SUCCESS) {
                ctx->state = RDMA_STATE_ERROR;
                continue;
            }
            if (wc->opcode == IBV_WC_RECV_RDMA_WITH_IMM) {
                ctx->rx.offset += ntohl(wc->imm_data);
                rdma_post_recv_slot(ctx, (int)(wc->wr_id % RDMA_RECV_WR_COUNT));
            } else if (wc->opcode == IBV_WC_RECV) {
                rdma_cmd_t *cmd    = (rdma_cmd_t *)ctx->cmd_buf + (int)(wc->wr_id);
                uint16_t    opcode = ntohs(cmd->opcode);
                if (opcode == CmdRegisterXferMemory) {
                    ctx->remote_addr   = be64toh(cmd->addr);
                    ctx->remote_rkey   = ntohl(cmd->rkey);
                    ctx->remote_length = ntohl(cmd->length);
                    ctx->tx.offset     = 0;
                }
                rdma_post_recv_slot(ctx, (int)(wc->wr_id % RDMA_RECV_WR_COUNT));
            }
        }
    }
    return RDMA_ERR_OK;
}

ssize_t rdma_write(rdma_ctx_t *ctx, const void *buf, size_t len) {
    if (ctx->state != RDMA_STATE_CONNECTED) return (ssize_t)RDMA_ERR_CLOSED;
    if (!ctx->remote_addr)                  return (ssize_t)RDMA_ERR_WOULDBLOCK;

    uint32_t avail = ctx->remote_length - ctx->tx.offset;
    if (avail == 0) return (ssize_t)RDMA_ERR_WOULDBLOCK;

    size_t n = (len < (size_t)avail) ? len : (size_t)avail;
    memcpy(ctx->tx.addr + ctx->tx.offset, buf, n);

    struct ibv_send_wr wr, *bad_wr;
    struct ibv_sge     sge;
    memset(&wr,  0, sizeof(wr));
    memset(&sge, 0, sizeof(sge));

    sge.addr   = (uint64_t)(uintptr_t)(ctx->tx.addr + ctx->tx.offset);
    sge.length = (uint32_t)n;
    sge.lkey   = ctx->tx.mr->lkey;

    wr.opcode              = IBV_WR_RDMA_WRITE_WITH_IMM;
    wr.send_flags          = IBV_SEND_SIGNALED;
    wr.imm_data            = htonl((uint32_t)n);
    wr.wr.rdma.remote_addr = ctx->remote_addr + ctx->tx.offset;
    wr.wr.rdma.rkey        = ctx->remote_rkey;
    wr.sg_list             = &sge;
    wr.num_sge             = 1;

    if (ibv_post_send(ctx->cm_id->qp, &wr, &bad_wr)) return (ssize_t)RDMA_ERR_RESOURCE;
    ctx->tx.offset += (uint32_t)n;
    return (ssize_t)n;
}

ssize_t rdma_read(rdma_ctx_t *ctx, void *buf, size_t len) {
    size_t avail = (ctx->rx.offset > ctx->rx.pos) ? (size_t)(ctx->rx.offset - ctx->rx.pos) : 0;
    if (avail == 0) return (ssize_t)RDMA_ERR_WOULDBLOCK;

    size_t n = (len < avail) ? len : avail;
    memcpy(buf, ctx->rx.addr + ctx->rx.pos, n);
    ctx->rx.pos += (uint32_t)n;

    if (ctx->rx.pos >= ctx->rx.length) {
        ctx->rx.offset = 0;
        ctx->rx.pos    = 0;
        rdma_send_register_rx(ctx);
    }
    return (ssize_t)n;
}

size_t rdma_readable(rdma_ctx_t *ctx) {
    if (!ctx || ctx->rx.offset <= ctx->rx.pos) return 0;
    return (size_t)(ctx->rx.offset - ctx->rx.pos);
}

/* ===== State ===== */

int rdma_is_connected(rdma_ctx_t *ctx) {
    return ctx && ctx->state == RDMA_STATE_CONNECTED;
}

void rdma_ctx_disconnect(rdma_ctx_t *ctx) {
    if (!ctx || ctx->state == RDMA_STATE_DISCONNECTED) return;
    if (ctx->cm_id) {
        extern int rdma_disconnect(struct rdma_cm_id *);
        rdma_disconnect(ctx->cm_id);
    }
    ctx->state = RDMA_STATE_DISCONNECTED;
}

void rdma_local_addr(rdma_ctx_t *ctx, char *ip, int iplen, int *port) {
    if (ip)   ip[0] = '\0';
    if (port) *port = 0;
    if (!ctx || !ctx->cm_id) return;
    struct sockaddr *sa = rdma_get_local_addr(ctx->cm_id);
    if (!sa || sa->sa_family != AF_INET) return;
    struct sockaddr_in *sin = (struct sockaddr_in *)sa;
    if (ip)   inet_ntop(AF_INET, &sin->sin_addr, ip, (socklen_t)iplen);
    if (port) *port = (int)ntohs(sin->sin_port);
}

void rdma_remote_addr(rdma_ctx_t *ctx, char *ip, int iplen, int *port) {
    if (ip)   ip[0] = '\0';
    if (port) *port = 0;
    if (!ctx || !ctx->cm_id) return;
    struct sockaddr *sa = rdma_get_peer_addr(ctx->cm_id);
    if (!sa || sa->sa_family != AF_INET) return;
    struct sockaddr_in *sin = (struct sockaddr_in *)sa;
    if (ip)   inet_ntop(AF_INET, &sin->sin_addr, ip, (socklen_t)iplen);
    if (port) *port = (int)ntohs(sin->sin_port);
}

#endif /* __linux__ */
