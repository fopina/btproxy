# btproxy on Windows

The [README](../README.md) has the flags, the [settings page](../README.md#settings-page) and everything that is
the same as on Linux. This page has what is particular to Windows.

Windows 11 (tested) and Windows 10 2004+ (untested), pure Go over WinRT. Uses the default adapter, which must support LE and the central
role; `-adapter`, `-bond-dir`, `-agent`, `-stall-timeout`, `-bluetoothd-restart`, `-usb-reset`, `-raw-adverts`,
`-avoid-wifi` (still checked) and `-ble-adv` (kernel backend only) have no effect.

- Tray menu: status, Install... ([Installing](#installing)), Start with Windows, Run as a service, Settings..., Open log,
  Quit. Quit, logoff and shutdown withdraw mDNS.
- To update one that is not installed, quit the tray, replace `btproxy.exe` and start it again. With the service
  installed, the tray menu then offers **Update service to** the new version.
- Start with Windows writes `HKCU\Software\Microsoft\Windows\CurrentVersion\Run\btproxy` without flags, so
  settings go in the settings file.
- The settings page is on by default (127.0.0.1, free port; `-ui ""` turns it off). The tray opens it with a
  random URL token that becomes an HttpOnly, SameSite=Strict cookie, so other local users and sites cannot
  use it. With `-tray=false` the link is printed to the console only, not to the log.
- The settings page saves the settings file with access for its owner and SYSTEM only. A file written by hand
  gets that on the first save; until then it has its directory's permissions.
- Without a console, logs go to `%LOCALAPPDATA%\btproxy\btproxy.log` (rotated at 1 MB to `btproxy.log.1`,
  crash traces included); start errors show a message box.
- One instance per listen address; a second one says so and exits.
- An API port that Windows refuses (WSAEACCES, as for a port in a reserved block, below) does not stop the
  proxy: it logs why, shows "API port blocked" in the tray and on the settings page, and tries again (after 1, 2,
  5 and 10 s, then every 30 s) until the port is free. Other bind errors stop it, a port in use too: that is
  most likely another btproxy on the same adapter, which the single instance check misses when the address is
  written differently (`:6053`, `0.0.0.0:6053`). On Linux every bind error stops it.
- Windows reserves blocks of TCP ports at boot for Hyper-V, WSL and Docker, inside the dynamic port range. Where
  that range starts low (1024 on some PCs, rather than 49152), a block can land on 6053, and the proxy cannot
  bind it until the block is freed. btproxy warns at start when the API or metrics port is in the dynamic range,
  names the excluded range when a bind is refused, and keeps trying. To free the port, from an elevated prompt:
  `net stop winnat`, then `net start winnat` once btproxy serves. To keep it from coming back:
  `netsh int ipv4 set dynamicport tcp start=49152 num=16384`, and the same with `ipv6`.
- btproxy also warns at start when the API or metrics port is one a Windows service uses (such as 445 or 3389),
  and the settings page refuses such a port, or one inside a block Windows has reserved. A port under an
  exclusion added with `netsh int ipv4 add excludedportrange` stays usable: WinNAT leaves it alone, and btproxy
  can bind it.
- Home Assistant needs TCP 6053 in and, for discovery, UDP 5353; Windows Firewall asks on first start.
- On a laptop that switches between Ethernet and Wi-Fi, set a fixed `-mac`.

What has and has not been tried on Windows is under [Tested hardware](../README.md#tested-hardware).

Differences from the Linux backends:

- Advertisements are rebuilt from WinRT's parsed sections in original order, so bytes match the air. Scan
  responses arrive as separate entries, except empty ones, which are dropped. Extended
  advertisements are included; PHYs are not reported.
- Windows owns connections: the link drops a few seconds after the proxy lets go, and stays up while another
  program or Windows uses the device. Services Windows keeps (such as HID) have no characteristics.
- Windows connects only to devices it has seen advertising or paired ("device not found" right after a start).
- Pairing accepts Just Works, passkey display and numeric comparison; passkey entry fails. Windows keeps the
  bond.
- Connect retries: an out-of-range device hits the 30 s limit (not retried). A link that fails in its first
  connection events (Unreachable, `ERROR_GEN_FAILURE`, `ERROR_DEVICE_NOT_AVAILABLE`, or down after discovery)
  is retried after `-connect-retry-delay` (doubling before each further retry), unless the attempt took over 5 s or
  the retry would start over 10 s after the first. Not found, access denied, cancelled, ATT errors and timeouts
  fail at once.
- Other programs' watchers keep the radio scanning during the scan pause. A stopped watcher is restarted
  (checked every 10 s, retried every 5 s).

## Installing

Start `btproxy.exe` from Explorer and it asks whether to install. You don't need administrator rights.

- Yes copies it to `%LOCALAPPDATA%\Programs\btproxy`, adds it to the Start menu and Installed apps, turns on
  Start with Windows and starts the copy. You can delete the download.
- No runs it from where it is. It won't ask again, because it saves an empty settings file. To install later, choose
  Install... from the tray icon.

It asks only on a first start, with no flags, no settings file and Start with Windows off. If nobody answers within a
minute, btproxy runs without installing, so a shortcut or task that starts it at logon never waits for long.

To update, start the new `btproxy.exe` and answer Yes. It closes the installed btproxy, replaces it and starts
it again. If you answer No, or the version isn't newer, the installed btproxy starts instead. A btproxy without a tray
icon has to be closed by hand first.

Windows Firewall keeps a rule per file, so it asks again for the installed copy. Allowing it takes administrator rights.

To uninstall, use Installed apps. If the [service](#windows-service) is installed, Windows asks for administrator
rights and the service goes too, for every user of the PC. Settings and logs stay. The service's settings replace the
tray's, as they do when you untick Run as a service.

`btproxy.exe -setup install` and `-setup uninstall` do the same from a prompt. Installing from a
prompt restarts btproxy only if it was running.

The service runs its own copy from `%ProgramFiles%\btproxy`, which only administrators can change.

## Windows service

btproxy runs from the tray while you are logged on, or as a Windows service, before anyone logs on and through
logoff. Tick **Run as a service** in the tray menu to switch: Windows asks for administrator rights, the service
starts with the tray's settings, and the tray then controls it. Untick it to go back; the tray takes the
service's settings with it.

While the service runs, the tray menu shows its status, starts and stops it, and opens its settings page and log.
Keep Start with Windows on for the tray to come back at logon; Quit closes the tray only.

From an elevated prompt, `btproxy.exe -service install` and `-service uninstall` do the same without the tray
(the release build shows the result in a message box). Install copies the settings file (`-config`, or yours)
to the service, refusing a file that does not read as settings, and uninstall copies the service's back there,
for the `-service-user` (or you) and SYSTEM only. The tray passes its own settings file and user, as the
administrator who answers the prompt may be someone else. Other flags given with install go on the service's
command line, except `-tray` and `-log-file`. Any user can read that command line (`sc qc btproxy`), so install
refuses `-encryption-key` and `-ui-password`: keep keys in the settings file. It also refuses
`-encryption-key-file`, `-ui-password-file` and `-status-file` outside `%ProgramData%\btproxy`, as the service runs
as SYSTEM and a user could turn such a path into a link to any file.

- Service `btproxy` ("btproxy Bluetooth proxy"), LocalSystem, automatic start (delayed), after the Bluetooth
  Support Service. After a failure it is restarted in 2 s, then 5 s, then 10 s for each further one within the
  hour. A restart from the settings page or Home Assistant stops it with an error and counts as one.
- The service runs a copy, `%ProgramFiles%\btproxy\btproxy-service.exe`, which only administrators may change:
  it runs as SYSTEM. When that copy differs from the `btproxy.exe` the tray runs, the tray menu shows **Update
  service to** the tray's version: Windows asks for administrator rights, the service is stopped, the copy replaced
  and the service started again, with its settings and flags kept. `btproxy.exe -service update` from an elevated
  prompt does the same. Install that fails removes the service again.
- Settings and log are in `%ProgramData%\btproxy` (`config.json`, `btproxy.log`), owned by administrators,
  limited to SYSTEM and administrators, and readable by the user who installed it (`-service-user` names
  another). That user may also start and stop it without administrator rights. Install refuses a
  `%ProgramData%\btproxy`, or a file in it, that another user owns, or a link.
- The settings page is on loopback with a token, as from the tray; the service leaves its address in
  `%ProgramData%\btproxy\ui` for the tray, and keeps it across restarts unless `-ui` sets one.
- Install adds a firewall rule `btproxy` for the program; uninstall removes it and the copy in
  `%ProgramFiles%`. The settings and log stay.

What has been tried with the service is under [Tested hardware](../README.md#tested-hardware).

## Scheduled task

An alternative to the service: a task that starts btproxy at boot as SYSTEM. A user reported passive scanning
working this way, in session 0, on Windows 11 with v0.7.4 ([#15](https://github.com/yuzi-co/btproxy/issues/15)).

In an elevated PowerShell, with `btproxy.exe` in the current directory:

```powershell
$dir = "$env:ProgramData\btproxy"
New-Item -ItemType Directory -Force $dir | Out-Null
icacls $dir /inheritance:r /grant:r 'SYSTEM:(OI)(CI)F' 'Administrators:(OI)(CI)F' | Out-Null
Copy-Item btproxy.exe $dir
$exe = "$dir\btproxy.exe"
$arg = "-tray=false -ui= -config `"$dir\config.json`" -log-file `"$dir\btproxy.log`""
Register-ScheduledTask btproxy -User SYSTEM -RunLevel Highest `
  -Action (New-ScheduledTaskAction -Execute $exe -Argument $arg) `
  -Trigger (New-ScheduledTaskTrigger -AtStartup) `
  -Settings (New-ScheduledTaskSettingsSet -ExecutionTimeLimit 0 -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries)
New-NetFirewallRule -DisplayName btproxy -Direction Inbound -Program $exe -Action Allow | Out-Null
Start-ScheduledTask btproxy
```

- Settings go in `%ProgramData%\btproxy\config.json`, written by hand (or copied from
  `%LOCALAPPDATA%\btproxy\config.json`); the `icacls` line keeps it, with any key in it, to SYSTEM and
  administrators. There is no tray to open the settings page, so `-ui=` turns it off; for a page, give `-ui` a fixed
  address and `-ui-password-file` a file in `%ProgramData%\btproxy`.
- Turn off Start with Windows in the tray first: a second btproxy on the same listen address cannot take the port.
- `Stop-ScheduledTask btproxy` stops it; `Unregister-ScheduledTask btproxy` and
  `Remove-NetFirewallRule -DisplayName btproxy` remove it.

