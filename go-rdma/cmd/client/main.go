package main

import (
	"bytes"
	"flag"
	"fmt"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/valkey-io/go-rdma/rdma"
)

var (
	serverAddr = flag.String("addr", "127.0.0.1", "Server address")
	serverPort = flag.Int("port", 6379, "Server port")
	mode       = flag.String("mode", "tcp", "Connection mode: tcp or rdma")
	numConns   = flag.Int("conns", 1, "Number of connections")
	msgSize    = flag.Int("size", 64, "Message size (bytes)")
	duration   = flag.Int("duration", 10, "Benchmark duration (seconds)")
	pipeline   = flag.Int("pipeline", 1, "Number of outstanding requests per connection")
	interval   = flag.Int("interval", 1, "Stats print interval (seconds)")
)

type windowStats struct {
	ops       int64
	bytes     int64
	latencies int64
	errors    int64
}

var (
	windowOps     int64
	windowBytes   int64
	windowLatSum  int64
	windowErrors  int64
	totalOps      int64
	totalBytes    int64
	totalErrors   int64
	stopBenchmark chan struct{}
)

func main() {
	flag.Parse()

	fmt.Printf("=== Benchmark Client ===\n")
	fmt.Printf("Mode: %s\n", *mode)
	fmt.Printf("Server: %s:%d\n", *serverAddr, *serverPort)
	fmt.Printf("Connections: %d\n", *numConns)
	fmt.Printf("Message size: %d bytes\n", *msgSize)
	fmt.Printf("Pipeline depth: %d\n", *pipeline)
	fmt.Printf("Duration: %d seconds\n\n", *duration)

	stopBenchmark = make(chan struct{})

	var wg sync.WaitGroup
	start := time.Now()

	for i := 0; i < *numConns; i++ {
		wg.Add(1)
		go worker(&wg, i)
	}

	go printStats()

	time.Sleep(time.Duration(*duration) * time.Second)
	close(stopBenchmark)

	wg.Wait()

	printFinalStats(time.Since(start))
}

func worker(wg *sync.WaitGroup, id int) {
	defer wg.Done()

	var c net.Conn

	switch *mode {
	case "rdma":
		rdmaConn, err := rdma.Dial(fmt.Sprintf("%s:%d", *serverAddr, *serverPort))
		if err != nil {
			log.Printf("Worker %d: RDMA Dial failed: %v", id, err)
			atomic.AddInt64(&totalErrors, 1)
			atomic.AddInt64(&windowErrors, 1)
			return
		}
		c = rdmaConn
	case "tcp":
		tcpConn, err := net.DialTimeout("tcp",
			fmt.Sprintf("%s:%d", *serverAddr, *serverPort),
			5*time.Second)
		if err != nil {
			log.Printf("Worker %d: TCP Dial failed: %v", id, err)
			atomic.AddInt64(&totalErrors, 1)
			atomic.AddInt64(&windowErrors, 1)
			return
		}
		c = tcpConn
	default:
		log.Printf("Worker %d: Unknown mode: %s", id, *mode)
		return
	}
	defer c.Close()

	buf := make([]byte, *msgSize)
	resp := make([]byte, *msgSize*2)

	for i := range buf {
		buf[i] = byte(i % 256)
	}

	pending := make(chan struct{}, *pipeline)

	for {
		select {
		case <-stopBenchmark:
			return
		default:
		}

		_, err := c.Write(buf)
		if err != nil {
			atomic.AddInt64(&totalErrors, 1)
			atomic.AddInt64(&windowErrors, 1)
			return
		}

		start := time.Now()

		n, err := c.Read(resp[:*msgSize])
		if err != nil {
			atomic.AddInt64(&totalErrors, 1)
			atomic.AddInt64(&windowErrors, 1)
			return
		}

		elapsed := time.Since(start)
		latencyUs := elapsed.Microseconds()

		if *msgSize > 0 && !bytes.Equal(buf, resp[:n]) {
			log.Printf("Worker %d: Data mismatch!", id)
			atomic.AddInt64(&totalErrors, 1)
			atomic.AddInt64(&windowErrors, 1)
			return
		}

		atomic.AddInt64(&totalOps, 1)
		atomic.AddInt64(&totalBytes, int64(n))
		atomic.AddInt64(&windowOps, 1)
		atomic.AddInt64(&windowBytes, int64(n))
		atomic.AddInt64(&windowLatSum, latencyUs)

		if *pipeline > 1 {
			for i := 1; i < *pipeline; i++ {
				select {
				case pending <- struct{}{}:
					go func() {
						defer func() { <-pending }()
						workerRequest(c, buf, resp)
					}()
				default:
				}
			}
		}
	}
}

func workerRequest(c net.Conn, buf, resp []byte) {
	start := time.Now()

	_, err := c.Write(buf)
	if err != nil {
		atomic.AddInt64(&totalErrors, 1)
		atomic.AddInt64(&windowErrors, 1)
		return
	}

	n, err := c.Read(resp[:*msgSize])
	if err != nil {
		atomic.AddInt64(&totalErrors, 1)
		atomic.AddInt64(&windowErrors, 1)
		return
	}

	elapsed := time.Since(start)
	latencyUs := elapsed.Microseconds()

	atomic.AddInt64(&totalOps, 1)
	atomic.AddInt64(&totalBytes, int64(n))
	atomic.AddInt64(&windowOps, 1)
	atomic.AddInt64(&windowBytes, int64(n))
	atomic.AddInt64(&windowLatSum, latencyUs)
}

func printStats() {
	ticker := time.NewTicker(time.Duration(*interval) * time.Second)
	defer ticker.Stop()

	startTime := time.Now()
	prevOps := int64(0)
	prevBytes := int64(0)

	fmt.Printf("\n%-10s %-10s %-12s %-12s %-15s %-12s %-10s\n",
		"Time(s)", "Conns", "IOPS", "Throughput", "Avg Lat(us)", "Total Ops", "Errors")
	fmt.Printf("%s\n", "-----------------------------------------------------------------------")

	for {
		select {
		case <-stopBenchmark:
			return
		case <-ticker.C:
		}

		currOps := atomic.LoadInt64(&totalOps)
		currBytes := atomic.LoadInt64(&totalBytes)
		currErrors := atomic.LoadInt64(&totalErrors)

		opsDelta := currOps - prevOps
		bytesDelta := currBytes - prevBytes
		prevOps = currOps
		prevBytes = currBytes

		latSum := atomic.SwapInt64(&windowLatSum, 0)
		windowErrors := atomic.SwapInt64(&windowErrors, 0)

		elapsed := time.Since(startTime).Seconds()
		iops := float64(opsDelta) / float64(*interval)
		throughput := float64(bytesDelta) / 1024 / 1024 / float64(*interval)
		avgLat := float64(0)
		if opsDelta > 0 {
			avgLat = float64(latSum) / float64(opsDelta)
		}

		fmt.Printf("%-10.1f %-10d %-12.0f %-12.2f MB %-15.2f %-12d %-10d\n",
			elapsed,
			*numConns,
			iops,
			throughput,
			avgLat,
			currOps,
			currErrors+windowErrors,
		)
	}
}

func printFinalStats(elapsed time.Duration) {
	totalOpsFinal := atomic.LoadInt64(&totalOps)
	totalBytesFinal := atomic.LoadInt64(&totalBytes)
	totalErrorsFinal := atomic.LoadInt64(&totalErrors)

	opsPerSec := float64(totalOpsFinal) / elapsed.Seconds()
	mbPerSec := float64(totalBytesFinal) / 1024 / 1024 / elapsed.Seconds()
	avgLatUs := float64(elapsed.Microseconds()) / float64(totalOpsFinal)

	fmt.Printf("\n=== Final Results ===\n")
	fmt.Printf("Duration: %.2f seconds\n", elapsed.Seconds())
	fmt.Printf("Total operations: %d\n", totalOpsFinal)
	fmt.Printf("Total bytes: %.2f MB\n", float64(totalBytesFinal)/1024/1024)
	fmt.Printf("Total errors: %d\n", totalErrorsFinal)
	fmt.Printf("IOPS: %.2f ops/sec\n", opsPerSec)
	fmt.Printf("Throughput: %.2f MB/s\n", mbPerSec)
	fmt.Printf("Avg latency: %.2f us\n", avgLatUs)
}
