# Operations and recovery

## Day-to-day checks

```sh
sudo ventkeeper-admin health
sudo ventkeeper-admin status
sudo ventkeeper-admin history
systemctl is-active ventkeeper ventkeeper-backup.timer
sudo journalctl -u ventkeeper -n 40 --no-pager
```

Status shows the last accepted snapshot, with Unix seconds for `seen`, `since`, `retry_at` and `settle_until`. The device map contains only work the service still remembers. History records decisions, including `none` and `check`. Compare them with later readings before assuming an accessory changed. The service logs ticket issuance, accepted snapshots and fixed reasons for rejected requests. Log entries omit addresses, request headers, payloads, ticket values and device names. The system journal limits storage and the unit rate-limits log entries. Use `journalctl --disk-usage` to check shared usage. Review host journald limits before changing them as they affect other services.

| Symptom | What to check |
|---|---|
| `mode_only_unverified` | Observation only. Verify each control and target temperature before opting in. |
| `no_snapshot` or `snapshot_stale` | Check home hub, time triggers, network, token, clock, contact battery and accessory availability. Run a fresh full sync. |
| `awaiting_confirmation` | Another complete sample is required. If a click or trigger interrupted a run, start from begin. |
| `awaiting_readback` or `readback_overdue` | Inspect the actual thermostat, then report a fresh sample. Missing acknowledgment is not success. |
| `verify_late_off` | An off request may still be in flight. Recheck the room and resync after 30 seconds. |
| `manual_review` or `retry_limit` | Verify all contacts and intended modes in person. After all windows close, set each affected device to its known saved mode using a safe control, then resync. Resolve any ambiguous original before enabling it. |
| 401 or no connection | Check the bearer header, same subnet, local network permissions, IPv4 DNS and firewall. Never forward the port to the internet. |
| 400, 413, 415 or 422 | Verify JSON types, size, header, exact IDs, supported modes and every sensor. Missing values must not mean closed. |
| 409 | Start a new run, re-read everything and discard all old tickets and results. |
| 503 or startup failure | Check disk space, directory ownership, port conflicts, configuration and SQLite integrity. Preserve the DB and its journal together before repair. |

The service checks unresolved work once per minute and logs changes in issue flags. Linux starts it at boot without waiting for DHCP. A crash restarts it after ten seconds. SIGTERM drains HTTP for up to 14 seconds. A failed network, hub or controller is observable through stale data, but the Pi cannot diagnose which component stopped reporting. Keep NTP and OS security updates enabled. Automatic OS reboots are compatible with fresh post-boot snapshots.

## Updates and rollback

1. Check status and resolve outstanding work when practical. Keep a known good archive and take a backup with `sudo ventkeeper-admin backup`. Copy it off the device before significant changes.
2. Unpack a trusted new archive in a separate directory. Run `sudo ./ventkeeper-admin install` there. Existing credentials and configuration remain in place. The installer validates the configuration, stops the service for a consistent pre-update backup, installs the runtime and units, and checks authenticated health. It restores the previous installation and data on detected update failure. Check `sudo ventkeeper-admin status` and run a fresh Home sync.
3. For manual rollback, use the matching old bundle and pre-update backup. For a compatible schema, rerun the previous installer and restore the saved data. If a newer schema prevents an older binary starting, use the fresh-host recovery procedure on a separate installation with the matching old bundle. Preserve the failed installation until recovery is verified.

Application updates require explicit installation. No package repository, scheduled application upgrade or breaking version opt-in is added. Versioned database changes run transactionally. A pre-migration SQLite image named `state.db.before-vN` stays next to the database when upgrading an existing schema. Archive it off-device, then remove that specific image after verifying the upgrade. A leftover image at the same path will prevent another migration attempt until it is safely moved.

## Backups and replacement

```sh
sudo ventkeeper-admin backup
sudo ls -lt /var/backups/ventkeeper
sudo ventkeeper-admin restore /var/backups/ventkeeper/save-REPLACE_WITH_TIMESTAMP
```

The weekly timer and manual operation use SQLite's online backup API and check the copy. A root-only save directory contains the database, private config, token, binary, maintenance tool and unit files. The latest seven save directories are retained, including update and restore safety copies. Protect these like credentials. A local backup cannot survive media loss. Regularly copy a complete save directory to separate encrypted storage.

To recover on a new Pi, install a compatible Linux bundle for the new CPU first. Copy a trusted save directory into `/var/backups/ventkeeper` with root-only permissions. Restore as above. The explicit restore uses the installed binary and restores the private config, token and DB. It backs up the current installation first and places saved cycles on manual review. Check the subnet and hostname, update Home URLs and headers if needed, validate config, restart and collect current readings. Resolve any open work safely. Never start a second server with the same automations during recovery.

## Uninstall

Disable the corresponding Home automations first and resolve any pending restoration. Back up the data, then remove the installed runtime.

```sh
sudo systemctl disable --now ventkeeper-backup.timer ventkeeper.service
sudo systemctl stop ventkeeper-backup.service
sudo rm -f /etc/systemd/system/ventkeeper.service /etc/systemd/system/ventkeeper-backup.service /etc/systemd/system/ventkeeper-backup.timer
sudo systemctl daemon-reload
sudo rm -f /usr/local/bin/ventkeeper /usr/local/sbin/ventkeeper-admin
```

These steps retain configuration, data, backups and the service account. For permanent removal, securely archive or erase the dedicated directories `/etc/ventkeeper`, `/var/lib/ventkeeper` and `/var/backups/ventkeeper`, including the token and backups. Then remove the dedicated account with `sudo userdel ventkeeper`. Do not remove any Homebridge files.
