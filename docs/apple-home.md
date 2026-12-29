# Connect Apple Home

Ventkeeper can only decide what to do when a Home automation supplies fresh readings. A Home hub runs the automation. No plugin, dummy switch, personal automation or continuously running phone is required by this design. Apple Home exposes different actions by accessory and OS version. Treat the following as a setup recipe until you have tested your own hub.

## Check the thermostat first

1. Keep `mode_only_verified` set to `false`. No target mode commands will be returned. Assign `r1` to one room, `w1` to its contact sensor and `t1` to its heating thermostat. Never include a different climate accessory just because it is in the same room.
2. In **Get State** (also called **Get the state of Home**) select **Accessory State**, choose the thermostat, then **Characteristic**. For a thermostat use **Target Heating Cooling State**. For a heater with an independent enable switch use **Active** and the `["off","on"]` profile below. **Current Heating Cooling State** or **Current Heater Cooler State** may say idle while the heater is enabled. If the editor only exposes current activity or a setpoint, stop here.
3. Inspect **Control Home** for **Off** and **Heat** individually. Use only a control that writes the target mode alone. If the app includes a temperature in a scene or requires a setpoint, do not save or run that control. A mode-only Apple Home scene created with a compatible editor is an option only if you can inspect its action list and confirm the single characteristic. A UI showing the same temperature afterward cannot prove that a scene did not write it.
4. With all contacts closed, note the existing target temperature and target mode. Test the mode-only controls in both directions while attending the thermostat. Read the target temperature after each change and check the thermostat itself. Return to the original mode. If the setpoint changes, becomes unreadable, or the control cannot be verified independently, leave the room in observation mode. No temperature fallback exists. Repeat for every configured mode on every thermostat before enabling the room.

[Apple distinguishes target mode and current mode](https://developer.apple.com/documentation/homekit/hmcharacteristictypetargetheatingcooling) from the [target temperature](https://developer.apple.com/documentation/homekit/hmcharacteristictypetargettemperature). That distinction in HomeKit does not guarantee independent controls in an editor.

## First room with an Active switch

For a heater exposing [Active](https://developer.apple.com/documentation/homekit/hmcharacteristictypeactive), configure `"thermostats":{"t1":["off","on"]}`. Apply these substitutions throughout the steps below.

| Step | Active heater | Target mode thermostat |
|---|---|---|
| Read | Get State → heater → Active | Get State → thermostat → Target Heating Cooling State |
| Map explicit inactive / Off | `off` | `off` |
| Map explicit active / Heat | `on` | `heat` |
| Restore branch | If `t1` is exactly `on`, recheck contacts and set only Active | If `t1` is exactly `heat`, recheck contacts and set only the target mode |
| Compare before and after each control | Heating Threshold Temperature | Target Temperature |

Use the editor's typed Active/Inactive choices where available. Treat a missing value as an error before testing for false. Never use **Status Active** (service health), heating activity or threshold temperature as the enable switch. A Heat picker with a temperature slider and no way to exclude the threshold is insufficient evidence of independent control. Leave writes disabled until a control or inspected scene explicitly targets Active alone.

For a thermostat configured with `off` and `on`, the server also accepts the text labels **Off**, **Inactive**, **Aus**, **Inaktiv**, **On**, **Active**, **Ein** and **Aktiv**, ignoring case and surrounding whitespace. It stores and returns the canonical `off` and `on` modes. Missing and unfamiliar labels are rejected.

### When Home's Heat control includes a temperature

If the accessory exposes **Active**, a compatible scene editor such as Eve can create two Apple Home scenes. The editor is only needed during setup. These steps create no virtual accessories.

1. In Eve, open **Automation → Scenes → Add Scene → Add Actions**. Choose the room and the heater's **Active** characteristic. Select **Off**. Leave every other characteristic unchecked.
2. Before saving, inspect the preview. Require exactly one action on the intended heater, with no heating threshold, target temperature or other setting. Give the scene a distinct name such as `R1 Pause`.
3. Repeat with **Active → On** for `R1 Resume`. Use a separate pair per heater. Confirm that both scenes appear in Apple's scene picker. Selecting a scene in a live scene list can execute it immediately.
4. Perform the attended test above. A device can report a different heating threshold when switched off even if the only action was **Active**. Record the original threshold, the value while disabled and the value after reactivation. A return to the original value alone does **not** establish that the threshold stayed constant. Leave writes disabled if it changes. Never try to compensate by writing back a temperature.
5. Only after the device passes, use **Control Home → Scenes and Accessories** inside each conditional write branch to run the corresponding scene. Keep the final contact checks and accessory readback. A scene's completion indicator is insufficient evidence of the actual heater state.

Review existing window rules before switching over. An old rule that writes a temperature can interfere even during an observation test. Keep unrelated schedules and occupancy rules separate. Disable superseded window controls together when the replacement is ready and verify behavior before deleting anything.

## Build the first room

Use **Home → Automation → + → Add Automation → A Sensor Detects Something**. Select the contact, choose **Opens**, leave time and people unrestricted, select **Next** and scroll to **Convert to Shortcut**. Use **Closes** for the second automation. If your editor supports both transitions in a single trigger, the same body handles either. Select the actual accessories in each action. The identifiers in JSON are local aliases and cannot select an accessory automatically.

If the Mac Home editor only shows standard editing commands when you Control-click a JSON value, finish wiring the variables in Home on an iPhone or iPad. Open the saved automation from the **Automation** tab, open its Shortcut and choose **Select Variable** for the value. Confirm that each field contains the output of the intended action. Leave unfinished automations disabled. The phone or tablet is used for editing during setup. The home hub runs the finished automation.

Set `BASE` to `http://<server-name>.local:8787/v1/rooms/r1`. Use the private DNS name or DHCP reservation if mDNS does not work on your LAN. For every web request select **Get Contents of URL**, expand options, choose **POST**, add the header `Authorization` with the text `Bearer <token>` (one space) and set **Request Body → JSON**. Use JSON objects, not a quoted JSON string. Never put the key in the URL. The two endpoints are below.

### Begin before reading accessories

1. Remove any default **Set Scenes and Accessories** block. Add **URL** → `BASE/begin`. **Get Contents of URL** → use the options above with an empty JSON object `{}`.
2. **Get Dictionary Value** → key `ticket` from **Contents of URL**. If the output is text, insert **Get Dictionary from Input** first. **Set Variable** → `Ticket`. If it has no value, stop. The response is shaped like `{"ticket":"<opaque value>"}`.
3. Use **Repeat 2 Times** with the steps below inside. This gives a restore a second independent closed reading. Alternatively duplicate the block once and pass the first response's `next` value to the second block if repeat is unavailable. Use magic variables from the named actions, never the output of an unrelated control.

### Inside the repeat

1. **Get the state of Home** → select the contact → **Contact Sensor State**. **If** the state explicitly means open, output **Text** `open`. **Otherwise**, test explicitly for closed and output `closed`. Stop on any other result. In HomeKit, *contact detected* means closed and *contact not detected* means open for a conventional contact. When mapping a text result, compare the whole label and account for capitalization, surrounding whitespace and the hub's language. Apply the same mapping to the final contact checks and readback. Verify the physical orientation. **Set Variable** → `Window` from the If Result.
2. **Get the state of Home** → select the heating thermostat → **Target Heating Cooling State**. Use **If** branches to map the editor's Off and Heat choices to **Text** `off` and `heat`. For a numeric HomeKit target enum the values are 0 for Off, 1 for Heat, 2 for Cool and 3 for Auto. Include only configured modes. Stop on missing or unknown values. **Set Variable** → `Mode`.
3. **URL** → `BASE/snapshot`. **Get Contents of URL** → add a Text field `ticket` with variable `Ticket`, a Dictionary field `windows` containing Text `w1` = `Window` and a Dictionary field `modes` containing Text `t1` = `Mode`. The resulting body looks like this.

```json
{"ticket":"<Ticket>","windows":{"w1":"open"},"modes":{"t1":"heat"}}
```

4. Save the response as `Decision`. **Get Dictionary Value** → `next` from `Decision` → **Set Variable** `Ticket`. **Get Dictionary Value** → `actions` from `Decision` → **Get Dictionary Value** → `t1` from that dictionary. Put that value in a **Text** action and use its output as `Action`. An untyped dictionary value can hide the comparison field in an **If** block. Verify each branch shows its intended comparison value. Require a nonempty next ticket and a known action. A response for a verified room might look like this.

```json
{"actions":{"t1":"off"},"next":"<new opaque value>"}
```

5. If `Action` equals `off`, immediately re-read the contact. Only if the reading still matches `Window`, run the verified **Control Home → Off** action. An Off decision with a closed window restores an originally disabled thermostat. If the contact changed, skip the write and take a new snapshot.
6. If `Action` equals `heat`, **Get the state of Home** again for every contact. Only if every one is explicitly closed and the snapshot also said closed, immediately run **Control Home → Heat**. Use a separate exact-match branch for each additional supported mode. Never put Heat in an Otherwise branch. Never wait, queue or retry a saved command. For `check` or `none`, do nothing to the accessory. A `check` requires the next reading. Leave out all write branches while testing observation mode.
7. After a control, **Wait** about one second for readback. End the repeat. A new **begin** in this room supersedes the older run. On any HTTP error, missing field, timeout or unknown state, stop without acting. A fresh run always begins again.

### Acknowledge and reconcile

After **End Repeat**, repeat the two accessory reads and the snapshot POST with the latest `Ticket`. Include an additional **Boolean** field `readback` set to true. This records what actually happened and never emits a command. Do not copy the desired mode into this request. A mismatch remains pending. If your editor lacks a required action, do not substitute a guessed state.

Use the same whole shortcut for every opening and closing trigger. Add **A Time of Day Occurs** home automations at fixed daily times, for example four evenly spaced times, with the same body to catch missed triggers, hub restarts and manual overrides. Pick times away from other heating schedules. Keep the longest interval below `stale_minutes`. A trigger for a target mode change can shorten manual override detection if the accessory exposes it, but it can also interrupt an in-flight run. These are native Home automations. There is no server polling of HomeKit and no assumed high-frequency timer. With no subsequent run, recovery cannot finish.

To add windows, include all readings in every POST, trigger on both edges of each contact and test **all** contacts again before restoring. Recheck that the open/closed condition still matches the decision before switching off. For several thermostats, include every target mode, read each distinct `actions` member and branch on it independently. A closed-room Off instruction can restore an originally disabled thermostat. Process a room as a unit and send a complete readback. Use a separate URL and ticket chain for each room.

## Commissioning checklist

- Confirm **Home Settings → Home Hubs & Bridges** shows a connected hub. With writes disabled, physically close and open the contact and compare each new snapshot in `sudo ventkeeper-admin status` or execution history with the corresponding physical state. The results must be `none`. Check that the second POST succeeded using `next`. Compare the hub's readings with the actual transitions even if the editor's test function works.
- Once the independent controls pass, enable `mode_only_verified` for just this room and restart the service. Start with Heat enabled. Open a window. Verify Off, the same target temperature, and the original mode in status. Close it. Expect `check`, Heat and then an empty `devices` map after readback. Repeat starting Off and ensure it stays Off.
- Where applicable, open two windows and close them separately. Only the last closure may restore. Reopen during confirmation. Verify no queued Heat runs and the next report matches all devices.
- Leave a contact open through a service restart. Confirm the next hub run reconciles it. Test a missed event by temporarily disabling the edge automation and letting a time trigger run. Re-enable the edge automation afterward.
- Switch off the phone and Mac separately from the home hub and physically repeat the cycle. Check the thermostat locally and compare timestamps in history afterward. A manual editor run or a POST from another computer does not verify hub execution.

See Apple's guides to [home automation triggers](https://support.apple.com/guide/shortcuts/apd2a290f633/ios), [HTTP requests](https://support.apple.com/guide/shortcuts/apd58d46713f/ios), [dictionaries](https://support.apple.com/guide/shortcuts/apd43b69f337/ios) and [home hubs](https://support.apple.com/en-us/102557).
