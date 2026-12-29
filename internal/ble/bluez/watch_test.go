//go:build linux

package bluez

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/yuzi-co/btproxy/internal/ble"
	"github.com/yuzi-co/btproxy/internal/ble/bletest"
)

// TestRecovery runs the scanner against a fake bluetoothd: passive scanning through the monitor, a mode
// switch, a power-off, bluetoothd exiting and coming back without the monitor API (active fallback), and
// once more with it.
func TestRecovery(t *testing.T) {
	addr := startBus(t)
	bz := startFakeBlueZ(t, addr, true)
	a, err := Open("hci0", testOptions(Options{}))
	if err != nil {
		t.Fatal(err)
	}
	a.SetScanMode(ble.ScanPassive)
	stop, _ := a.Scan(func(ble.Advert) {})

	bletest.WaitFor(t, "passive scan", statusIs(a, ble.ScanRunning, ble.ScanPassive))
	if _, disc, reg := bz.state(); disc || reg != len(monitorPatterns) {
		t.Fatalf("discovering %v, %d monitors registered", disc, reg)
	}

	a.SetScanMode(ble.ScanActive)
	bletest.WaitFor(t, "active scan", statusIs(a, ble.ScanRunning, ble.ScanActive))
	if _, disc, reg := bz.state(); !disc || reg != 0 {
		t.Fatalf("discovering %v, %d monitors registered", disc, reg)
	}

	bz.setPowered(false)
	bletest.WaitFor(t, "re-power", func() bool { on, disc, _ := bz.state(); return on && disc })
	bletest.WaitFor(t, "running after re-power", statusIs(a, ble.ScanRunning, ble.ScanActive))

	a.SetScanMode(ble.ScanPassive)
	bz.bus.Close() // bluetoothd exits
	bletest.WaitFor(t, "failed", func() bool { return a.ScanStatus().State == ble.ScanFailed })

	bz = startFakeBlueZ(t, addr, false) // back without --experimental
	bletest.WaitFor(t, "active fallback", statusIs(a, ble.ScanRunning, ble.ScanActive))
	if _, disc, _ := bz.state(); !disc {
		t.Fatal("not discovering after fallback")
	}
	time.Sleep(5 * testScanRetry) // the bluetoothd start and the adapter's appearance must not both restart it
	if starts, stops := bz.calls(); starts != 1 || stops != 0 {
		t.Fatalf("after bluetoothd came back: %d StartDiscovery, %d StopDiscovery calls", starts, stops)
	}

	bz.bus.Close()
	bletest.WaitFor(t, "failed again", func() bool { return a.ScanStatus().State == ble.ScanFailed })
	bz = startFakeBlueZ(t, addr, true) // back with --experimental: passive again
	bletest.WaitFor(t, "passive after restart", statusIs(a, ble.ScanRunning, ble.ScanPassive))

	stop()
	bletest.WaitFor(t, "idle", statusIs(a, ble.ScanIdle, ble.ScanPassive))
	if _, disc, reg := bz.state(); disc || reg != 0 {
		t.Fatalf("after stop: discovering %v, %d monitors registered", disc, reg)
	}
	bz.bus.Close()
}

// TestUnanswered has StartDiscovery go unanswered, as with a wedged bluetoothd: the scanner fails within the
// call timeout instead of starting for ever, runs the restart command, at most once per restartEvery, and
// runs again once StartDiscovery is answered.
func TestUnanswered(t *testing.T) {
	bluetoothdRestarts = restartGate{} // shared by the process: an earlier test's restart counts
	addr := startBus(t)
	bz := startFakeBlueZ(t, addr, false)
	bz.setWedged(true)
	marker := filepath.Join(t.TempDir(), "restarts")
	restarts := func() int {
		b, _ := os.ReadFile(marker)
		return strings.Count(string(b), "\n")
	}
	a, err := Open("hci0", testOptions(Options{RestartCmd: "echo restart >> '" + marker + "'"}))
	if err != nil {
		t.Fatal(err)
	}
	a.SetScanMode(ble.ScanActive)
	start := time.Now()
	stop, _ := a.Scan(func(ble.Advert) {})
	defer stop()

	bletest.WaitFor(t, "failed", statusIs(a, ble.ScanFailed, ble.ScanActive))
	if d := time.Since(start); d > testCallTimeout+time.Second {
		t.Fatalf("failed only after %v", d)
	}
	bletest.WaitFor(t, "restart command", func() bool { return restarts() == 1 })
	n, _ := bz.calls()
	bletest.WaitFor(t, "more unanswered starts", func() bool { s, _ := bz.calls(); return s >= n+2*restartAfter })
	if r := restarts(); r != 1 {
		t.Fatalf("restart command ran %d times within restartEvery", r)
	}
	if r := a.Restarts(); r != 1 {
		t.Fatalf("Restarts() = %d, want 1", r)
	}

	bz.setWedged(false)
	bletest.WaitFor(t, "running", statusIs(a, ble.ScanRunning, ble.ScanActive))
	bz.bus.Close()
}

// TestStall stops advertisements during active discovery: the scanner reports a failure and restarts
// discovery, while a steady flow of advertisements leaves it alone.
func TestStall(t *testing.T) {
	addr := startBus(t)
	bz := startFakeBlueZ(t, addr, false)
	a, err := Open("hci0", testOptions(Options{WatchdogOptions: ble.WatchdogOptions{StallTimeout: 400 * time.Millisecond}}))
	if err != nil {
		t.Fatal(err)
	}
	var failures atomic.Int32
	a.OnScanStatus(func(st ble.ScanStatus) {
		if st.State == ble.ScanFailed {
			failures.Add(1)
		}
	})
	a.SetScanMode(ble.ScanActive)
	var got atomic.Int32
	stop, _ := a.Scan(func(ble.Advert) { got.Add(1) })
	defer stop()
	bletest.WaitFor(t, "running", statusIs(a, ble.ScanRunning, ble.ScanActive))

	for i := 0; i < 10; i++ {
		bz.advertise()
		time.Sleep(100 * time.Millisecond)
	}
	if got.Load() == 0 {
		t.Fatal("no advertisements delivered")
	}
	if starts, stops := bz.calls(); starts != 1 || stops != 0 || failures.Load() != 0 {
		t.Fatalf("while advertisements flowed: %d starts, %d stops, %d failures", starts, stops, failures.Load())
	}

	bletest.WaitFor(t, "discovery restarted", func() bool { s, st := bz.calls(); return s >= 2 && st >= 1 })
	bletest.WaitFor(t, "running again", statusIs(a, ble.ScanRunning, ble.ScanActive))
	if failures.Load() == 0 {
		t.Fatal("stall not reported as a failure")
	}
	bz.bus.Close()
}

// TestCallbackOutsideLock has the scan callback take a lock that is held while Scan is called, as the API
// server does: the callback must not run with the adapter's lock held, or the two wait for each other.
func TestCallbackOutsideLock(t *testing.T) {
	addr := startBus(t)
	bz := startFakeBlueZ(t, addr, false)
	defer bz.bus.Close()
	a, err := Open("hci0", testOptions(Options{RawAdverts: RawOff}))
	if err != nil {
		t.Fatal(err)
	}
	a.SetScanMode(ble.ScanActive)
	var server sync.Mutex // the API server's lock
	var armed atomic.Bool
	entered := make(chan struct{})
	var once sync.Once
	stop, _ := a.Scan(func(ble.Advert) {
		if armed.Load() {
			once.Do(func() { close(entered) })
		}
		server.Lock()
		defer server.Unlock()
	})
	bletest.WaitFor(t, "running", statusIs(a, ble.ScanRunning, ble.ScanActive))

	server.Lock()
	armed.Store(true)
	bz.advertise()
	select {
	case <-entered: // the callback now waits for server
	case <-time.After(5 * time.Second):
		server.Unlock()
		t.Fatal("no advertisement delivered")
	}
	done := make(chan struct{})
	go func() {
		stop() // the server stops scanning with its lock held
		stop, _ = a.Scan(func(ble.Advert) {})
		close(done)
	}()
	select {
	case <-done:
		server.Unlock()
		stop()
	case <-time.After(5 * time.Second):
		t.Fatal("deadlock: Scan and stop wait for the adapter lock the advertisement callback holds")
	}
}

// TestHealthCheck hangs bluetoothd while passive scanning runs, where no stall watchdog applies and
// advertisements from the HCI monitor would keep flowing: the periodic check must notice and restart it.
func TestHealthCheck(t *testing.T) {
	bluetoothdRestarts = restartGate{} // shared by the process: an earlier test's restart counts
	addr := startBus(t)
	bz := startFakeBlueZ(t, addr, true)
	marker := filepath.Join(t.TempDir(), "restarts")
	restarts := func() int {
		b, _ := os.ReadFile(marker)
		return strings.Count(string(b), "\n")
	}
	a, err := Open("hci0", testOptions(Options{RestartCmd: "echo restart >> '" + marker + "'"}))
	if err != nil {
		t.Fatal(err)
	}
	a.SetScanMode(ble.ScanPassive)
	stop, _ := a.Scan(func(ble.Advert) {})
	defer stop()
	bletest.WaitFor(t, "running", statusIs(a, ble.ScanRunning, ble.ScanPassive))
	time.Sleep(5 * testPingEvery)
	if r := restarts(); r != 0 {
		t.Fatalf("restart command ran %d times while bluetoothd answered", r)
	}
	hung := make(chan struct{})
	bz.mu.Lock()
	bz.hung = hung
	bz.mu.Unlock()
	bletest.WaitFor(t, "restart command", func() bool { return restarts() == 1 })
	bz.mu.Lock()
	bz.hung = nil
	bz.mu.Unlock()
	close(hung)
	bz.bus.Close()
}

// Signals are believed only from the bus daemon and bluetoothd, however they are addressed.
func TestTrusted(t *testing.T) {
	a := &Adapter{}
	for sender, want := range map[string]bool{"org.freedesktop.DBus": true, ":1.5": false, "": false} {
		if got := a.trusted(&dbus.Signal{Sender: sender}); got != want {
			t.Errorf("no owner, sender %q: %v", sender, got)
		}
	}
	a.owner = ":1.5"
	for sender, want := range map[string]bool{"org.freedesktop.DBus": true, ":1.5": true, ":1.6": false, "": false} {
		if got := a.trusted(&dbus.Signal{Sender: sender}); got != want {
			t.Errorf("sender %q: %v", sender, got)
		}
	}
}

// The device cache stops growing, and never forgets a connected device.
func TestMaxDevices(t *testing.T) {
	const connected = dbus.ObjectPath("/org/bluez/hci0/dev_connected")
	a := &Adapter{devices: map[dbus.ObjectPath]*device{}, conns: map[dbus.ObjectPath]*conn{connected: {}}}
	a.updateDevice(connected, nil, false)
	for i := range 2 * maxDevices {
		a.updateDevice(dbus.ObjectPath("/org/bluez/hci0/dev_"+strconv.Itoa(i)), nil, false)
		if len(a.devices) > maxDevices {
			t.Fatalf("%d devices", len(a.devices))
		}
		if a.devices[connected] == nil {
			t.Fatal("connected device forgotten")
		}
	}
}

// The restart command does not inherit btproxy's secrets.
func TestRestartEnv(t *testing.T) {
	got := restartEnv([]string{"PATH=/bin", "BTPROXY_ENCRYPTION_KEY=k", "HOME=/root", "BTPROXY_UI_PASSWORD=p", "BTPROXY_UI_STATE=a t"})
	if strings.Join(got, " ") != "PATH=/bin HOME=/root" {
		t.Fatalf("%q", got)
	}
}
