/*
Package rdma provides RDMA network connectivity via cgo.

This package implements net.Conn and net.Listener interfaces using
RDMA (Remote Direct Memory Access) for high-performance networking.

On Darwin/macOS, this package provides stub implementations that return errors.
On Linux, full RDMA support is available.

Usage:

	// Server
	ln, err := rdma.Listen("0.0.0.0", 6379)
	conn, err := ln.Accept()

	// Client
	conn, err := rdma.Dial("127.0.0.1", 6379)
*/
package rdma
