package main

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"path"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/yuzi-co/btproxy/internal/api"
	"github.com/yuzi-co/btproxy/internal/ble"
	"github.com/yuzi-co/btproxy/internal/ui"
)

// The settings table describes every flag once: flag registration, the settings file (-config, a flat JSON
// object of flag values, {"name": "btproxy-office", ...}), the settings page (-ui) and README's flag table
// (readme_test.go) all derive from it. Flags given on the command line override the settings file; the
// settings page edits it and restarts the proxy.

// setting is one flag.
type setting struct {
	name  string
	def   any    // the default; its type (string, bool, int or time.Duration) is the flag's
	usage string // the -h text; the backends the setting is for are appended
	goos  string // registered on this OS only; "" for all

	// The settings file and page hold the settings with a section; the others are for the command line only.
	section     string
	label, help string
	kind        ui.Kind // Select or Secret; Bool and Number follow def
	options     []string
	backend     string               // shown only with these comma-separated backends; "" for all
	readOnly    string               // why the page shows it locked: only the settings file or the command line change it
	check       func(v string) error // validation on the page beyond what the type needs

	// README's flag table.
	doc        string // the meaning column; the usage when ""
	docDefault string // the default column, where the default differs by OS or needs words
	docWith    string // the flag whose row this one shares
}

// settingsTable lists the flags in the order of the settings page and README. It is a function because some
// defaults are only known at run time.
func settingsTable() []setting {
	host, _ := os.Hostname()
	return []setting{
		{name: "name", def: "btproxy-" + strings.ToLower(strings.Split(host, ".")[0]),
			usage: "node name shown in Home Assistant", section: "Device", label: "Name",
			help: "Node name in Home Assistant: lower case, digits and dashes.", check: checkName,
			doc: "node name", docDefault: "`btproxy-<hostname>`"},
		{name: "friendly-name", def: "", usage: "friendly name (default: the node name)",
			section: "Device", label: "Friendly name", check: checkText, doc: "friendly name", docDefault: "the name"},
		{name: "area", def: "", usage: "suggested area", section: "Device", label: "Suggested area", check: checkText},
		{name: "mac", def: "",
			usage:   "MAC reported as the device's unique id (default: first network interface; further adapters: their own address)",
			section: "Device", label: "MAC (unique id)", help: "Home Assistant keys the device on it. Empty: detected.",
			check: checkMAC, doc: "unique id Home Assistant keys the device on",
			docDefault: "first interface MAC that is neither locally administered nor a hypervisor's"},
		{name: "bt-mac", def: "",
			usage:   "Bluetooth address reported to Home Assistant, which tells proxies apart by it, for an adapter that reads 00:00:00:00:00:00 (default: the adapter's; further adapters: their own)",
			section: "Device", label: "Bluetooth address", help: "Home Assistant tells proxies apart by it. Empty: the adapter's.",
			check: checkBTMAC, doc: "Bluetooth address reported to Home Assistant, for an adapter without one",
			docDefault: "the adapter's"},
		{name: "update-check", def: true,
			usage:   "show the latest btproxy version in Home Assistant: from GitHub on Windows, from the apt or opkg package lists on Linux",
			section: "Device", label: "Check for updates",
			help: "Windows asks GitHub daily; Linux reads what apt update or opkg update downloaded.",
			doc:  "see [Updates](#updates)"},
		{name: "listen", def: ":6053",
			usage:   "API listen address; with several adapters, the first of consecutive ports, or a comma-separated list",
			section: "Network", label: "API listen address", help: "Host and port, such as :6053.", check: checkListen,
			doc: "API address; see [several adapters](#several-adapters)"},
		{name: "mdns", def: true, usage: "advertise the API over mDNS so Home Assistant discovers it",
			section: "Network", label: "Advertise over mDNS", doc: "advertise over mDNS"},
		{name: "mdns-iface", def: "",
			usage:   "comma-separated interfaces to advertise on (default: all with IPv4, except container, VM and VPN ones)",
			section: "Network", label: "mDNS interfaces", help: "Comma-separated. Empty: all with IPv4.", check: checkIfaces,
			doc: "comma-separated, see [mDNS](#mdns)", docDefault: "all up IPv4 interfaces except container, VM, VPN"},
		{name: "metrics", def: "", usage: "serve Prometheus metrics at /metrics on this address, such as :9101; no password",
			section: "Network", label: "Metrics address",
			help:  "Prometheus /metrics, such as :9101. No password: keep it on a trusted network. Empty turns it off.",
			check: checkMetrics, doc: "Prometheus metrics address, see [Metrics](#metrics)"},
		{name: "encryption-key", def: "",
			usage:   "API encryption key, base64 of 32 bytes as in ESPHome's api: encryption: key: (visible in ps; prefer -encryption-key-file or $BTPROXY_ENCRYPTION_KEY)",
			section: "Network", label: "API encryption key", kind: ui.Secret,
			help: "Base64 of 32 bytes, as in ESPHome's api: encryption: key:. Empty: no encryption.", check: checkKey,
			doc: "see [Encryption](#encryption); also `$BTPROXY_ENCRYPTION_KEY`"},
		{name: "encryption-key-file", def: "", usage: "file holding the API encryption key", docWith: "encryption-key"},
		{name: "encryption-provision", def: false,
			usage:   "let Home Assistant set the API encryption key, and change or clear it; it goes to -encryption-key-file, else the settings file",
			section: "Network", label: "Let Home Assistant set the encryption key",
			help: "Home Assistant then sets a key when it connects, and the proxy restarts with encryption.",
			doc:  "let Home Assistant set the key; see [Encryption](#encryption)"},
		{name: "backend", def: defaultBackend,
			usage: "Bluetooth backend: auto (kernel, or bluez while bluetoothd runs), kernel or bluez on Linux, winrt on Windows, or fake",
			doc:   "`auto`, `kernel`, `bluez`, `winrt` or `fake`; see [Backends](#backends)", docDefault: "`auto`, `winrt` on Windows, `kernel` in `nobluez` builds"},
		{name: "connections", def: 3, usage: "maximum simultaneous peripheral connections",
			section: "Bluetooth", label: "Connection slots", check: checkConnections, doc: "connection slots per adapter"},
		{name: "scan-mode", def: "active",
			usage:   "scanner mode: active or passive (Linux: needs kernel 5.10+, on bluez also bluetoothd --experimental, else active)",
			section: "Bluetooth", label: "Scan mode", kind: ui.Select, options: []string{"active", "passive"},
			doc: "`active` or `passive`"},
		{name: "adv-allow", def: "",
			usage:   "forward only advertisements matching one of these comma-separated entries: MAC, OUI or prefix (AA:BB:CC, AA:BB:CC:DD:*), uuid:fe95, mfr:0x004c, ibeacon:<uuid>[:major:minor], eddystone:<hex>, altbeacon:<hex> (default: all)",
			section: "Bluetooth", label: "Forward only advertisements from",
			help: "Comma-separated MACs, prefixes (AA:BB:CC), uuid:fe95, mfr:0x004c or ibeacon:<uuid>. Empty: all.", check: checkAdvAllow,
			doc: "see [Advertisement filter](#advertisement-filter)"},
		{name: "adv-deny", def: "", usage: "drop advertisements matching one of these entries (as -adv-allow; deny wins)",
			section: "Bluetooth", label: "Drop advertisements from", help: "As above; deny wins.", check: checkAdvDeny,
			docWith: "adv-allow"},
		{name: "adv-deny-random", def: false,
			usage:   "drop advertisements from private (resolvable and non-resolvable) random addresses, phones included",
			section: "Bluetooth", label: "Drop advertisements from random addresses (phones)", docWith: "adv-allow"},
		{name: "ble-adv", def: false,
			usage:   "send BLE advertisements for Home Assistant's ble_adv integration, which drives lamps and fans with a copied remote-control packet; needs CAP_NET_RAW",
			section: "Bluetooth", label: "Send BLE advertisements for Home Assistant (ble_adv)",
			help:    "Offers the adv_svc services Home Assistant's ble_adv integration calls to replay a remote-control packet. Use with an encryption key.",
			backend: "kernel",
			doc:     "send advertisements for Home Assistant's `ble_adv` integration; see [BLE advertisements for ble_adv](#ble-advertisements-for-ble_adv)"},
		{name: "scan-pause-on-connect", def: true, usage: "stop scanning while a connection is being made, like ESPHome",
			section: "Bluetooth", label: "Pause scanning while connecting", backend: "bluez,kernel,winrt",
			doc: "stop scanning while connecting; see [Scan pause and connect retries](#scan-pause-and-connect-retries)"},
		{name: "connect-retries", def: 3,
			usage:   "retry a connect that fails at once on the radio (HCI 0x3e) or loses the link right after, this many times, 0 to disable",
			section: "Bluetooth", label: "Connect retries on radio failures", backend: "bluez,kernel,winrt",
			doc: "retries of a connect that fails at once on the radio or loses the link right after; `0` disables"},
		{name: "connect-retry-delay", def: time.Second,
			usage:   "wait before the first connect retry, doubling before each further one",
			section: "Bluetooth", label: "Wait before the first connect retry", backend: "bluez,kernel,winrt",
			help: "Such as 1s; doubles before each further retry.", check: checkDelay,
			doc: "wait before the first connect retry; doubles before each further one"},
		{name: "conn-interval", def: "",
			usage:   "hold each connection at this LE connection interval, or a range such as 7.5ms-15ms, in steps of 1.25ms from 7.5ms to 4s, instead of the one the device asks for (default: the device's)",
			section: "Bluetooth", label: "Connection interval", backend: "bluez,kernel,winrt", check: checkConnInterval,
			help:       "Such as 7.5ms, or a range such as 7.5ms-15ms. Empty: as the device asks.",
			doc:        "hold connections at this interval, such as `7.5ms`; see [Connection parameters](#connection-parameters)",
			docDefault: "the device's"},
		{name: "conn-latency", def: 0, usage: "with -conn-interval: peripheral latency, the connection events a device may skip, up to 499",
			section: "Bluetooth", label: "Peripheral latency", backend: "bluez,kernel,winrt", check: checkConnLatency,
			docWith: "conn-interval"},
		{name: "conn-supervision-timeout", def: 4 * time.Second,
			usage:   "with -conn-interval: supervision timeout, in steps of 10ms from 100ms to 32s, and more than twice the interval times 1 + latency",
			section: "Bluetooth", label: "Supervision timeout", backend: "bluez,kernel,winrt", check: checkSupervisionTimeout,
			help: "Such as 4s; more than twice the interval times 1 + latency.", docWith: "conn-interval"},
		{name: "conn-devices", def: "",
			usage:   "with -conn-interval: only for these comma-separated devices, MAC or prefix as for -adv-allow (default: all)",
			section: "Bluetooth", label: "Connection parameters for", backend: "bluez,kernel,winrt", check: checkConnDevices,
			help: "Comma-separated MACs or prefixes (AA:BB:CC). Empty: all devices.", docWith: "conn-interval"},
		{name: "adapter", def: "hci0", usage: "Bluetooth adapter, or a comma-separated list served as one device each; adapters joined with + are pooled into one device",
			section: "Linux", label: "Adapters", backend: "bluez,kernel",
			help: "Comma-separated for a device each, such as hci0,hci1; joined with + for one device, such as hci0+hci1.",
			doc:  "adapter, or comma-separated list; join with + to pool, see [several adapters](#several-adapters)"},
		{name: "agent", def: true, usage: "register a BlueZ pairing agent",
			section: "Linux", label: "Register a pairing agent", backend: "bluez"},
		{name: "raw-adverts", def: "auto", usage: "read advertisements from the HCI monitor: auto, on or off; needs CAP_NET_RAW",
			section: "Linux", label: "Raw advertisements from the HCI monitor", kind: ui.Select, backend: "bluez",
			options: []string{"auto", "on", "off"},
			doc:     "`auto`, `on`, `off`: use the HCI monitor, see [Advertisements](#advertisements)"},
		{name: "stall-timeout", def: 3 * time.Minute,
			usage:   "restart scanning after this long without advertisements, 0 to disable; on bluez in active mode only",
			section: "Linux", label: "Restart scanning after silence", backend: "bluez,kernel", help: "Such as 3m; 0 disables.",
			doc:        "restart scanning after this long without advertisements; `0` disables; on bluez in active mode only",
			docDefault: "`3m`"},
		{name: "bluetoothd-restart", def: "",
			usage:   "shell command that restarts bluetoothd when scanning keeps stalling or it stops answering",
			section: "Linux", label: "bluetoothd restart command", backend: "bluez", readOnly: "Runs a shell command",
			doc: "command run when `bluetoothd` hangs, such as `\"/etc/init.d/bluetoothd restart\"` or `\"systemctl restart bluetooth\"`"},
		{name: "usb-reset", def: false, usage: "reset the adapter's USB device when nothing else brings scanning back",
			section: "Linux", label: "Reset the USB device when nothing else brings scanning back", backend: "bluez,kernel",
			doc: "reset the adapter's USB device when nothing else brings scanning back; see [Hangs and recovery](#hangs-and-recovery)"},
		{name: "avoid-wifi", def: "",
			usage:   "keep connections off the BLE data channels these comma-separated 2.4 GHz Wi-Fi channels overlap: a channel number, or centre/width in MHz such as 2447/40",
			section: "Linux", label: "Avoid Wi-Fi channels", backend: "bluez,kernel", check: checkAvoidWiFi,
			help: "Wi-Fi next to the adapter: a channel such as 6, or centre/width in MHz such as 2447/40. Empty: none.",
			doc:  "keep connections off the BLE channels these Wi-Fi channels overlap; see [Wi-Fi next to the adapter](#wi-fi-next-to-the-adapter)"},
		{name: "bond-dir", def: "/etc/btproxy", usage: "directory for the keys of bonded devices",
			section: "Linux", label: "Directory for bonded devices' keys", backend: "kernel", check: checkBondDir,
			help:     "Bonds already in the old directory stay there, so devices may need pairing again.",
			readOnly: "The proxy creates this directory and writes to it", doc: "keys of bonded devices"},
		{name: "config", def: defaultConfig,
			usage: "settings file (flat JSON of flag values); flags on the command line override it, the settings page saves it",
			doc:   "settings file", docDefault: "Windows: `%LOCALAPPDATA%\\btproxy\\config.json`"},
		{name: "ui", def: defaultUI,
			usage:      "serve the settings page on this address, such as :8080 (needs -ui-password, except on loopback on Windows)",
			doc:        "settings page address; needs a password, see [Settings page](#settings-page)",
			docDefault: "Windows: 127.0.0.1, free port"},
		{name: "ui-password", def: "",
			usage: "settings page password, any user name (prefer -ui-password-file or $BTPROXY_UI_PASSWORD)",
			doc:   "settings page password; also `$BTPROXY_UI_PASSWORD`"},
		{name: "ui-password-file", def: "", usage: "file holding the settings page password", docWith: "ui-password"},
		{name: "ha-controls", def: true,
			usage: "offer the Scanning switch and the restart buttons in Home Assistant; off when the host that runs btproxy has its own controls",
			doc:   "offer the Scanning switch and the restart buttons in Home Assistant; `false` when the host that runs btproxy controls it"},
		{name: "status-file", def: "",
			usage: "write the status, as the settings page shows it, to this file as JSON every 5 s; removed on exit",
			doc:   "status as JSON, for scripts and the LuCI page; see [Status file](#status-file)"},
		{name: "debug", def: false, usage: "debug logging", section: "Logging", label: "Debug logging"},
		{name: "tray", def: defaultTray(), usage: "show a tray icon (Windows; default: when there is no console)",
			goos: "windows", doc: "Windows tray icon", docDefault: "on when there is no console"},
		{name: "log-file", def: "",
			usage: `log file (Windows; default: %LOCALAPPDATA%\btproxy\btproxy.log when there is no console to log to)`,
			goos:  "windows", doc: "also log to this file (Windows)"},
		{name: "service", def: "",
			usage: "install, update or uninstall: register btproxy as a Windows service with the other flags given, replace the service's copy with this executable, or remove it (elevated prompt)",
			goos:  "windows", doc: "`install`, `update` or `uninstall` the Windows service, see [Windows service](docs/windows.md#windows-service)"},
		{name: "service-user", def: "", usage: "with -service install: the user (SID) who may start and stop the service from the tray; default: who installs it",
			goos: "windows", docWith: "service"},
		{name: "setup", def: "",
			usage: "install or uninstall: copy btproxy to the Programs folder for this user, with a Start menu shortcut, an entry in Installed apps and Start with Windows, or remove that",
			goos:  "windows", doc: "`install` or `uninstall` btproxy for this user, see [Installing](docs/windows.md#installing)"},
	}
}

// here tells whether the setting is a flag on this OS.
func (s setting) here() bool { return s.goos == "" || s.goos == runtime.GOOS }

// onPage tells whether the setting is in the settings file and on the settings page.
func (s setting) onPage() bool { return s.section != "" && s.here() }

// onPageFor tells whether the settings page shows the setting with backend: the encryption settings only in a
// build with encryption.
func (s setting) onPageFor(backend string) bool {
	return s.onPage() && s.forBackend(backend) && !(strings.HasPrefix(s.name, "encryption-") && !api.Encryption)
}

// forBackend tells whether the setting applies to backend.
func (s setting) forBackend(backend string) bool {
	return s.backend == "" || slices.Contains(strings.Split(s.backend, ","), backend)
}

// pageKind is how the settings page edits the setting.
func (s setting) pageKind() ui.Kind {
	switch s.def.(type) {
	case bool:
		return ui.Bool
	case int:
		return ui.Number
	}
	return s.kind
}

// flagUsage is the -h text, naming the backends the setting is for.
func (s setting) flagUsage() string {
	if s.backend == "" {
		return s.usage
	}
	return s.usage + " (" + backendNote(s.backend) + ")"
}

// backendNote names the backends a setting is for, as "bluez and kernel backends".
func backendNote(backend string) string {
	bs := strings.Split(backend, ",")
	if len(bs) == 1 {
		return bs[0] + " backend"
	}
	return strings.Join(bs[:len(bs)-1], ", ") + " and " + bs[len(bs)-1] + " backends"
}

// checkType checks a value of the settings page the way the flag's type would, plus the choice of a Select.
func (s setting) checkType(v string) error {
	switch s.def.(type) {
	case bool:
		_, err := strconv.ParseBool(v)
		return err
	case int:
		n, err := strconv.Atoi(v)
		if err == nil && n < 0 {
			return errors.New("out of range")
		}
		return err
	case time.Duration:
		_, err := time.ParseDuration(v)
		return err
	}
	if s.kind == ui.Select && !slices.Contains(s.options, v) {
		return fmt.Errorf("one of %s", strings.Join(s.options, ", "))
	}
	return nil
}

func checkText(v string) error {
	if strings.ContainsFunc(v, unicode.IsControl) {
		return errors.New("control characters are not allowed")
	}
	return nil
}

func checkName(v string) error {
	if v == "" {
		return errors.New("required")
	}
	return checkText(v)
}

func checkMAC(v string) error {
	if v == "" {
		return nil
	}
	if hw, err := net.ParseMAC(v); err != nil || len(hw) != 6 {
		return errors.New("not a MAC such as AA:BB:CC:DD:EE:FF")
	}
	return nil
}

// checkBondDir refuses a relative -bond-dir, which would follow the working directory. The kernel backend, the
// one that uses it, is Linux only, so the path is a slash-separated one on every OS.
func checkBondDir(v string) error {
	if !path.IsAbs(v) {
		return errors.New("not an absolute path")
	}
	return nil
}

// parseBTMAC reads -bt-mac; "" is 0, for the adapter's own address. All zeros, the address -bt-mac is there to
// replace, is refused rather than taken as unset.
func parseBTMAC(v string) (uint64, error) {
	if v == "" {
		return 0, nil
	}
	m, err := ble.ParseMAC(v)
	if err != nil {
		return 0, errors.New("not a MAC such as AA:BB:CC:DD:EE:FF")
	}
	if m == 0 {
		return 0, errors.New("00:00:00:00:00:00 is no address; give the one to report")
	}
	return m, nil
}

func checkBTMAC(v string) error {
	_, err := parseBTMAC(v)
	return err
}

func checkListen(v string) error {
	for _, a := range strings.Split(v, ",") {
		_, port, err := net.SplitHostPort(strings.TrimSpace(a))
		if err != nil {
			return err
		}
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return errors.New("port must be 1 to 65535")
		}
	}
	return nil
}

func checkIfaces(v string) error {
	for _, n := range strings.Split(v, ",") {
		if n = strings.TrimSpace(n); n != "" {
			if _, err := net.InterfaceByName(n); err != nil {
				return fmt.Errorf("no interface %s", n)
			}
		}
	}
	return nil
}

func checkKey(v string) error {
	if v == "" {
		return nil
	}
	_, err := encryptionKey(v, "", "", false)
	return err
}

func checkAdvAllow(v string) error {
	_, err := ble.ParseAdvFilter(v, "", false)
	return err
}

func checkAdvDeny(v string) error {
	_, err := ble.ParseAdvFilter("", v, false)
	return err
}

func checkAvoidWiFi(v string) error {
	_, err := ble.ParseAvoidWiFi(v)
	return err
}

func checkConnections(v string) error {
	if n, _ := strconv.Atoi(v); n < 1 {
		return errors.New("out of range")
	}
	return nil
}

// The connection parameter checks take each field alone; validateSettings checks them together.

func checkConnInterval(v string) error {
	_, err := ble.ParseConnParams(v, 0, ble.SupervisionTimeout(ble.MaxSupervisionTimeout))
	return err
}

func checkConnLatency(v string) error {
	if n, _ := strconv.Atoi(v); n > ble.MaxConnLatency {
		return fmt.Errorf("at most %d", ble.MaxConnLatency)
	}
	return nil
}

func checkSupervisionTimeout(v string) error {
	d, _ := time.ParseDuration(v)
	_, err := ble.ParseConnParams("7.5ms", 0, d)
	return err
}

func checkConnDevices(v string) error {
	_, err := ble.ParseAddrList(v)
	return err
}

// connParams reads the connection parameter flags; nil without -conn-interval.
func connParams(interval, latency, timeout, devices string) (*ble.ConnParamsOverride, error) {
	n, err := strconv.Atoi(latency)
	if err != nil {
		return nil, fmt.Errorf("conn-latency: %w", err)
	}
	d, err := time.ParseDuration(timeout)
	if err != nil {
		return nil, fmt.Errorf("conn-supervision-timeout: %w", err)
	}
	p, err := ble.ParseConnParams(interval, n, d)
	if err != nil || p == nil {
		return nil, err
	}
	devs, err := ble.ParseAddrList(devices)
	if err != nil {
		return nil, err
	}
	return &ble.ConnParamsOverride{ConnParams: *p, Devices: devs}, nil
}

func checkDelay(v string) error {
	if d, _ := time.ParseDuration(v); d < 0 {
		return errors.New("out of range")
	}
	return nil
}

// registerFlags adds the table's flags for this OS to fs.
func registerFlags(fs *flag.FlagSet, table []setting) {
	for _, s := range table {
		if !s.here() {
			continue
		}
		switch d := s.def.(type) {
		case string:
			fs.String(s.name, d, s.flagUsage())
		case bool:
			fs.Bool(s.name, d, s.flagUsage())
		case int:
			fs.Int(s.name, d, s.flagUsage())
		case time.Duration:
			fs.Duration(s.name, d, s.flagUsage())
		default:
			panic(fmt.Sprintf("setting %s: default of type %T", s.name, d))
		}
	}
}

// pageSetting returns the setting the settings file and page may hold under name.
func pageSetting(table []setting, name string) (setting, bool) {
	for _, s := range table {
		if s.name == name && s.onPage() {
			return s, true
		}
	}
	return setting{}, false
}
