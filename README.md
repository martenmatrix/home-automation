# Ventkeeper

Ventkeeper remembers each thermostat's target mode while a room is being aired. A native Apple Home automation reads the room, asks the local server what to do, applies a permitted mode change and reports the result. The server never sends a temperature, pairs with an accessory or depends on Homebridge.

**Start in observation mode.** Your home hub must be able to read each contact and the thermostat's target mode or Active switch. To enable writes you also need an independently verified mode-only control. A thermostat that requires a setpoint alongside Heat cannot use automatic restoration with this integration.

## Install on Linux

The service is a single Go binary with embedded SQLite. The installer targets Debian-style Linux with systemd, Python 3.9+ including SQLite, standard account tools and sudo. Choose `arm` for 32-bit ARMv7, `arm64` for 64-bit ARM or `amd64` for 64-bit x86. Use an OS still receiving security updates. Homebridge can run alongside Ventkeeper.

1. Choose a trusted build of the `linux-bundles` artifact from the checks workflow, extract it, and verify the checksum for the selected archive against `SHA256SUMS`. Alternatively build from the repository with Go 1.27 and `scripts/package arm` on another machine and transfer the archive from `dist/`. Substitute your architecture as needed.
2. On the server, unpack the matching archive in a private directory and run the installer. It creates a restricted account, generates a random bearer token, starts the service and enables weekly backups.

```sh
tar -xzf ventkeeper-linux-arm.tar.gz
cd ventkeeper-linux-arm
sudo ./ventkeeper-admin install
sudo ventkeeper-admin health
sudo ventkeeper-admin status
```

3. The sample listens for local requests only. Find the LAN subnet with `ip -4 route` and set `network` to that private network's CIDR with `sudoedit /etc/ventkeeper/config.json`. Use a subnet shared with the home hub. Keep `mode_only_verified` false. Validate and restart after changes.

```sh
sudo /usr/local/bin/ventkeeper -check
sudo systemctl restart ventkeeper
sudo ventkeeper-admin status
```

4. Follow [the Apple Home setup and physical test guide](docs/apple-home.md). Add opening, closing and time-of-day home automations. Use the same snapshot procedure for each trigger. Inspect status and history before enabling any writes.

## Configuration

The installer copies the following example once. Keep private settings under `/etc/ventkeeper`. IDs are local aliases, scoped to a room, with a lowercase ASCII letter followed by up to 31 lowercase letters, digits or underscores. Use different IDs for windows and thermostats in the same room.

```json
{
  "port": 8787,
  "network": "127.0.0.0/8",
  "stale_minutes": 720,
  "rooms": {
    "r1": {
      "windows": ["w1"],
      "thermostats": {"t1": ["off", "heat"]},
      "mode_only_verified": false
    }
  }
}
```

| Setting | Meaning |
|---|---|
| `port` | Unprivileged TCP port from 1024 through 65535 |
| `network` | One canonical RFC 1918 IPv4 subnet or loopback prefix. Loopback always works. |
| `stale_minutes` | Warn after 1–1440 minutes without a fresh snapshot. Set above the longest planned synchronization interval. |
| `rooms` | Map of room IDs to independent configurations |
| `windows` | Nonempty list of all contact IDs in the room |
| `thermostats` | Map each thermostat to `off` plus its supported subset of `heat`, `auto` and `cool`. For an Active switch use exactly `["off","on"]`. |
| `mode_only_verified` | Room-wide opt-in after testing every device. Defaults to false. Observation mode records readings, returns `none` and saves no restoration intent. |

To add a room, copy the room object under another ID. Add window IDs and thermostat entries as needed. Update **every** automation for the room to include every device. Never assign one physical heater to multiple rooms. Resolve active cycles before changing a room's mapping. The server rejects a startup that would orphan an original mode. Changing an inactive mapping resets its latest snapshot.

## Network and authentication

Every request including diagnostics requires `Authorization: Bearer <token>`. Use the 64 lowercase hex characters from `/etc/ventkeeper/token`. Read it privately on the host. Keep it out of query strings, screenshots, logs and support reports. To rotate it, replace the file with 32 fresh random bytes encoded in hex, preserve owner root, group ventkeeper and mode 0640, then restart and update the headers in all automations. The token grants access to all rooms and history. Treat everyone who can edit these automations as trusted.

The service accepts IPv4 on one port and checks both local and remote addresses against the allowed network before reading HTTP. It ignores forwarded client headers. Use `http://<server-name>.local:8787` with working mDNS or reserve the Pi's address through DHCP. An address change within the subnet needs no restart. Keep the port private and never configure WAN forwarding. Plain HTTP exposes the token to anyone able to observe LAN traffic. Use a trusted isolated LAN, or a separately managed HTTPS endpoint with a certificate trusted by the hub on a shared network. The application has no outgoing cloud connections, metrics collection or telemetry.

## HTTP contract

| Method and path | Result |
|---|---|
| `GET /health` | Service and SQLite availability. A healthy service can still be waiting for Apple Home. |
| `GET /v1/status` | Configuration by alias, latest readings, stored modes, retry times and issues |
| `GET /v1/history` | Newest 256 decisions across rooms with issue flags and Unix timestamps |
| `POST /v1/rooms/r1/begin` | Send `{}` before reading. Returns a single-use `ticket` for that room. |
| `POST /v1/rooms/r1/snapshot` | Submit a complete sample with the ticket. Returns `actions` keyed by thermostat and a fresh `next` ticket. |

Use `Content-Type: application/json`. For example, an open contact and enabled thermostat in a verified room might produce the following exchange.

```json
{"ticket":"<ticket>","windows":{"w1":"open"},"modes":{"t1":"heat"}}
```

```json
{"actions":{"t1":"off"},"next":"<next ticket>"}
```

A mode string means set that exact target mode or Active value. `none` means no write. `check` requires a fresh sample with `next` before enabling. Re-read all accessories after any action. POST the new readings with `ticket` set to `next`. Add `"readback":true` to the last snapshot for a receipt that never issues another command. The device's observed state is the acknowledgment. No acknowledgment by itself can manufacture success.

Each ticket expires after 30 seconds. A new begin, consumed ticket or process restart invalidates earlier tickets for that room. A duplicate cannot reissue a command. Start a new run with new observations after failure. The server rejects unknown fields, duplicate JSON names, missing or unsupported values and payloads over 64 KiB. Header, read, write and idle timeouts are 3, 6, 12 and 15 seconds.

See [recovery and maintenance](docs/operations.md) for diagnostics, updates, rollback, backup, replacement and removal. See [design and limits](docs/design.md) for failure handling and architecture choices.

## Development

Run `go test -race ./...`, `go vet ./...` and `go mod verify`. Install Gitleaks and enable the local staged scan with `git config core.hooksPath hooks`. Check the staged diff manually for personal identifiers as scanners cannot recognize every name. CI scans history and source, checks formatting, tests crashes and concurrency, runs govulncheck and builds the three Linux bundles. CI does not deploy. Keep device data and service configuration outside this checkout.

[MIT license](LICENSE)
