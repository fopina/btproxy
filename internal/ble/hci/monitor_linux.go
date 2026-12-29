//go:build linux

package hci

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/yuzi-co/btproxy/internal/ble"
)

// DevNone is HCI_DEV_NONE, the index of a socket bound to no controller.
const DevNone = 0xffff

const rcvBuf = 64 << 10 // kernel receive buffer; the default is several times larger

// Monitor is a read-only HCI monitor socket. It coexists with bluetoothd, which keeps driving the controller,
// and needs CAP_NET_RAW.
type Monitor struct {
	fd    int // the socket, non-blocking
	wake  int // an eventfd that Close makes readable, to end Run's poll
	index uint16

	mu     sync.Mutex
	closed bool // Close was called
	done   bool // Run returned and closed fd and wake, so Close must not write to wake
}

// Open opens the monitor channel for the controller with the given index (hci0 is 0).
func Open(index uint16) (*Monitor, error) {
	fd, err := unix.Socket(unix.AF_BLUETOOTH, unix.SOCK_RAW|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, unix.BTPROTO_HCI)
	if err != nil {
		return nil, fmt.Errorf("hci socket: %w", err)
	}
	if err := unix.Bind(fd, &unix.SockaddrHCI{Dev: DevNone, Channel: unix.HCI_CHANNEL_MONITOR}); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("hci monitor: %w", err)
	}
	// The filter only saves work: without it Run skips the other packets itself.
	prog := filterProg(index)
	f := make([]unix.SockFilter, len(prog))
	for i, in := range prog {
		f[i] = unix.SockFilter{Code: in.code, Jt: in.jt, Jf: in.jf, K: in.k}
	}
	unix.SetsockoptSockFprog(fd, unix.SOL_SOCKET, unix.SO_ATTACH_FILTER,
		&unix.SockFprog{Len: uint16(len(f)), Filter: &f[0]})
	unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_RCVBUF, rcvBuf)
	m, err := newMonitor(fd, index)
	if err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("hci monitor: %w", err)
	}
	return m, nil
}

// newMonitor makes a Monitor reading the non-blocking socket fd, which it owns once it returns without error.
func newMonitor(fd int, index uint16) (*Monitor, error) {
	wake, err := unix.Eventfd(0, unix.EFD_CLOEXEC|unix.EFD_NONBLOCK)
	if err != nil {
		return nil, fmt.Errorf("eventfd: %w", err)
	}
	return &Monitor{fd: fd, wake: wake, index: index}, nil
}

// Run reads advertisements and passes them to emit until Close is called or reading fails; it closes the
// socket when it returns. active tells whether the scan running is active (see decoder). While the decoder
// holds an advertisement for its scan response, Run wakes up to release it on time; otherwise it sleeps until
// a packet comes or Close is called, so that an idle proxy does not keep the CPU from idling.
func (m *Monitor) Run(emit func(ble.Advert), active func() bool) error {
	defer func() {
		m.mu.Lock()
		m.done = true
		unix.Close(m.fd)
		unix.Close(m.wake)
		m.mu.Unlock()
	}()
	d := decoder{emit: emit}
	buf := make([]byte, monHdrLen+2+255+1) // one packet: header and the largest event; +1 shows truncation
	p := []unix.PollFd{{Fd: int32(m.fd), Events: unix.POLLIN}, {Fd: int32(m.wake), Events: unix.POLLIN}}
	for {
		p[0].Revents, p[1].Revents = 0, 0
		_, err := unix.Poll(p, pollTimeout(d.next(), time.Now()))
		if err != nil && !errors.Is(err, unix.EINTR) {
			return fmt.Errorf("poll: %w", err)
		}
		if p[1].Revents != 0 {
			return nil
		}
		n := 0
		if p[0].Revents != 0 {
			n, err = unix.Read(m.fd, buf)
		} else {
			err = unix.EAGAIN // timed out, or interrupted
		}
		now := time.Now()
		d.active = active()
		switch {
		case errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EINTR):
			d.expire(now)
			continue
		case err != nil:
			return err
		case n < monHdrLen || n == len(buf):
			continue
		}
		op, idx := binary.LittleEndian.Uint16(buf), binary.LittleEndian.Uint16(buf[2:])
		if op == monEventPk && idx == m.index {
			d.event(buf[monHdrLen:n], now)
		} else {
			d.expire(now)
		}
	}
}

// pollTimeout is the poll(2) timeout, in milliseconds, for a wake-up at next: -1, none, for zero. It rounds up,
// so that the wake-up does not come before next.
func pollTimeout(next, now time.Time) int {
	if next.IsZero() {
		return -1
	}
	left := next.Sub(now)
	if left <= 0 {
		return 0
	}
	return int((left + time.Millisecond - 1) / time.Millisecond)
}

// Close makes Run return promptly. It may be called more than once, before or while Run runs, and from any
// goroutine.
func (m *Monitor) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.done {
		return
	}
	m.closed = true
	var one [8]byte
	binary.NativeEndian.PutUint64(one[:], 1)
	unix.Write(m.wake, one[:])
}
