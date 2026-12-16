# Migration from Netvue Local

The integration was called **Netvue Local** (domain `netvue_local`) up to
0.21.0. Since 0.22.0 it is called **Netvue Bridge** (domain
`netvue_bridge`, folder `custom_components/netvue_bridge`, [#21](https://github.com/mtx26/netvue-bridge/issues/21)). The repository
`mtx26/netvue-ha` became `mtx26/netvue-bridge` (the old address
redirects) and the image remains `ghcr.io/mtx26/netvue-bridge-go`. The change
is **final**: there is no way back to Netvue Local.

This page first gives the procedure, then the developer reference
([#24](https://github.com/mtx26/netvue-bridge/issues/24)): flow, rules and inventory of the settings that moved.

## Procedure

1. Make a Home Assistant backup.
2. Install Netvue Bridge, then restart Home Assistant. The Marketplace
   (formerly HACS) of HA 2026.12 refuses the plain update ("changed its domain
   from netvue_local to netvue_bridge, uninstall it and install it again",
   observed on 2026-12-14): **uninstall** the old version, then
   install Netvue Bridge (if needed, add
   `https://github.com/mtx26/netvue-bridge` as a custom repository,
   category **Integration**). Uninstalling removes the code, not the entry:
   **never delete the Netvue Local entry**, its devices or its
   entities, the migration takes them over. During the real test, the entry
   disappeared during this operation, with no established cause: hence the
   backup of step 1, to restore if the entry is no longer there.
3. **Settings → Devices & services → Add integration → Netvue
   Bridge**: the wizard finds the Netvue Local entry and offers to
   migrate it. It takes over the entry, the cameras, the devices and their names, the
   `entity_id`s and their settings. Neither the TURN key (removed in 0.24.0) nor
   the alert options are carried over: see
   [Frigate](./frigate.md#phone-alerts). Automations,
   dashboards and history keep working; the bridge sessions and the
   streams read by Frigate do not stop.
4. After the migration, delete the `custom_components/netvue_local` folder:
   it would let you add an empty Netvue Local entry.

A copy of the old entry, its devices and its entities is kept in
`.storage/netvue_bridge.migration` (readable by Home Assistant only),
without the old TURN key. A copy made by an earlier version of Netvue Bridge
may still contain it: delete that file once the migration is finished. If the migration is interrupted, Netvue Bridge resumes it at each
start, without duplicates; the entities and devices all stay attached to
one entry or the other.

Once the old version is uninstalled, Home Assistant may show an
"integration not found" repair for `netvue_local`: **do not**
use its button to delete the old configurations, which erases the
entry, its devices and its entities (possible cause, not verified, of the
observed disappearance). Add Netvue Bridge: the migration takes over the entry
and removes this repair.

Then, bring the bridge to the same version as the integration
([Installation › Update](./installation.md#update)): Netvue
Local 0.21.0 would silently remove, from a bridge 0.24.0 or later, the cameras
added by its web page.

### Special cases

- **Entry older than Netvue Local 0.6** (one entry per camera): first update
  Netvue Local to 0.21.0, which converts it, then migrate.
- **Netvue Bridge entry already created beside Netvue Local**, or Netvue
  Local entry added after the migration: nothing is moved and the
  **Netvue Local entry left** repair reports it. Delete the extra entry
  (Netvue Bridge to migrate afterwards, or the empty Netvue Local entry).
- Restarted with the old folder before an interrupted migration is finished,
  the old version recreates the entities already moved (`camera.garage_2`…):
  the resumption deletes them. If another entry uses an identifier, the
  migration stops before moving anything and the Netvue Bridge entry lists
  the entities involved, each followed in parentheses by the one that already
  holds its identifier: delete the one in parentheses, then reload
  Netvue Bridge.
- Automations that cite the `netvue_local` domain (rare: the integration
  has no service or device trigger): replace with `netvue_bridge`,
  for example a log filter `custom_components.netvue_local`.

## Developer reference

**One-way** migration from `netvue_local` to `netvue_bridge`, with a
prior backup and resumption after interruption, with no parallel domain or
reverse path: implemented in 0.22.0
(`custom_components/netvue_bridge/migration.py`), tested offline on the
registries of a 0.21.0 installation produced by the real 0.21.0 code
(`tests/ha/test_migration.py`), tried in real use on 2026-12-14 ([#24](https://github.com/mtx26/netvue-bridge/issues/24)).

Flow:

1. The user adds Netvue Bridge; the wizard finds the `netvue_local` entry
   (HA does not load an integration without an entry: nothing starts on its
   own).
2. Backup of the entry (without its TURN key), its devices and entities
   (`.storage/netvue_bridge.migration`, 0600), then unloading of the old
   entry: the bridge sessions continue.
3. New entry with the same data, options and subentries (same
   subentry identifiers, hence same camera `unique_id`s).
4. At each setup of the new entry, before its entities: the
   entities move to `netvue_bridge` (same `entity_id`, name, disabled
   state), then the devices (same device identifier, user-given
   name), then the old entry is emptied of its cameras and
   deleted. Entities move before devices: HA deletes the
   entities left on the old entry of a moved device.
5. An error leaves each item attached to one of the two entries; the next
   setup resumes. A Netvue Bridge entry that does not contain
   all the cameras of the old one receives nothing from it (repair
   `old_entry_left`).

Other work also moved settings: [#52](https://github.com/mtx26/netvue-bridge/issues/52) (bridge, camera
reference, 0.24.0), [#53](https://github.com/mtx26/netvue-bridge/issues/53) (TURN removed, 0.24.0), [#15](https://github.com/mtx26/netvue-bridge/issues/15) (Frigate instance
chosen in the integration, 0.25.0), [#26](https://github.com/mtx26/netvue-bridge/issues/26) (AI set in Frigate, 0.22.0),
[#34](https://github.com/mtx26/netvue-bridge/issues/34) (false positive marking, BP1) and [#25](https://github.com/mtx26/netvue-bridge/issues/25) (notifications, BP2,
0.23.0). The inventory below gives the old and new location of
each.

### Rules

- The domain changes only once, from `netvue_local` to `netvue_bridge`.
  Device identifiers, `entity_id`s, custom names and
  RTSP stream names are preserved.
- On conflict, the migration stops before any loss, says what
  remains to be fixed and resumes toward `netvue_bridge`; at the end, only
  `netvue_bridge` stays active.
- A single source drives each setting; the other side reads or receives it.
- A migration is replayable: rerun, it changes nothing
  (`tests/ha/test_migration.py`).
- No automation and no external dashboard is modified
  automatically. Nothing is deleted in Frigate.
- An old option and its code are removed only after the replacement is
  validated; if an indispensable behavior is missing, the option stays and
  the gap is noted in the [roadmap](./roadmap.md).

### Inventory (Netvue Local 0.21.0, entry version 2.2)

| Setting | Old location | Copy or reader | Current location (version) | Takeover |
|---|---|---|---|---|
| "Netvue Bridge" entry | HA entry, version 2.2 (`config_flow.py`) | — | Unchanged | HA backup |
| Cameras: address, HD/SD quality, displayed name | HA `camera` subentries (`unique_id` = IPv4) up to 0.23.0 | Bridge file `NETVUE_CAMERAS_FILE` (`/data/cameras.json`) | #52 done (0.24.0): the bridge holds the list, HA follows it in both directions (`unique_id` = stream name) | On update, HA gives the bridge the title (or device name) of each unnamed camera, with no action; keep the `/data` volume (with `bridge_id`): an emptied bridge receives the cameras from HA |
| Serial number | Subentry (`serial_number`), learned from the bridge | Bridge (LAN metadata) | Unchanged | Learned again on refresh |
| RTSP stream name (`stream_name`, `_sd`) | Subentry, set when added (migration 2.2 for the old ones) | Bridge file; Frigate and go2rtc read it | Unchanged, never renamed | — |
| Device and entity identifiers | `(netvue_local, <subentry_id>)`, `<subentry_id><suffix>` | HA registries, automations | Reassociated to `netvue_bridge` (#21), `entity_id` and identifiers preserved | HA backup; migration rerun |
| Cloudflare TURN | `data` of the entry (`turn_key_id`, `turn_api_token`), or the stack's `NETVUE_CLOUDFLARE_TURN_*` variables, up to 0.23.0 | Bridge, in memory only | #53 done (0.24.0): removed from Netvue; remote relay set in HA ([Remote access](./remote-access.md)) | `turn_*` keys removed at first load, and left out of the migration copy (`.storage/netvue_bridge.migration`); no action |
| Frigate link | Subentry (`frigate_offered`, `frigate_camera`); camera and go2rtc stream written to Frigate on addition, `friendly_name` followed; up to 0.24, first Frigate entry in HA | Frigate configuration | #15 done (0.25.0): instance chosen in the entry (`frigate_entry`), the only writer; the bridge link (0.24, `NETVUE_FRIGATE_URL`) is removed | At the first load of 0.25.0, the only Frigate entry is chosen; with several, a repair to choose. Nothing is deleted in Frigate |
| Frigate AI: objects, prompt, JSON schema | Frigate configuration (written by Netvue Local up to 0.21; since 0.22.0, set by the user) | Provider chosen in Frigate | #26 done: the integration no longer writes, settings already written stay in Frigate | Back up the Frigate configuration before the update |
| Alerts: phones, cameras, objects, hours, absence, delay, AI wait, page | `options` of the entry (`alert_*`) up to 0.22.0 | Frigate MQTT, `notify` services | #25 done (0.23.0): BP2 "Frigate Smart Notifications" from [`mtx26/ha-blueprints`](https://github.com/mtx26/ha-blueprints), alone or with BP1 (#34). The integration no longer sends anything | `alert_*` options removed at first load of 0.23.0 and not taken over from Netvue Local: set up BP2 |
| "Fausse alerte" as a sub-label | Written to the Frigate object by the alerts up to 0.22.0 | Frigate, gallery ([#33](https://github.com/mtx26/netvue-bridge/issues/33)) | BP1 (#34), the only one writing the mark | Marks already written kept in Frigate |
| Stream loss and recovery alerts | Netvue Local and Netvue Bridge up to 0.22.0 | `notify` services | Removed in 0.23.0: automation on the **Camera unavailable** sensor ([example](./home-assistant.md#example-camera-unavailable-alert)) | — |
| Bridge variables (`NETVUE_SUB_STREAM`, `NETVUE_SOURCE`…) | Portainer stack | — | [#16](https://github.com/mtx26/netvue-bridge/issues/16): public examples, real values in the private repository `mtx26-home-assistant/infrastructure` ([#22](https://github.com/mtx26/netvue-bridge/issues/22)) | Previous version of the stack |

Entries from before 0.6 (one per camera, version 1) are no longer merged
by Netvue Bridge: Netvue Local 0.21.0 converts them first. Stream names from
before 0.18 (version 2.1) are fixed during the migration.

### Before moving another setting

1. Back up HA (entries, registries), the bridge `/data` volume and the
   Frigate configuration.
2. Write the switchover test: fresh install, multi-camera upgrade, reload,
   restart, migration replayed, without Frigate, MQTT or TURN.
3. Check that one activity produces only one alert and that names are
   written only once in Frigate.
4. Document here the old and new location, then the recovery
   procedure after an incident.
