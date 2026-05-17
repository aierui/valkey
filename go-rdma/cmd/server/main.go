package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/valkey-io/go-rdma/rdma"
)

var (
	listenAddr    = flag.String("addr", "0.0.0.0", "Listen address")
	listenPort    = flag.Int("port", 6379, "Listen port")
	mode          = flag.String("mode", "tcp", "Connection mode: tcp or rdma")
	printInterval = flag.Int("interval", 1, "Stats print interval (seconds)")
)

type listener interface {
	Accept() (net.Conn, error)
	Close() error
}

type tcpListenerAdapter struct {
	ln net.Listener
}

func (a *tcpListenerAdapter) Accept() (net.Conn, error) {
	return a.ln.Accept()
}

func (a *tcpListenerAdapter) Close() error {
	return a.ln.Close()
}


var (
	totalConnections int64
	totalBytes       int64
	totalOps         int64
	activeConns      int64
	shutdownOnce     sync.Once
	isShuttingDown   int32
)

type windowStats struct {
	ops       int64
	bytes     int64
	latencies int64
}

var windowLatSum int64

func main() {
	flag.Parse()

	fmt.Printf("=== Benchmark Server ===\n")
	fmt.Printf("Mode: %s\n", *mode)
	fmt.Printf("Listen: %s:%d\n\n", *listenAddr, *listenPort)

	var ln listener

	switch *mode {
	case "rdma":
		rdmaLn, err := rdma.Listen(fmt.Sprintf("%s:%d", *listenAddr, *listenPort))
		if err != nil {
			log.Fatalf("Failed to listen (RDMA): %v", err)
		}
		ln = &tcpListenerAdapter{ln: rdmaLn}
	case "tcp":
		tcpLn, err := net.Listen("tcp", fmt.Sprintf("%s:%d", *listenAddr, *listenPort))
		if err != nil {
			log.Fatalf("Failed to listen (TCP): %v", err)
		}
		ln = &tcpListenerAdapter{ln: tcpLn}
	default:
		log.Fatalf("Unknown mode: %s (supported: tcp, rdma)", *mode)
	}

	defer ln.Close()

	fmt.Printf("Server ready, waiting for connections...\n")
	fmt.Printf("Press Ctrl+C to stop...\n")

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	go printStats()

	for {
		select {
		case sig := <-sigCh:
			fmt.Printf("\nReceived signal %v, shutting down...\n", sig)
			shutdown()
			return
		default:
			c, err := ln.Accept()
			if err != nil {
				if atomic.LoadInt32(&isShuttingDown) == 1 {
					return
				}
				log.Printf("Accept error: %v", err)
				continue
			}

			atomic.AddInt64(&totalConnections, 1)
			atomic.AddInt64(&activeConns, 1)

			go handleConn(c)
		}
	}
}

func shutdown() {
	shutdownOnce.Do(func() {
		atomic.StoreInt32(&isShuttingDown, 1)
		// Give some time for existing connections to close
		time.Sleep(100 * time.Millisecond)
	})
}

func handleConn(c net.Conn) {
	defer func() {
		c.Close()
		atomic.AddInt64(&activeConns, -1)
	}()

	buf := make([]byte, 64*1024)

	for {
		if atomic.LoadInt32(&isShuttingDown) == 1 {
			return
		}

		// Set read deadline to allow checking shutdown
		c.SetReadDeadline(time.Now().Add(100 * time.Millisecond))

		start := time.Now()

		n, err := c.Read(buf)
		if err != nil {
			if err == io.EOF {
				return
			}
			// Timeout is expected, continue loop
			continue
		}

		_, err = c.Write(buf[:n])
		if err != nil {
			log.Printf("Write error: %v", err)
			return
		}

		elapsed := time.Since(start)
		latencyUs := elapsed.Microseconds()

		atomic.AddInt64(&totalBytes, int64(n))
		atomic.AddInt64(&totalOps, 1)
		atomic.AddInt64(&windowLatSum, latencyUs)
	}
}

func printStats() {
	ticker := time.NewTicker(time.Duration(*printInterval) * time.Second)
	defer ticker.Stop()

	prevOps := int64(0)
	prevBytes := int64(0)
	startTime := time.Now()

	fmt.Printf("\n%-12s %-10s %-12s %-12s %-15s %-12s\n",
		"Time(s)", "Conns", "IOPS", "Throughput", "Avg Lat(us)", "Total Ops")
	fmt.Printf("%s\n", "-----------------------------------------------------------------------")

	for {
		select {
		case <-ticker.C:
			if atomic.LoadInt32(&isShuttingDown) == 1 {
				return
			}

			currOps := atomic.LoadInt64(&totalOps)
			currBytes := atomic.LoadInt64(&totalBytes)
			conns := atomic.LoadInt64(&totalConnections)
			active := atomic.LoadInt64(&activeConns)
			latSum := atomic.SwapInt64(&windowLatSum, 0)

			opsDelta := currOps - prevOps
			bytesDelta := currBytes - prevBytes
			prevOps = currOps
			prevBytes = currBytes

			elapsed := time.Since(startTime).Seconds()
			iops := float64(opsDelta) / float64(*printInterval)
			throughput := float64(bytesDelta) / 1024 / 1024 / float64(*printInterval)
			avgLat := float64(0)
			if opsDelta > 0 {
				avgLat = float64(latSum) / float64(opsDelta)
			}

			fmt.Printf("%-12.1f %-10d %-12.0f %-12.2f MB %-15.2f %-12d [%d active]\n",
				elapsed,
				conns,
				iops,
				throughput,
				avgLat,
				currOps,
				active,
			)
		}
	}
}
