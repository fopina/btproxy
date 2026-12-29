package main

import (
	"errors"
	"flag"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yuzi-co/btproxy/internal/api"
	"github.com/yuzi-co/btproxy/internal/ble"
	"github.com/yuzi-co/btproxy/internal/fsx"
	"github.com/yuzi-co/btproxy/internal/logx"
	"github.com/yuzi-co/btproxy/internal/mdns"
	"github.com/yuzi-co/btproxy/internal/ui"
)

// app is the running proxy: its flags and settings as main, the settings page, the tray and a restart see them.
type app struct {
	fs         *flag.FlagSet
	table      []setting
	started    time.Time
	cmdline    map[string]bool // flags given on the command line
	configPath string          // "" without a settings file
	problems   problemWatch
	log        *logx.Logger
	logs       *api.Logs // what API clients that subscribe to logs get
	logPath    string    // the log file, if any (Windows)

	mu         sync.Mutex
	config     map[string]string // the settings file as loaded or last saved
	configErr  error
	nodes      []appNode
	blocked    []string // listen addresses that could not be bound yet
	responders []*mdns.Responder
	uiAddr     string // the settings page's address, once it serves
	uiToken    string

	statusMu   sync.Mutex
	statusPath string // -status-file while it is written, "" once removed

	stopOnce sync.Once
	exit     func(reason string, restart bool) // in place of exiting in stop; set by in-process tests
}

type appNode struct {
	index   int // in the planned nodes
	name    string
	adapter ble.Adapter
	addr    string // listen address
	srv     *api.Server
}

// newApp registers the table's flags on fs, parses args, applies the settings file and sets up logging. The
// app comes back even with an error, so that main can log it: a settings file that exists but cannot be used
// stops the proxy, since it may hold the encryption key. With flag.ContinueOnError, a parse error comes
// back before logging is set up.
func newApp(fs *flag.FlagSet, args []string) (*app, error) {
	a := &app{fs: fs, table: settingsTable(), started: time.Now(), cmdline: map[string]bool{},
		config: map[string]string{}}
	registerFlags(fs, a.table)
	if err := fs.Parse(args); err != nil {
		return a, err
	}
	fs.Visit(func(f *flag.Flag) { a.cmdline[f.Name] = true })
	settingsErr := a.loadSettings()
	setBackendOptions(a)
	setPlatformOptions(a)

	level := logx.LevelInfo
	if a.boolean("debug") {
		level = logx.LevelDebug
	}
	// Everything logged also goes to API clients that subscribe to logs, at the level each asks for.
	a.logs = &api.Logs{}
	a.problems.w, a.logPath = logOutput()
	a.log = logx.New(&a.problems, level, a.logs)
	return a, settingsErr
}

// flagValue is the string form of a flag's value, "" for a flag not registered on this OS.
func (a *app) flagValue(name string) string {
	if f := a.fs.Lookup(name); f != nil {
		return f.Value.String()
	}
	return ""
}

// get is a flag's value; the flag package's values all implement flag.Getter.
func (a *app) get(name string) any { return a.fs.Lookup(name).Value.(flag.Getter).Get() }

func (a *app) str(name string) string             { return a.get(name).(string) }
func (a *app) boolean(name string) bool           { return a.get(name).(bool) }
func (a *app) integer(name string) int            { return a.get(name).(int) }
func (a *app) duration(name string) time.Duration { return a.get(name).(time.Duration) }

// loadSettings reads the settings file and applies it to the flags not given on the command line. It returns
// an error if the file exists but cannot be read or parsed. Entries that cannot be applied only end up in
// configErr.
func (a *app) loadSettings() error {
	a.configPath = a.str("config")
	if a.configPath == "" {
		return nil
	}
	cfg, err := loadConfig(a.configPath)
	if err != nil {
		return err
	}
	a.config = cfg
	a.configErr = a.applyConfig(cfg)
	return nil
}

// loadConfig reads a settings file; a missing file is an empty configuration.
func loadConfig(path string) (map[string]string, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	m, err := parseConfig(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return m, nil
}

// saveConfig writes a settings file, which may hold the encryption key.
func saveConfig(path string, m map[string]string) error {
	if err := makeConfigDir(path); err != nil {
		return err
	}
	return writePrivate(path, formatConfig(m))
}

// writePrivate replaces a file through a temporary one, so a crash leaves the old one. It is readable by its
// owner only, set before anything is written. Both are synced, as a power cut on router flash can otherwise
// lose the new file and bring the proxy back with old settings or without its key.
func writePrivate(path string, b []byte) error {
	tmp := path + ".tmp"
	os.Remove(tmp) // left by a crash, possibly with other permissions
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	err = protectFile(tmp)
	if err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return fsx.SyncDir(filepath.Dir(path))
}

// applyConfig sets the flags named in cfg, except those given on the command line. Names that are not settings
// and values a flag rejects are errors; the other settings still apply. A key file or $BTPROXY_ENCRYPTION_KEY
// wins over the file's key, as the flag would.
func (a *app) applyConfig(cfg map[string]string) error {
	var errs []error
	for _, k := range slices.Sorted(maps.Keys(cfg)) {
		if _, ok := pageSetting(a.table, k); !ok {
			errs = append(errs, fmt.Errorf("unknown setting %q", k))
			continue
		}
		if a.cmdline[k] || k == "encryption-key" && a.keyElsewhere() {
			continue
		}
		if err := a.fs.Set(k, cfg[k]); err != nil {
			errs = append(errs, fmt.Errorf("setting %s: %w", k, err))
		}
	}
	return errors.Join(errs...)
}

func (a *app) keyElsewhere() bool {
	return a.cmdline["encryption-key-file"] || os.Getenv("BTPROXY_ENCRYPTION_KEY") != ""
}

// addNode adds the node with the planned index i once it serves, in its place among the others: one whose port
// was blocked comes in late.
func (a *app) addNode(i int, name string, adapter ble.Adapter, l net.Listener, srv *api.Server) {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := appNode{index: i, name: name, adapter: adapter, addr: l.Addr().String(), srv: srv}
	at, _ := slices.BinarySearchFunc(a.nodes, i, func(n appNode, i int) int { return n.index - i })
	a.nodes = slices.Insert(a.nodes, at, n)
}

// firstAdapter returns the adapter of the first planned node, nil until it serves.
func (a *app) firstAdapter() ble.Adapter {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.nodes) == 0 || a.nodes[0].index != 0 {
		return nil
	}
	return a.nodes[0].adapter
}

// envUI carries the settings page's address and token across a restart, so the open page finds it again.
const envUI = "BTPROXY_UI_STATE"

// startUI serves the settings page on addr. It needs a password, except with useToken (Windows) on a loopback
// address, where it asks for a token instead, which the tray icon's menu passes. The page can show and change
// the settings, so on loopback too it must keep out other local users.
func (a *app) startUI(addr, password string, useToken bool) error {
	token := ""
	if s := os.Getenv(envUI); s != "" {
		os.Unsetenv(envUI)
		if ad, t, ok := strings.Cut(s, " "); ok && addr != "" {
			addr, token = ad, t
		}
	}
	if addr == "" {
		return nil
	}
	if password == "" && !(useToken && loopbackAddr(addr)) {
		return fmt.Errorf("-ui %s needs a password: set -ui-password-file (or $BTPROXY_UI_PASSWORD, -ui-password)", addr)
	}
	if !useToken || password != "" {
		token = ""
	} else if token == "" {
		token = ui.RandomToken()
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	a.mu.Lock()
	a.uiAddr, a.uiToken = l.Addr().String(), token
	a.mu.Unlock()
	auth := "none"
	if password != "" {
		auth = "password"
	} else if token != "" {
		auth = "token"
	}
	a.log.Info("settings page", "listen", l.Addr().String(), "auth", auth)
	srv := ui.New(settingsPage{a}, ui.Options{Password: password, Token: token, Log: a.log})
	go srv.Serve(l)
	return nil
}

func loopbackAddr(addr string) bool {
	h, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// uiPassword picks the settings page password from the flag, a file or the environment.
func uiPassword(flagValue, file, env string) (string, error) {
	if flagValue != "" && file != "" {
		return "", errors.New("-ui-password and -ui-password-file are both set")
	}
	if file != "" {
		b, err := os.ReadFile(file)
		if err != nil {
			return "", err
		}
		if s := strings.TrimSpace(string(b)); s != "" {
			return s, nil
		}
		return "", fmt.Errorf("%s is empty", file)
	}
	if flagValue != "" {
		return flagValue, nil
	}
	return env, nil
}

// stop withdraws the mDNS advertisements and exits, as SIGTERM does; with restart it starts the proxy
// again with the same command line, which then reads the saved settings.
func (a *app) stop(reason string, restart bool) {
	a.stopOnce.Do(func() {
		if a.exit != nil {
			a.exit(reason, restart)
			return
		}
		log := a.log
		log.Info("stopping", "reason", reason)
		beforeExit()
		a.mu.Lock()
		rs := a.responders
		env := os.Environ()
		if a.uiAddr != "" {
			env = append(env, envUI+"="+a.uiAddr+" "+a.uiToken)
		}
		a.mu.Unlock()
		for _, r := range rs {
			r.Close()
		}
		a.removeStatus()
		serviceExit(restart) // a Windows service stops here, and the service control manager restarts it
		if restart {
			err := restartSelf(env) // returns only on failure where the process image is replaced
			if err != nil {
				log.Error("restart", "err", err)
				platformFatal("restart failed", []any{"err", err})
				os.Exit(1) // a supervisor (procd, systemd) starts it again
			}
		}
		os.Exit(0)
	})
}

// status sums the servers' state.
func (a *app) status() (st api.Status, nodes []appNode) {
	a.mu.Lock()
	nodes = append(nodes, a.nodes...)
	a.mu.Unlock()
	for _, n := range nodes {
		s := n.srv.Status()
		st.Clients += s.Clients
		st.Connections += s.Connections
		st.AdvertRate += s.AdvertRate
		st.ScanFailed = st.ScanFailed || s.ScanFailed
	}
	return st, nodes
}

func plural(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + one + "s"
}

// statusText is the one-line status of the tray menu. blocked are the API addresses not bound yet.
func statusText(st api.Status, nodes int, blocked []string) string {
	if len(blocked) > 0 {
		return "API port blocked: " + strings.Join(blocked, ", ")
	}
	if nodes == 0 {
		return "Starting"
	}
	if st.ScanFailed {
		return "Bluetooth error: scanning stopped"
	}
	return fmt.Sprintf("%s, %s, %.0f adverts/s", plural(st.Clients, "client"), plural(st.Connections, "connection"),
		st.AdvertRate)
}
