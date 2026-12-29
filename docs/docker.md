# Docker on Ubuntu: AppArmor and BlueZ

The [README](../README.md#docker) has how to run the container. This page is for BlueZ from a container on Ubuntu.

On Ubuntu, Docker's `docker-default` AppArmor profile blocks the system bus, so BlueZ fails with
`An AppArmor policy prevents this sender ... member="Hello"`. A copy of `docker-default` with these rules added
fixes it, as reported in [#110](https://github.com/yuzi-co/btproxy/issues/110). Docker does not keep that profile
on disk: write it out from Docker's template under a new name, put it in `/etc/apparmor.d/` so that it loads at
boot, load it now with `apparmor_parser -r`, and pass `--security-opt apparmor=<new name>` (in Compose, add
`apparmor=<new name>` to `security_opt`). The rules assume that `bluetoothd` and the bus daemon run unconfined, as
they do on a stock Ubuntu:

```
dbus send bus=system path=/org/freedesktop/DBus interface=org.freedesktop.DBus
     member={Hello,AddMatch,RemoveMatch,GetNameOwner,NameHasOwner} peer=(name=org.freedesktop.DBus),
dbus send bus=system peer=(name=org.bluez),
dbus receive bus=system peer=(label=unconfined),
```

The kernel backend does not use D-Bus and needs no change.
