//go:build linux

package rdma

import (
	"sync"

	"golang.org/x/sys/unix"
)

type pollDesc struct {
	readReady  chan struct{} // buffered(1): data available or listener event
	writeReady chan struct{} // buffered(1): TX space available again
}

type poller struct {
	epfd int
	mu   sync.RWMutex
	pds  map[int]*pollDesc
}

var globalPoller = newPoller()

func newPoller() *poller {
	epfd, err := unix.EpollCreate1(unix.EPOLL_CLOEXEC)
	if err != nil {
		panic("rdma: epoll_create1: " + err.Error())
	}
	p := &poller{
		epfd: epfd,
		pds:  make(map[int]*pollDesc),
	}
	go p.run()
	return p
}

func (p *poller) run() {
	events := make([]unix.EpollEvent, 128)
	for {
		n, err := unix.EpollWait(p.epfd, events, -1)
		if err != nil {
			if err == unix.EINTR {
				continue
			}
			return
		}
		for i := 0; i < n; i++ {
			p.notify(int(events[i].Fd))
		}
	}
}

func (p *poller) notify(fd int) {
	p.mu.RLock()
	pd, ok := p.pds[fd]
	p.mu.RUnlock()
	if !ok {
		return
	}
	select {
	case pd.readReady <- struct{}{}:
	default:
	}
}

func (p *poller) add(fd int) *pollDesc {
	pd := &pollDesc{
		readReady:  make(chan struct{}, 1),
		writeReady: make(chan struct{}, 1),
	}
	p.mu.Lock()
	p.pds[fd] = pd
	p.mu.Unlock()
	unix.EpollCtl(p.epfd, unix.EPOLL_CTL_ADD, fd, &unix.EpollEvent{ //nolint:errcheck
		Events: unix.EPOLLIN | unix.EPOLLET,
		Fd:     int32(fd),
	})
	return pd
}

func (p *poller) del(fd int) {
	p.mu.Lock()
	delete(p.pds, fd)
	p.mu.Unlock()
	unix.EpollCtl(p.epfd, unix.EPOLL_CTL_DEL, fd, nil) //nolint:errcheck
}
