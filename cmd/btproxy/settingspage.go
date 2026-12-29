package main

import (
	"errors"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yuzi-co/btproxy/internal/ble"
	"github.com/yuzi-co/btproxy/internal/ui"
)

// settingsPage is the ui.App of the settings page.
type settingsPage struct{ a *app }

func (p settingsPage) Status() []ui.KV {
	a := p.a
	st, nodes := a.status()
	scanner := "running"
	if st.ScanFailed {
		scanner = "failed (Bluetooth off or unavailable?)"
	}
	kv := []ui.KV{
		{Key: "Version", Value: version},
		{Key: "Process", Value: strconv.Itoa(os.Getpid())},
		{Key: "Uptime", Value: time.Since(a.started).Round(time.Second).String()},
		{Key: "Home Assistant", Value: plural(st.Clients, "client") + " connected"},
		{Key: "Connections", Value: strconv.Itoa(st.Connections)},
		{Key: "Advertisements", Value: strconv.FormatFloat(float64(st.AdvertRate), 'f', 1, 32) + "/s"},
		{Key: "Scanner", Value: scanner},
	}
	// Both rows are always there: the open page updates the rows it has, and adds or removes none.
	serving := "none"
	if len(nodes) > 0 {
		var names []string
		for _, n := range nodes {
			names = append(names, n.name+" on "+n.addr)
		}
		serving = strings.Join(names, ", ")
	}
	kv = append(kv, ui.KV{Key: "Serving", Value: serving})
	if listenRetries {
		// Why is in the log and under Last problem; the control tray shows the addresses as they are.
		blocked := "none"
		if b := a.blockedAddrs(); len(b) > 0 {
			blocked = strings.Join(b, ", ")
		}
		kv = append(kv, ui.KV{Key: "API port blocked", Value: blocked})
	}
	last := "none"
	if line, at := a.problems.lastProblem(); line != "" {
		last = line + " (" + time.Since(at).Round(time.Second).String() + " ago)"
	}
	kv = append(kv, ui.KV{Key: "Last problem", Value: last})
	if a.logPath != "" {
		kv = append(kv, ui.KV{Key: "Log file", Value: a.logPath})
	}
	return kv
}

func (p settingsPage) Page() ui.Page {
	a := p.a
	backend := a.str("backend")
	page := ui.Page{Title: "btproxy " + a.str("name"), Status: p.Status()}
	a.mu.Lock()
	configErr := a.configErr
	a.mu.Unlock()
	if configErr != nil {
		page.Notice = "Settings file: " + configErr.Error()
	}
	if a.configPath == "" {
		page.ReadOnly = "Read only: start btproxy with -config FILE to save settings from this page."
	}
	for _, s := range a.table {
		if !s.onPageFor(backend) {
			continue
		}
		page.Sections = addField(page.Sections, s.section, a.field(s))
	}
	if f, ok := autostartField(); ok {
		page.Sections = append(page.Sections, ui.Section{Title: "Windows", Fields: []ui.Field{f}})
	}
	return page
}

// addField puts f in the section titled title, adding the section after the others if it is new.
func addField(secs []ui.Section, title string, f ui.Field) []ui.Section {
	for i := range secs {
		if secs[i].Title == title {
			secs[i].Fields = append(secs[i].Fields, f)
			return secs
		}
	}
	return append(secs, ui.Section{Title: title, Fields: []ui.Field{f}})
}

func (a *app) field(s setting) ui.Field {
	f := ui.Field{Name: s.name, Label: s.label, Help: s.help, Kind: s.pageKind(), Options: s.options,
		Value: a.flagValue(s.name), Placeholder: a.fs.Lookup(s.name).DefValue}
	switch {
	case a.cmdline[s.name]:
		f.Locked = "Set on the command line (-" + s.name + "); remove the flag to change it here."
	case s.name == "encryption-key" && a.keyElsewhere():
		f.Locked = "Set by -encryption-key-file or $BTPROXY_ENCRYPTION_KEY."
	case s.readOnly != "":
		f.Locked = s.readOnly + ", so it is changed in the settings file or on the command line only."
	}
	if first := a.firstAdapter(); first != nil {
		switch s.name {
		case "mac":
			f.Placeholder = "detected: " + hostMAC(first)
		case "bt-mac":
			f.Placeholder = "adapter: " + ble.FormatMAC(first.MAC())
		}
	}
	return f
}

func (p settingsPage) Save(values map[string]string) (map[string]string, bool, error) {
	a := p.a
	if a.configPath == "" {
		return nil, false, errors.New("no settings file (-config)")
	}
	eff := map[string]string{}
	for _, s := range a.table {
		if s.onPage() {
			eff[s.name] = a.flagValue(s.name)
		}
	}
	maps.Copy(eff, values)
	errs := validateSettings(a.table, eff)
	for k := range errs {
		if _, edited := values[k]; !edited {
			delete(errs, k) // a problem in a locked field is not the form's to fix
		}
	}
	for _, k := range []string{"listen", "metrics"} {
		if v, ok := values[k]; ok && errs[k] == "" && v != a.flagValue(k) {
			if err := checkPorts(v); err != nil {
				errs[k] = err.Error()
			}
		}
	}
	if v, ok := values["autostart"]; ok && len(errs) == 0 {
		if err := setAutostartFromUI(v == "true"); err != nil {
			errs["autostart"] = err.Error()
		}
	}
	if len(errs) > 0 {
		return errs, false, nil
	}
	// The page serves several connections at once: two saves must not each build on the file as it was
	// before the other, or one's keys are lost.
	a.mu.Lock()
	defer a.mu.Unlock()
	cfg := make(map[string]string, len(a.config))
	maps.Copy(cfg, a.config)
	for k, v := range values {
		s, ok := pageSetting(a.table, k)
		if !ok || s.readOnly != "" {
			continue
		}
		if k == "encryption-key" && v == a.flagValue(k) {
			continue // the form's key is the one the proxy runs with; Home Assistant may have set another since
		}
		if v == a.fs.Lookup(k).DefValue {
			delete(cfg, k)
		} else {
			cfg[k] = v
		}
	}
	if maps.Equal(cfg, a.config) {
		return nil, false, nil
	}
	if err := saveConfig(a.configPath, cfg); err != nil {
		return nil, false, err
	}
	a.config = cfg
	return nil, true, nil
}

func (p settingsPage) Restart() { p.a.stop("settings saved", true) }

// validateSettings checks the page's values with the parsers main uses, and returns errors by setting name.
func validateSettings(table []setting, v map[string]string) map[string]string {
	errs := map[string]string{}
	set := func(name string, err error) {
		if err != nil && errs[name] == "" {
			errs[name] = err.Error()
		}
	}
	for _, s := range table {
		if !s.onPage() {
			continue
		}
		err := s.checkType(v[s.name])
		if err == nil && s.check != nil {
			err = s.check(v[s.name])
		}
		set(s.name, err)
	}
	// Together, the supervision timeout must outlast the interval and latency. The error goes on each of the three,
	// so that the field edited shows it: Save drops the errors of the others.
	conn := []string{"conn-interval", "conn-latency", "conn-supervision-timeout", "conn-devices"}
	if !slices.ContainsFunc(conn, func(k string) bool { return errs[k] != "" }) {
		if _, err := connParams(v["conn-interval"], v["conn-latency"], v["conn-supervision-timeout"],
			v["conn-devices"]); err != nil {
			for _, k := range conn[:3] {
				set(k, err)
			}
		}
	}
	if _, err := planNodes(v["adapter"], v["listen"], v["name"], v["friendly-name"]); err != nil {
		if strings.Contains(err.Error(), "adapter") {
			set("adapter", err)
		} else {
			set("listen", err)
		}
	}
	return errs
}
