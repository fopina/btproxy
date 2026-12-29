# Internals: client and queue limits

How the API server limits clients and queues, as a supplement to the [README](../README.md#notes).

- At most 16 API clients, and 4 from one address: a fifth from the same address takes the place of that
  address's oldest client, so Home Assistant reconnecting after a network drop is not refused for its own dead
  connections. When all 16 slots are taken, a new connection takes the place of the oldest client that has not
  set up yet (with encryption, finished the handshake; without, sent Hello), and is refused if there is none.
  With encryption this keeps connections without the key from locking Home Assistant out. Without it, any host
  can still take the slots, as it can use the proxy: an IPv6 host has addresses to spare. A client has 5 s to
  send Hello or, with encryption, to finish the handshake, and then 30 s for Hello. After that, dead clients are
  found with TCP keepalive (30 s idle, 3 probes 10 s apart); there is no idle timeout.
- Each client has a 256-message send queue. Advertisements and log lines are dropped once it is half full;
  anything else finding it full closes the client, as does a write over 10 s.
- GATT requests wait in a queue per connection, of at most 256 requests and 1 MiB of write data; one over that
  fails with a GATT error. A client with 32 device or connection parameter requests running is closed.
- A client's disconnect waits, for up to 5 s, until the GATT requests queued on the connection before it have
  run, as an ESP32 proxy handles a client's messages in order: writes sent just before a disconnect still reach
  the device. The kernel backend also lets written data leave for the adapter before it drops the link. When the
  last client leaves, connections are dropped without waiting for queued requests.
