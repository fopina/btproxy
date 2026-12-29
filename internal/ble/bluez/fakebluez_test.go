//go:build linux

package bluez

import (
	"bufio"
	"cmp"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/yuzi-co/btproxy/internal/ble"
)

// The waits the tests shorten, through testOptions.
const (
	testScanRetry    = 50 * time.Millisecond
	testCallTimeout  = 300 * time.Millisecond
	testPingEvery    = 100 * time.Millisecond
	testMonitorRetry = 400 * time.Millisecond
)

// testOptions fills in the test timings opt does not set.
func testOptions(opt Options) Options {
	opt.scanRetry = cmp.Or(opt.scanRetry, testScanRetry)
	opt.callTimeout = cmp.Or(opt.callTimeout, testCallTimeout)
	opt.pingEvery = cmp.Or(opt.pingEvery, testPingEvery)
	opt.monitorRetry = cmp.Or(opt.monitorRetry, testMonitorRetry)
	return opt
}

// fakeBlueZ is a minimal org.bluez on a private bus: one adapter, discovery and, if monitors is set, the
// advertisement monitor manager. Each instance is one bluetoothd run; closing it is bluetoothd exiting.
type fakeBlueZ struct {
	t        *testing.T
	bus      *dbus.Conn
	monitors bool
	offload  bool // the controller matches monitor patterns ("controller-patterns")

	mu          sync.Mutex
	powered     bool
	discovering bool
	registered  int                      // monitors BlueZ accepted (read through GetManagedObjects)
	starts      int                      // StartDiscovery calls
	stops       int                      // StopDiscovery calls
	dupData     bool                     // DuplicateData of the last discovery filter
	onFilter    func(dupData bool)       // called, without mu, when a client sets a discovery filter
	wedge       chan struct{}            // while set, StartDiscovery waits for it to close, as a wedged bluetoothd does
	hung        chan struct{}            // while set, property reads and writes wait for it to close too
	onPowerOff  func()                   // called when a client powers the adapter off
	powerErr    *dbus.Error              // while set, powering the adapter off fails with it, as a refusing controller does
	powerOnErr  *dbus.Error              // while set, powering the adapter on fails with it
	startErr    *dbus.Error              // while set, StartDiscovery fails with it
	hid         map[dbus.ObjectPath]bool // bonded HID devices, and whether each is connected
	devices     map[dbus.ObjectPath]bool // announced with InterfacesAdded
	connectFail bool                     // Device1.Connect fails
	dropLinks   int                      // this many connects succeed, then lose the link before services resolve
	rssi        int16                    // RSSI threshold of the last discovery filter, 0 for none
	quietMons   bool                     // the monitors registered match nothing
	monSender   string                   // who registered the monitors
	connects    []string                 // Device1.Connect and Adapter1.ConnectDevice calls, by method
	hold        chan struct{}            // while set, connecting waits for a value from it
	scanning    []bool                   // per connect: discovering or monitors registered when it started
	disconnects int                      // Device1.Disconnect calls
	notifyFail  bool                     // GattCharacteristic1.StartNotify fails

	exportMu sync.Mutex // godbus's Export is not safe for concurrent use, which concurrent connects make
}

const fakeAdapter = dbus.ObjectPath("/org/bluez/hci0")

func startFakeBlueZ(t *testing.T, addr string, monitors bool) *fakeBlueZ {
	t.Helper()
	bus, err := dbus.Connect(addr)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeBlueZ{t: t, bus: bus, monitors: monitors, powered: true, devices: map[dbus.ObjectPath]bool{}}
	bus.Export(fakeRoot{f}, "/", ifObjManager)
	bus.Export(fakeProps{f}, fakeAdapter, ifProps)
	bus.Export(fakeAdapterIf{f}, fakeAdapter, ifAdapter)
	if monitors {
		bus.Export(fakeMonitorMgr{f}, fakeAdapter, ifMonitorManager)
	}
	if r, err := bus.RequestName(busName, dbus.NameFlagDoNotQueue); err != nil || r != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("request name: %v %v", r, err)
	}
	// Like bluetoothd, announce the adapter after taking the name.
	bus.Emit("/", ifObjManager+".InterfacesAdded", fakeAdapter, map[string]map[string]dbus.Variant{ifAdapter: {
		"Address": dbus.MakeVariant("00:11:22:33:44:55"), "Powered": dbus.MakeVariant(true)}})
	return f
}

func (f *fakeBlueZ) calls() (starts, stops int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.starts, f.stops
}

// setWedged makes StartDiscovery stop answering, or answer again (the calls waiting so far reply then, too
// late for the caller).
func (f *fakeBlueZ) setWedged(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if on && f.wedge == nil {
		f.wedge = make(chan struct{})
	} else if !on && f.wedge != nil {
		close(f.wedge)
		f.wedge = nil
	}
}

const fakeDevice = fakeAdapter + "/dev_AA_BB_CC_DD_EE_FF"

// advertise reports an advertisement from one device, as BlueZ does during discovery.
func (f *fakeBlueZ) advertise() { f.advertiseFrom(fakeDevice, -60) }

// advertiseFrom reports an advertisement: InterfacesAdded the first time BlueZ sees a device, as it creates
// its object then, and PropertiesChanged afterwards.
func (f *fakeBlueZ) advertiseFrom(p dbus.ObjectPath, rssi int16) {
	addr := strings.ReplaceAll(strings.TrimPrefix(string(p), string(fakeAdapter)+"/dev_"), "_", ":")
	props := map[string]dbus.Variant{"Address": dbus.MakeVariant(addr), "RSSI": dbus.MakeVariant(rssi)}
	f.mu.Lock()
	known := f.devices[p]
	f.devices[p] = true
	f.mu.Unlock()
	if known {
		f.bus.Emit(p, ifProps+".PropertiesChanged", ifDevice, props, []string{})
		return
	}
	f.export(p)
	f.bus.Emit("/", ifObjManager+".InterfacesAdded", p, map[string]map[string]dbus.Variant{ifDevice: props})
}

// removeDevice drops a device, as BlueZ does when it has not seen one for a while.
func (f *fakeBlueZ) removeDevice(p dbus.ObjectPath) {
	f.mu.Lock()
	delete(f.devices, p)
	f.mu.Unlock()
	f.bus.Emit("/", ifObjManager+".InterfacesRemoved", p, []string{ifDevice})
}

func (f *fakeBlueZ) state() (powered, discovering bool, registered int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.powered, f.discovering, f.registered
}

func (f *fakeBlueZ) setPowered(on bool) {
	f.mu.Lock()
	f.powered = on
	if !on {
		f.discovering = false
	}
	f.mu.Unlock()
	f.bus.Emit(fakeAdapter, ifProps+".PropertiesChanged", ifAdapter,
		map[string]dbus.Variant{"Powered": dbus.MakeVariant(on)}, []string{})
}

type fakeRoot struct{ f *fakeBlueZ }

func (r fakeRoot) GetManagedObjects() (map[dbus.ObjectPath]map[string]map[string]dbus.Variant, *dbus.Error) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	objs := map[dbus.ObjectPath]map[string]map[string]dbus.Variant{fakeAdapter: {ifAdapter: {
		"Address": dbus.MakeVariant("00:11:22:33:44:55"), "Powered": dbus.MakeVariant(r.f.powered)}}}
	for p, connected := range r.f.hid {
		objs[p] = map[string]map[string]dbus.Variant{ifDevice: {
			"Address": dbus.MakeVariant("F2:22:26:24:29:82"), "AddressType": dbus.MakeVariant("random"),
			"Bonded": dbus.MakeVariant(true), "Connected": dbus.MakeVariant(connected),
			"UUIDs": dbus.MakeVariant([]string{"0000180f-0000-1000-8000-00805f9b34fb", hidUUID})}}
	}
	return objs, nil
}

// addHID adds a bonded HID device, connected or not.
func (f *fakeBlueZ) addHID(p dbus.ObjectPath, connected bool) {
	f.mu.Lock()
	if f.hid == nil {
		f.hid = map[dbus.ObjectPath]bool{}
	}
	f.hid[p] = connected
	f.mu.Unlock()
	f.exportMu.Lock()
	defer f.exportMu.Unlock()
	f.bus.Export(fakeHIDProps{f, p}, p, ifProps)
}

// fakeHIDProps are a HID device's properties; only Connected is read.
type fakeHIDProps struct {
	f *fakeBlueZ
	p dbus.ObjectPath
}

func (h fakeHIDProps) Get(iface, name string) (dbus.Variant, *dbus.Error) {
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	switch name {
	case "Connected":
		return dbus.MakeVariant(h.f.hid[h.p]), nil
	case "Bonded":
		return dbus.MakeVariant(true), nil
	}
	return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.InvalidArgs", nil)
}

type fakeProps struct{ f *fakeBlueZ }

func (p fakeProps) Get(iface, name string) (dbus.Variant, *dbus.Error) {
	p.f.mu.Lock()
	hung := p.f.hung
	p.f.mu.Unlock()
	if hung != nil {
		<-hung
	}
	p.f.mu.Lock()
	defer p.f.mu.Unlock()
	switch name {
	case "Address":
		return dbus.MakeVariant("00:11:22:33:44:55"), nil
	case "Powered":
		return dbus.MakeVariant(p.f.powered), nil
	case "SupportedFeatures":
		if p.f.offload {
			return dbus.MakeVariant([]string{"controller-patterns"}), nil
		}
		if p.f.monitors {
			return dbus.MakeVariant([]string{}), nil
		}
	}
	return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.InvalidArgs", nil)
}

func (p fakeProps) Set(iface, name string, v dbus.Variant) *dbus.Error {
	p.f.mu.Lock()
	hung, onOff, powerErr, powerOnErr := p.f.hung, p.f.onPowerOff, p.f.powerErr, p.f.powerOnErr
	p.f.mu.Unlock()
	if hung != nil {
		<-hung
	}
	if name == "Powered" {
		if v.Value() != true && powerErr != nil {
			if onOff != nil {
				onOff()
			}
			return powerErr
		}
		if v.Value() == true && powerOnErr != nil {
			return powerOnErr
		}
		if v.Value() != true && onOff != nil {
			onOff()
		}
		go p.f.setPowered(v.Value() == true)
	}
	return nil
}

type fakeAdapterIf struct{ f *fakeBlueZ }

func (a fakeAdapterIf) SetDiscoveryFilter(f map[string]dbus.Variant) *dbus.Error {
	a.f.mu.Lock()
	a.f.dupData = f["DuplicateData"].Value() == true
	a.f.rssi, _ = f["RSSI"].Value().(int16)
	onFilter, dup := a.f.onFilter, a.f.dupData
	a.f.mu.Unlock()
	if onFilter != nil {
		onFilter(dup)
	}
	return nil
}

// ConnectDevice creates and connects a device BlueZ has no object for.
func (a fakeAdapterIf) ConnectDevice(props map[string]dbus.Variant) (dbus.ObjectPath, *dbus.Error) {
	addr, _ := props["Address"].Value().(string)
	p := fakeAdapter + dbus.ObjectPath("/dev_"+strings.ReplaceAll(addr, ":", "_"))
	a.f.mu.Lock()
	a.f.connects = append(a.f.connects, "ConnectDevice")
	known := a.f.devices[p]
	a.f.mu.Unlock()
	if known {
		return "", dbus.NewError("org.bluez.Error.AlreadyExists", nil)
	}
	a.f.advertiseFrom(p, -60)
	d := fakeDeviceIf{a.f, p}
	return p, d.connected()
}

// hideDevice creates a device object without announcing it, as when the signal is still on its way.
func (f *fakeBlueZ) hideDevice(p dbus.ObjectPath) {
	f.mu.Lock()
	f.devices[p] = true
	f.mu.Unlock()
	f.export(p)
}

func (f *fakeBlueZ) export(p dbus.ObjectPath) {
	f.exportMu.Lock()
	defer f.exportMu.Unlock()
	f.bus.Export(fakeDeviceIf{f, p}, p, ifDevice)
}

func (f *fakeBlueZ) connectCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.connects...)
}

func (a fakeAdapterIf) StartDiscovery() *dbus.Error {
	a.f.mu.Lock()
	a.f.starts++
	wedge := a.f.wedge
	a.f.mu.Unlock()
	if wedge != nil {
		<-wedge
	}
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	if a.f.startErr != nil {
		return a.f.startErr
	}
	if !a.f.powered {
		return dbus.NewError("org.bluez.Error.NotReady", nil)
	}
	a.f.discovering = true
	return nil
}

func (a fakeAdapterIf) StopDiscovery() *dbus.Error {
	a.f.mu.Lock()
	a.f.discovering = false
	a.f.stops++
	a.f.mu.Unlock()
	return nil
}

// RemoveDevice drops the device and its bond; a connected one is disconnected first, with the same signal as
// any other loss of the link.
func (a fakeAdapterIf) RemoveDevice(p dbus.ObjectPath) *dbus.Error {
	a.f.mu.Lock()
	known := a.f.devices[p]
	a.f.mu.Unlock()
	if !known {
		return dbus.NewError("org.bluez.Error.DoesNotExist", nil)
	}
	a.f.bus.Emit(p, ifProps+".PropertiesChanged", ifDevice, map[string]dbus.Variant{
		"Connected": dbus.MakeVariant(false), "ServicesResolved": dbus.MakeVariant(false)}, []string{})
	a.f.removeDevice(p)
	return nil
}

type fakeDeviceIf struct {
	f *fakeBlueZ
	p dbus.ObjectPath
}

// Connect announces the connection and its resolved services before replying, as BlueZ does.
func (d fakeDeviceIf) Connect() *dbus.Error {
	d.f.mu.Lock()
	d.f.connects = append(d.f.connects, "Connect")
	d.f.mu.Unlock()
	return d.connected()
}

func (d fakeDeviceIf) connected() *dbus.Error {
	d.f.mu.Lock()
	d.f.scanning = append(d.f.scanning, d.f.discovering || d.f.registered > 0)
	hold := d.f.hold
	d.f.mu.Unlock()
	if hold != nil {
		<-hold
	}
	d.f.mu.Lock()
	fail := d.f.connectFail
	drop := d.f.dropLinks > 0
	if drop {
		d.f.dropLinks--
	}
	d.f.mu.Unlock()
	if fail {
		return dbus.NewError("org.bluez.Error.Failed", []any{"le-connection-abort-by-local"})
	}
	if drop {
		d.f.bus.Emit(d.p, ifProps+".PropertiesChanged", ifDevice, map[string]dbus.Variant{
			"Connected": dbus.MakeVariant(true)}, []string{})
		go func() {
			time.Sleep(20 * time.Millisecond)
			d.f.bus.Emit(d.p, ifProps+".PropertiesChanged", ifDevice, map[string]dbus.Variant{
				"Connected": dbus.MakeVariant(false)}, []string{})
		}()
		return nil
	}
	d.f.bus.Emit(d.p, ifProps+".PropertiesChanged", ifDevice, map[string]dbus.Variant{
		"Connected": dbus.MakeVariant(true), "ServicesResolved": dbus.MakeVariant(true)}, []string{})
	return nil
}

// Disconnect announces the link going down before replying, as BlueZ does.
func (d fakeDeviceIf) Disconnect() *dbus.Error {
	d.f.mu.Lock()
	d.f.disconnects++
	d.f.mu.Unlock()
	d.f.bus.Emit(d.p, ifProps+".PropertiesChanged", ifDevice, map[string]dbus.Variant{
		"Connected": dbus.MakeVariant(false), "ServicesResolved": dbus.MakeVariant(false)}, []string{})
	return nil
}

func (f *fakeBlueZ) disconnectCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.disconnects
}

// fakeChar is a characteristic of fakeDevice, with value handle fakeCharHandle (see charValueHandle).
const (
	fakeChar       = fakeDevice + "/service000a/char000b"
	fakeCharHandle = 0x0c
)

type fakeCharIf struct {
	f *fakeBlueZ
	p dbus.ObjectPath
}

func (f *fakeBlueZ) exportChar(p dbus.ObjectPath) {
	f.exportMu.Lock()
	defer f.exportMu.Unlock()
	f.bus.Export(fakeCharIf{f, p}, p, ifChar)
}

// StartNotify reports the first value before replying, so that the adapter handles the value before the
// caller sees the reply: the two reach it on different goroutines, and on a real bus either can come first.
func (c fakeCharIf) StartNotify() *dbus.Error {
	c.f.mu.Lock()
	fail := c.f.notifyFail
	c.f.mu.Unlock()
	if fail {
		return dbus.NewError("org.bluez.Error.Failed", []any{"Not supported"})
	}
	c.f.bus.Emit(c.p, ifProps+".PropertiesChanged", ifChar, map[string]dbus.Variant{
		"Value": dbus.MakeVariant([]byte{1})}, []string{})
	time.Sleep(20 * time.Millisecond)
	return nil
}

func (c fakeCharIf) StopNotify() *dbus.Error { return nil }

type fakeMonitorMgr struct{ f *fakeBlueZ }

// RegisterMonitor reads the application's objects as BlueZ does and counts the valid monitors.
func (m fakeMonitorMgr) RegisterMonitor(sender dbus.Sender, root dbus.ObjectPath) *dbus.Error {
	m.f.mu.Lock()
	already := m.f.registered > 0
	m.f.mu.Unlock()
	if already {
		return dbus.NewError("org.bluez.Error.AlreadyExists", []any{"Already Exists"})
	}
	var objs map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	if err := m.f.bus.Object(string(sender), root).Call(ifObjManager+".GetManagedObjects", 0).Store(&objs); err != nil {
		return dbus.NewError("org.bluez.Error.Failed", []any{err.Error()})
	}
	n, quiet := 0, true
	for _, ifs := range objs {
		var ps []orPattern
		if p, ok := ifs[ifMonitor]["Patterns"]; ok && p.Store(&ps) == nil && len(ps) > 0 && len(ps) <= 7 {
			n++
			for _, p := range ps {
				quiet = quiet && p.Type == 0xff && strings.HasPrefix(string(p.Content), "\xff\xffbtproxy")
			}
		}
	}
	m.f.mu.Lock()
	m.f.registered, m.f.quietMons, m.f.monSender = n, quiet && n > 0, string(sender)
	m.f.mu.Unlock()
	return nil
}

// UnregisterMonitor tells each monitor it is released, as BlueZ does, without waiting for an answer.
func (m fakeMonitorMgr) UnregisterMonitor(dbus.ObjectPath) *dbus.Error {
	m.f.mu.Lock()
	hung := m.f.hung
	m.f.mu.Unlock()
	if hung != nil {
		<-hung
	}
	m.f.releaseMonitors()
	return nil
}

func (f *fakeBlueZ) releaseMonitors() {
	f.mu.Lock()
	n, sender := f.registered, f.monSender
	f.registered = 0
	f.mu.Unlock()
	for i := 0; i < n; i++ {
		f.bus.Object(sender, monitorPath(i)).Go(ifMonitor+".Release", dbus.FlagNoReplyExpected, nil)
	}
}

// startBus runs a private dbus-daemon and points the system bus address at it.
func startBus(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("dbus-daemon"); err != nil {
		t.Skip("dbus-daemon not installed")
	}
	cmd := exec.Command("dbus-daemon", "--session", "--nofork", "--print-address=1")
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	addr, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	addr = strings.TrimSpace(addr)
	t.Setenv("DBUS_SYSTEM_BUS_ADDRESS", addr)
	os.Unsetenv("DBUS_STARTER_ADDRESS")
	return addr
}

func statusIs(a *Adapter, state ble.ScanState, mode ble.ScanMode) func() bool {
	return func() bool { return a.ScanStatus() == ble.ScanStatus{State: state, Mode: mode} }
}
