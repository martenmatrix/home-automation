# Design and failure boundaries

## Responsibilities

| Participant | Initiates | Cannot guarantee |
|---|---|---|
| Apple Home hub | Runs sensor and time triggers, reads accessories, sends authenticated POSTs, branches on JSON and executes explicit controls | Ordered delivery, atomic multi-device reads, completion during an outage |
| Ventkeeper | Validates snapshots, commits decisions and history, answers HTTP and flags unresolved work | Polling native HomeKit devices or starting a Home Shortcut |
| Linux | Starts and restarts the process, rotates journal data and schedules backups | Repair of failed storage or a broken home hub |

The server has no accessory credentials. It neither creates virtual accessories nor treats Homebridge as a controller for arbitrary paired devices. HTTP requests run entirely on the local network. Apple Home's own account and hub requirements still apply.

## Why this stack

[Home Assistant's HomeKit Device integration](https://www.home-assistant.io/integrations/homekit_controller) can control compatible devices directly, but its documented route for already paired HomeKit devices involves unpairing them from Apple Home and possibly exporting them back. That changes ownership of the integration. [Node-RED](https://nodered.org/docs/api/context/store/localfilesystem) offers a capable workflow editor. Its default filesystem context buffers writes for up to 30 seconds. A durable transaction around the original state, action and history would still be needed. Neither tradeoff is necessary for this one decision loop.

Go's HTTP server, standard cryptography and structured logging cover the network layer. [The SQLite driver](https://pkg.go.dev/modernc.org/sqlite) compiles for 32-bit ARM without a C cross-compiler. A single binary avoids an additional runtime or container daemon on the target. Python's standard library is used only for Linux maintenance. One service process owns one database connection. Run one instance per database. Ticket admission is serialized with the transaction so the same sample can win only once. The clock-independent ticket lifetime uses Go's monotonic clock. Tickets are deliberately ephemeral. State, retries and pending work are durable.

SQLite uses immediate transactions, DELETE rollback journaling, [synchronous EXTRA](https://www.sqlite.org/pragma.html#pragma_synchronous), a three-second busy timeout and an integrity check at startup. State and bounded history commit together before any HTTP decision. Each accepted snapshot performs one transaction. Beginning, rejecting, checking health and monitoring do not update the database. Local storage must honor flushes. Cheap media, controller failures and physical damage can defeat software durability. Use off-device backups.

The pure decision function is separate from request parsing and storage. Later workflows can add tables through versioned migrations and call their own decision functions. There is no workflow runtime, weather client, dashboard or scheduler for accessory actions in this release.

## State transitions

1. A contact or time trigger requests a new ticket **before** sampling. New runs supersede older tickets. The trigger's cause has no authority over the observed states. An out-of-order opening event that reads all contacts closed is a closed snapshot.
2. On the first open snapshot, save the actual target mode of every configured thermostat, including Off. For each enabled thermostat, request Off. Further open snapshots keep the same original values. An independent manual or scheduled enable during ventilation is overridden on the next sample. Changes to the target temperature are never evaluated or reversed.
3. On a closed sample compare actual modes with saved modes. Clear confirmed devices independently. An originally disabled device may only be restored to Off. Enabling requires two consecutive complete closed readings linked by the last ticket. A new begin resets confirmation, even when a pending restore survived a restart.
4. Only a matching reading proves completion. If a rapid closure overtakes an Off write, retain the original briefly to catch a delayed readback. A newly observed Off after this 30-second grace period can be ambiguous and needs review. Reopening cancels a pending restore and returns to the open rule.
5. Retry mismatched writes only when new samples arrive. Minimum retry intervals are 2, 4, 8, 16 and 32 seconds, capped at five attempts per continuing mismatch. No background loop resends commands. A matching readback or a change of desired mode resolves or replaces that pending work. A recovered backup, backwards clock observed during a cycle or an original at least 24 hours old blocks automatic enabling until manual reconciliation. The staleness warning threshold is separate from this hard limit.

## Guarantees and limits

A valid ticket proves ordering of requests, not accuracy of the hub's cache. Apple Home reads sensors sequentially. Even after two checks, an opening can race the last check and a control already handed to Apple Home. There is no atomic compare-and-set, command revocation or exactly-once execution. Always re-read contacts directly before a control. Never replay a previous response. Use time triggers to repair missed events. The worst-case recovery delay depends on the next successful run.

The service cannot infer an entire cycle that takes place between snapshots, distinguish an intentional manual Off from a successful Off command during ventilation, or determine whether the user changed a setpoint. Once the cycle ends, normal external controls resume. If schedules or people change the intended mode during ventilation, the saved original wins. If that is inappropriate for a room, leave it in observation mode. Issue flags and journal warnings require local inspection or an external monitor. They do not send push notifications.
