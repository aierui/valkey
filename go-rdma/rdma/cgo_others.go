//go:build !linux

package rdma

/*
// No RDMA on non-Linux. rdma.c is wrapped in #ifdef __linux__ and compiles empty.
*/
import "C"
