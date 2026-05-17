/*
Package rdma provides RDMA networking behind the standard net.Conn and
net.Listener interfaces.

On Linux, connections use RDMA Write-with-IMM (IBV_WR_RDMA_WRITE_WITH_IMM)
via libibverbs and librdmacm. After a connection is established, all data
transfers bypass the kernel — no system calls per message.

On Darwin and other non-Linux platforms, every function returns ErrNotSupported.
The package still compiles cleanly so that importing code can do build-time
checks without a Linux toolchain.

Basic usage:

	// Server
	ln, err := rdma.Listen("0.0.0.0:6379")
	conn, err := ln.Accept()

	// Client
	conn, err := rdma.Dial("192.168.1.1:6379")
	conn, err := rdma.DialContext(ctx, "192.168.1.1:6379")

All returned net.Conn values support SetDeadline, SetReadDeadline, and
SetWriteDeadline. Deadline errors satisfy net.Error.Timeout() == true.
*/
package rdma
