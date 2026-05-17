//go:build linux

package rdma

/*
#cgo LDFLAGS: -libverbs -lrdmacm
#cgo CFLAGS: -std=gnu99

#include <stdlib.h>
#include "rdma.h"
*/
import "C"
import (
	"fmt"
	"net"
	"unsafe"
)

func cCtxNew() unsafe.Pointer {
	return unsafe.Pointer(C.rdma_ctx_new())
}

func cCtxFree(p unsafe.Pointer) {
	C.rdma_ctx_free((*C.rdma_ctx_t)(p))
}

func cCompFd(p unsafe.Pointer) int {
	return int(C.rdma_ctx_comp_fd((*C.rdma_ctx_t)(p)))
}

func cCmFd(p unsafe.Pointer) int {
	return int(C.rdma_ctx_cm_fd((*C.rdma_ctx_t)(p)))
}

func cListen(p unsafe.Pointer, addr string, port int) error {
	caddr := C.CString(addr)
	defer C.free(unsafe.Pointer(caddr))
	rc := C.rdma_ctx_listen((*C.rdma_ctx_t)(p), caddr, C.int(port))
	if rc != 0 {
		return fmt.Errorf("rdma_ctx_listen error %d", int(rc))
	}
	return nil
}

// cAccept is nonblocking: returns (newCtx, nil) if ready, (nil, nil) if not.
func cAccept(p unsafe.Pointer) (unsafe.Pointer, error) {
	newCtx := C.rdma_ctx_accept((*C.rdma_ctx_t)(p))
	if newCtx == nil {
		return nil, nil
	}
	return unsafe.Pointer(newCtx), nil
}

func cConnect(p unsafe.Pointer, addr string, port, timeoutMs int) error {
	caddr := C.CString(addr)
	defer C.free(unsafe.Pointer(caddr))
	rc := C.rdma_ctx_connect((*C.rdma_ctx_t)(p), caddr, C.int(port), C.int(timeoutMs))
	if rc != 0 {
		return codeToErr(int(rc))
	}
	return nil
}

// cPoll drains one CQ event batch after comp_fd fires.
func cPoll(p unsafe.Pointer) int {
	return int(C.rdma_poll((*C.rdma_ctx_t)(p)))
}

func cRead(p unsafe.Pointer, b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	n := C.rdma_read((*C.rdma_ctx_t)(p), unsafe.Pointer(&b[0]), C.size_t(len(b)))
	code := int(n)
	if code == cErrWouldBlock {
		return 0, errWouldBlock
	}
	if code < 0 {
		return 0, codeToErr(code)
	}
	return int(n), nil
}

func cWrite(p unsafe.Pointer, b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	n := C.rdma_write((*C.rdma_ctx_t)(p), unsafe.Pointer(&b[0]), C.size_t(len(b)))
	code := int(n)
	if code == cErrWouldBlock {
		return 0, errWouldBlock
	}
	if code < 0 {
		return 0, codeToErr(code)
	}
	return int(n), nil
}

func cDisconnect(p unsafe.Pointer) {
	C.rdma_ctx_disconnect((*C.rdma_ctx_t)(p))
}

func cIsConnected(p unsafe.Pointer) bool {
	return C.rdma_is_connected((*C.rdma_ctx_t)(p)) != 0
}

func cLocalAddr(p unsafe.Pointer) net.Addr {
	var ipbuf [64]C.char
	var port C.int
	C.rdma_local_addr((*C.rdma_ctx_t)(p), &ipbuf[0], 64, &port)
	return &net.TCPAddr{IP: net.ParseIP(C.GoString(&ipbuf[0])), Port: int(port)}
}

func cRemoteAddr(p unsafe.Pointer) net.Addr {
	var ipbuf [64]C.char
	var port C.int
	C.rdma_remote_addr((*C.rdma_ctx_t)(p), &ipbuf[0], 64, &port)
	return &net.TCPAddr{IP: net.ParseIP(C.GoString(&ipbuf[0])), Port: int(port)}
}
