# Moving from BlueZ to the kernel backend

The kernel backend does the same job as BlueZ without `bluetoothd` or D-Bus, and is the default. BlueZ stays supported for hosts that need `bluetoothd` for other devices. This guide is for a host that runs btproxy on BlueZ today and can do without `bluetoothd`.

## Check where you are

With `-backend auto`, the default, the proxy logs which backend it picked and why:

```sh
logread | grep 'backend chosen'                # OpenWrt
journalctl -u btproxy | grep 'backend chosen'  # systemd
```

`backend=kernel` means there is nothing to do. On `backend=bluez`, the `reason` says why.

There is no such line when the backend is set: `-backend kernel` or `-backend bluez` on the command line, in a systemd drop-in, or as the `backend` option on OpenWrt. That setting is then the backend. The `btproxy-nobluez` package, like any build with `-tags nobluez`, defaults to `kernel` and logs no such line either: it is on the kernel backend already. With [metrics](../README.md#metrics) on, `btproxy_info` has the backend as a label.

## Can this host move?

The kernel backend needs the adapter to itself. While `bluetoothd` runs, `auto` picks BlueZ and `-backend kernel` refuses to start. If this host needs `bluetoothd` for something else, such as headphones, it cannot move: stay on BlueZ, which remains supported, or give the proxy a second adapter on its own `hciN`.

## Check your bonds first

The first start on the kernel backend copies bonds from `/var/lib/bluetooth`, so they must still be there. This lists the devices BlueZ has for each adapter:

```sh
ls /var/lib/bluetooth/*/
```

On OpenWrt that directory is on tmpfs unless you linked it to flash, so without the link it starts empty after every reboot, and devices bonded before that reboot need pairing again.

Only the first start that finds BlueZ bonds for an adapter copies them. Once the kernel backend has a bond file for the adapter, later BlueZ bonds are not copied.

## Move

For a host that keeps `bluetoothd` installed: any systemd or Docker host, and a router with BlueZ installed. Upgrade to the latest release first, and keep BlueZ installed until the move has worked, so that you can go back quickly.

OpenWrt:

```sh
/etc/init.d/bluetoothd stop
/etc/init.d/bluetoothd disable
/etc/init.d/btproxy restart
```

systemd:

```sh
systemctl mask --now bluetooth
systemctl restart btproxy
```

Mask rather than disable: another unit or a D-Bus request can start a service that is only disabled.

Docker: stop `bluetoothd` on the host, mount `/var/lib/bluetooth:/var/lib/bluetooth:ro` for the first start, and restart the container. The Docker image has been tried against a real adapter, but not copying bonds from `/var/lib/bluetooth`.

## Check it worked

- With `-backend auto`, the log says `backend chosen backend=kernel`. With `-backend kernel`, the log says `btproxy started`: the kernel backend refuses to start while `bluetoothd` runs.
- Home Assistant shows the proxy as connected, and its advertisements keep arriving.
- Connect to each bonded device from Home Assistant.

## What changes

| | BlueZ | Kernel |
|---|---|---|
| Bonds | `/var/lib/bluetooth` | `-bond-dir`: `/etc/btproxy` by default (OpenWrt, the deb and rpm packages, Docker), `/var/lib/btproxy` under [contrib/systemd/btproxy.service](../contrib/systemd/btproxy.service) |
| `-raw-adverts` | used | ignored: it always reads the HCI monitor |
| `-bluetoothd-restart` and the Restart Bluetooth stack button | used | do nothing |
| `-agent` | used | not used: the backend confirms Just Works pairing itself |
| Pairing on demand | not tested | a device that refuses a read or write for lack of encryption gets paired, with Just Works |

The radio stays the same, and so do its failures. The kernel backend did not reduce HCI 0x3e failures on the test router. See [#26](https://github.com/yuzi-co/btproxy/issues/26).

If a bonded device fails with HCI 0x3e on every connect, check that it is bonded to this adapter's address. A Tion Breezer 4S ignored every other adapter until it was put in pairing mode. See [Bonded devices](../README.md#bonded-devices).

## Remove BlueZ

If BlueZ is still installed and you are happy with the move, this frees about 3 MB on OpenWrt:

```sh
apk del bluez-daemon      # 25.12 and newer
opkg remove bluez-daemon  # 24.10 and older, followed by dbus and the libraries it leaves behind
```

On other distributions, remove the `bluez` package if nothing else needs it.

On OpenWrt, the `btproxy-nobluez` package leaves BlueZ and D-Bus out of the binary as well: the binary is about 0.85 MB smaller, but the package takes only about 0.3 MB less flash, because the overlay compresses it. [Without BlueZ](../README.md#without-bluez) has how to switch to it. Elsewhere, [build](../README.md#build) with `-tags nobluez`. A `nobluez` build always uses the kernel backend.

## Go back

1. If BlueZ is gone, install it: `apk add bluez-daemon` or `opkg install bluez-daemon`. A `nobluez` build also has to be replaced with a regular one.
2. OpenWrt: `/etc/init.d/bluetoothd enable; /etc/init.d/bluetoothd start`. systemd: `systemctl unmask bluetooth; systemctl enable --now bluetooth`.
3. Restart the proxy. `auto` picks BlueZ while `bluetoothd` runs. If you set `-backend kernel`, change it to `auto` or `bluez` first.

Devices paired since the move need pairing again, because BlueZ does not have their keys.
