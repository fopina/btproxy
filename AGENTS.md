# btproxy

An ESPHome-compatible Bluetooth proxy in Go for Linux and Windows. Home Assistant adds it like an ESP32 proxy
(ESPHome integration, port 6053) and uses the host's Bluetooth adapter through it.

## Packages

- `cmd/btproxy`: the command: flags and config file, backend choice, nodes, settings page wiring, status file,
  metrics, updates, and on Windows the service, tray and setup.
- `internal/api`: server side of the ESPHome native API, limited to what a Bluetooth proxy needs, with optional
  Noise encryption.
- `internal/ble`: what the proxy needs from a Bluetooth stack (interfaces, advertisement data, filters, retries).
- `internal/ble/bluez`: backend on BlueZ's D-Bus API (Linux).
- `internal/ble/kernel`: Linux backend that talks to the kernel's Bluetooth stack directly, without bluetoothd.
- `internal/ble/hci`: reads advertisements from HCI events through the kernel's monitor channel; parsing is
  portable, the socket is Linux only.
- `internal/ble/winrt`: Windows backend on the WinRT Bluetooth LE APIs; bindings in `gen`.
- `internal/ble/pool`: serves several local adapters as one.
- `internal/ble/fake`: in-memory adapter for tests without a radio.
- `internal/ble/bletest`: helpers the backends' tests share (such as `WaitFor`).
- `internal/bleadv`: paces raw advertisements for Home Assistant's ha-ble-adv integration.
- `internal/fsx`: file system steps that make saves survive a power cut.
- `internal/jsonx`: minimal JSON reader and writer for btproxy's files, in place of encoding/json.
- `internal/logx`: leveled key=value logger in slog's text format, with a tap that streams logs to API clients.
- `internal/mdns`: small mDNS/DNS-SD responder so Home Assistant discovers btproxy.
- `internal/netif`: tells physical network interfaces from virtual ones.
- `internal/ui`: the settings page, over a minimal HTTP/1.1 server (no net/http).
- `internal/update`: finds the latest btproxy release for the update entity.
- `internal/winres`: makes the object file with btproxy.exe's version resource (`go run ./internal/winres/gen`).

## Build and test

```sh
go build ./...
gofmt -l .
go vet ./...
go test -race ./...
go test -tags nobluez ./cmd/btproxy ./internal/ble/kernel
go test -tags nonoise ./cmd/btproxy ./internal/api
GOOS=windows go vet ./...
GOOS=linux go vet ./...
GOOS=linux go vet -tags nobluez,nonoise ./...
```

- `nobluez` leaves BlueZ and D-Bus out (kernel backend becomes the default); `nonoise` leaves out API encryption.
- Linux-only code cannot run on a Windows host, but `GOOS=linux go vet` checks it, and with WSL a test binary
  from `GOOS=linux go test -c ./internal/ble/kernel` runs there (no `-race`: that needs cgo).
- CI also runs the Windows tests and `test/e2e.py` against `aioesphomeapi`.

## Things to know

- `proto/api.proto` is 112 KB of reference only: grep it, never read it whole. Nothing is generated from it;
  `internal/api` encodes and decodes messages by hand with `protowire`.
- `internal/ble/winrt/gen/` is generated: do not edit `gen/windows`. Regenerate with
  `go generate ./internal/ble/winrt/gen` (any OS); see `internal/ble/winrt/gen/generate.go`.
- Binary size matters (routers with 128 MB of RAM): avoid `net/http`, `os/exec` and new dependencies.

See [CONTRIBUTING.md](CONTRIBUTING.md) for conventions and the pull request checklist.
