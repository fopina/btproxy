//go:build linux

package hci

import (
	"encoding/binary"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/yuzi-co/btproxy/internal/ble"
)

// TestOpen opens the monitor where the kernel has Bluetooth and the test CAP_NET_RAW, which checks the socket
// options and the filter the kernel accepts, and that Close stops Run.
func TestOpen(t *testing.T) {
	m, err := Open(0)
	if err != nil {
		t.Skip("no HCI monitor here:", err)
	}
	done := make(chan error, 1)
	go func() { done <- m.Run(func(ble.Advert) {}, func() bool { return false }) }()
	time.Sleep(50 * time.Millisecond)
	m.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("Run did not return after Close")
	}
}

// fakeMonitor returns a Monitor reading a datagram socket pair instead of the HCI monitor channel, and the other
// end, to which the test writes monitor packets.
func fakeMonitor(t *testing.T) (*Monitor, int) {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unix.Close(fds[1]) })
	if err := unix.SetNonblock(fds[0], true); err != nil {
		t.Fatal(err)
	}
	m, err := newMonitor(fds[0], 0)
	if err != nil {
		unix.Close(fds[0])
		t.Fatal(err)
	}
	return m, fds[1]
}

// sendEvent writes an HCI event for controller 0 as the monitor channel delivers it.
func sendEvent(t *testing.T, fd int, ev []byte) {
	t.Helper()
	pkt := make([]byte, monHdrLen, monHdrLen+len(ev))
	binary.LittleEndian.PutUint16(pkt[0:], monEventPk)
	binary.LittleEndian.PutUint16(pkt[2:], 0)
	binary.LittleEndian.PutUint16(pkt[4:], uint16(len(ev)))
	if _, err := unix.Write(fd, append(pkt, ev...)); err != nil {
		t.Fatal(err)
	}
}

func waitRun(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("Run did not return after Close")
	}
}

// With nothing held, Run sleeps until a packet comes; with an advertisement held for its scan response, it wakes
// up to release it once holdFor has passed.
func TestRunWakesOnlyForHeld(t *testing.T) {
	m, peer := fakeMonitor(t)
	var wakes atomic.Int32
	active := func() bool { wakes.Add(1); return true }
	got := make(chan time.Time, 4)
	done := make(chan error, 1)
	go func() { done <- m.Run(func(ble.Advert) { got <- time.Now() }, active) }()

	// The old socket timeout woke Run every holdFor: five times in this second. A stray signal may wake it once.
	time.Sleep(5 * holdFor)
	if n := wakes.Load(); n > 1 {
		t.Fatalf("Run woke %d times with nothing held", n)
	}

	sent := time.Now()
	sendEvent(t, peer, unhex(t, evAdvInd))
	select {
	case at := <-got:
		if d := at.Sub(sent); d < holdFor {
			t.Fatalf("held advertisement released after %v, before holdFor", d)
		}
	case <-time.After(holdFor + time.Second):
		t.Fatal("held advertisement not released")
	}

	// Released, nothing is held, so Run sleeps again.
	before := wakes.Load()
	time.Sleep(5 * holdFor)
	if n := wakes.Load() - before; n > 1 {
		t.Fatalf("Run woke %d times after the release", n)
	}

	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() { defer wg.Done(); m.Close() }()
	}
	wg.Wait()
	waitRun(t, done)
	m.Close() // after Run closed the eventfd: does nothing
}

// Close before Run makes Run return at once.
func TestCloseBeforeRun(t *testing.T) {
	m, _ := fakeMonitor(t)
	m.Close()
	done := make(chan error, 1)
	go func() { done <- m.Run(func(ble.Advert) {}, func() bool { return true }) }()
	waitRun(t, done)
}

func TestPollTimeout(t *testing.T) {
	now := time.Unix(1000, 0)
	for _, c := range []struct {
		next time.Time
		want int
	}{
		{time.Time{}, -1},
		{now.Add(-time.Millisecond), 0},
		{now, 0},
		{now.Add(time.Microsecond), 1},
		{now.Add(time.Millisecond), 1},
		{now.Add(holdFor - time.Microsecond), int(holdFor / time.Millisecond)},
	} {
		if got := pollTimeout(c.next, now); got != c.want {
			t.Errorf("pollTimeout(now%+v) = %d, want %d", c.next.Sub(now), got, c.want)
		}
	}
}
