//go:build !linux

package rdma

import (
	"net"
	"time"
)

type Listener struct{}
type Conn struct{}

func Listen(addr string) (net.Listener, error)                          { return nil, ErrNotSupported }
func Dial(addr string) (net.Conn, error)                                { return nil, ErrNotSupported }
func DialTimeout(addr string, timeout time.Duration) (net.Conn, error) { return nil, ErrNotSupported }

func (ln *Listener) Accept() (net.Conn, error) { return nil, ErrNotSupported }
func (ln *Listener) Close() error              { return nil }
func (ln *Listener) Addr() net.Addr            { return nil }

func (c *Conn) Read(b []byte) (int, error)        { return 0, ErrNotSupported }
func (c *Conn) Write(b []byte) (int, error)        { return 0, ErrNotSupported }
func (c *Conn) Close() error                       { return nil }
func (c *Conn) LocalAddr() net.Addr                { return nil }
func (c *Conn) RemoteAddr() net.Addr               { return nil }
func (c *Conn) SetDeadline(t time.Time) error      { return ErrNotSupported }
func (c *Conn) SetReadDeadline(t time.Time) error  { return ErrNotSupported }
func (c *Conn) SetWriteDeadline(t time.Time) error { return ErrNotSupported }
