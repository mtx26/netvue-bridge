"""One-way migration of Netvue Local (netvue_local) to Netvue Bridge (#24, #21).

The registries are those of a Netvue Local 0.21.0 install, made by the real
0.21.0 code (fixtures/make_netvue_local_0_21_0.py): one bridge entry with TURN
(removed in 0.24) and alert options, two cameras (one in SD), a renamed device, a renamed entity
and a disabled entity.
"""

import json
import os
import stat
import sys
from pathlib import Path
from unittest.mock import patch

from homeassistant import loader
from homeassistant.config_entries import (
    ConfigEntry, ConfigEntryDisabler, ConfigEntryState, ConfigSubentry,
)
from homeassistant.exceptions import HomeAssistantError
from homeassistant.helpers import device_registry as dr, entity_registry as er
from homeassistant.helpers import issue_registry as ir
from homeassistant.setup import async_setup_component

from custom_components.netvue_bridge import migration
from custom_components.netvue_bridge.const import DOMAIN
from harness import HassTestCase

FIXTURES = Path(__file__).parent / "fixtures"
OLD = "netvue_local"
STORED = json.loads((FIXTURES / "netvue_local_0_21_0.json").read_text())
(OLD_ENTRY,) = STORED["core.config_entries"]["data"]["entries"]
OLD_ID = OLD_ENTRY["entry_id"]
GARAGE, JARDIN = (s["subentry_id"] for s in sorted(OLD_ENTRY["subentries"],
                                                     key=lambda s: s["title"]))


class MigrationTests(HassTestCase):
    storage = STORED
    maxDiff = None

    def registries(self, domain: str, entry_id: str):
        """What automations, dashboards and history rely on, per entity and device."""
        entities = er.async_entries_for_config_entry(er.async_get(self.hass), entry_id)
        devices = dr.async_entries_for_config_entry(dr.async_get(self.hass), entry_id)
        return (
            {item.entity_id: (item.unique_id, item.device_id, item.config_subentry_id, item.name,
                              item.disabled_by, item.platform == domain) for item in entities},
            {device.id: (device.name_by_user, device.config_subentry_id,
                         {value for _, value in device.identifiers},
                         {d for d, _ in device.identifiers} == {domain}) for device in devices},
        )

    async def migrate(self):
        """Add Netvue Bridge, which finds Netvue Local and migrates it."""
        # The setup's own clean-up of the alert options left out: the migration drops them.
        cleanup = patch("custom_components.netvue_bridge.without_alerts", dict)
        cleanup.start()
        self.addCleanup(cleanup.stop)
        flow = self.hass.config_entries.flow
        result = await flow.async_init(DOMAIN, context={"source": "user"})
        self.assertEqual((result["step_id"], result["description_placeholders"]),
                         ("migrate", {"cameras": "2"}))
        result = await flow.async_configure(result["flow_id"], {})
        await self.hass.async_block_till_done()
        self.assertEqual(result["type"], "create_entry", result)
        return result["result"]

    @staticmethod
    def expected(before, new_id: str):
        """The 0.21.0 registries, on netvue_bridge, with the bridge's own ids renamed."""
        entities, devices = before

        def bridge(value):
            return value.replace(OLD_ID, new_id) if value.startswith(f"{OLD_ID}_bridge") else value
        # No longer provided, so removed at the first load: the Session sensor
        # (1.14), and the sub-stream sensor of a camera in SD (1.15).
        sd = {s["subentry_id"] for s in OLD_ENTRY["subentries"] if s["data"].get("quality") == "sd"}
        gone = {f"{s['subentry_id']}_session" for s in OLD_ENTRY["subentries"]} | {f"{i}_detection" for i in sd}
        return (
            {entity_id: (bridge(unique_id), *rest[:-1], True)
             for entity_id, (unique_id, *rest) in entities.items() if unique_id not in gone},
            {device_id: (name, subentry_id, {bridge(value) for value in identifiers}, True)
             for device_id, (name, subentry_id, identifiers, _) in devices.items()},
        )

    def assert_migrated(self, entry: ConfigEntry, expected) -> None:
        self.assertEqual(self.hass.config_entries.async_entries(OLD), [])
        self.assertEqual(self.hass.config_entries.async_entries(DOMAIN), [entry])
        self.assertEqual(entry.state, ConfigEntryState.LOADED)
        # Then following the bridge; the TURN key, removed in 0.24, is not taken over.
        self.assertTrue(OLD_ENTRY["data"]["turn_api_token"])
        # No Frigate here: none chosen.
        self.assertEqual(dict(entry.data), {"bridge_id": "bridge-1", "frigate_entry": "",
                                            "followed_streams": sorted(self.bridge.cameras[host]["stream_name"] for host in self.bridge.cameras)})
        # The options of the phone alerts, removed in 0.23, are not taken over.
        self.assertTrue(OLD_ENTRY["options"])
        self.assertEqual(dict(entry.options), {})
        self.assertEqual((entry.version, entry.minor_version), (2, 2))
        # Known by their stream since 0.24, by their address before.
        self.assertEqual(
            {sid: (s.title, s.unique_id, dict(s.data)) for sid, s in entry.subentries.items()},
            {s["subentry_id"]: (s["title"], s["data"]["stream_name"], s["data"])
             for s in OLD_ENTRY["subentries"]})
        entities, devices = self.registries(DOMAIN, entry.entry_id)
        # But the Outage sensor, new in 1.15.
        self.assertEqual(({entity_id: item for entity_id, item in entities.items()
                           if not item[0].endswith("_cause")}, devices), expected)
        # The streams Frigate and the automations read, on the bridge.
        self.assertEqual({host: (c["stream_name"], c["quality"])
                          for host, c in self.bridge.cameras.items()},
                         {"192.168.10.2": ("netvue_192_168_10_2", "hd"),
                          "192.168.10.3": ("netvue_192_168_10_3", "sd")})
        self.assertFalse([r for r in self.bridge.requests if "webrtc" in r[1]])
        self.assertEqual([key for key in ir.async_get(self.hass).issues if key[0] == OLD], [])

    async def test_a_0_21_0_install_keeps_its_ids_names_settings_and_streams(self):
        before = self.registries(OLD, OLD_ID)
        self.assertEqual(len(before[0]), 19)
        # Shown while the old folder was missing: gone with the migration.
        ir.async_create_issue(self.hass, "homeassistant", "integration_not_found.netvue_local",
                              is_fixable=True, severity=ir.IssueSeverity.ERROR,
                              translation_key="integration_not_found")
        entry = await self.migrate()
        self.assertIsNone(ir.async_get(self.hass).async_get_issue(
            "homeassistant", "integration_not_found.netvue_local"))
        expected = self.expected(before, entry.entry_id)
        self.assert_migrated(entry, expected)
        # Same entity ids: the user's names, the disabled entity and the states.
        self.assertIsNone(self.hass.states.get("button.jardin_restart_session"))
        self.assertEqual(self.hass.states.get("camera.garage_netvue").state, "idle")
        # The backup holds the entry before any change, readable by its owner only.
        path = Path(self.hass.config.path(".storage", "netvue_bridge.migration"))
        self.assertEqual(stat.S_IMODE(os.stat(path).st_mode), 0o600)
        backup = json.loads(path.read_text())["data"]
        self.assertEqual(backup["old_entry"]["entry_id"], OLD_ID)
        self.assertEqual(len(backup["entities"]), 19)
        # But the TURN key, removed in 0.24.0: no secret left behind.
        self.assertEqual(backup["old_entry"]["data"], migration.without_turn(OLD_ENTRY["data"]))

        # Second pass: adding Netvue Bridge again, reloading and finishing again
        # change nothing.
        flow = self.hass.config_entries.flow
        result = await flow.async_init(DOMAIN, context={"source": "user"})
        result = await flow.async_configure(result["flow_id"], {})
        self.assertEqual(result["reason"], "already_configured")
        added = list(self.bridge.added)
        await self.hass.config_entries.async_reload(entry.entry_id)
        await self.hass.async_block_till_done()
        await migration.async_finish(self.hass, entry)
        self.assert_migrated(entry, expected)
        self.assertEqual(self.bridge.added, added)

    async def test_an_automation_on_an_entity_and_a_device_keeps_working(self):
        garage_device = dr.async_get(self.hass).async_get_device_by_identifier(
            (OLD, GARAGE), OLD_ID).id
        entry = await self.migrate()
        self.assertTrue(await async_setup_component(self.hass, "automation", {"automation": [
            {"triggers": [{"trigger": "state", "entity_id": "binary_sensor.garage_camera_unavailable",
                           "to": "on"}],
             "actions": [{"event": "garage_down"}]},
            # A device target skips configuration entities such as this button:
            # the device id is checked by a template.
            {"triggers": [{"trigger": "event", "event_type": "restart_garage"}],
             "conditions": [{"condition": "template", "value_template":
                             f"{{{{ 'button.garage_restart_session' in device_entities('{garage_device}') }}}}"}],
             "actions": [{"action": "button.press",
                          "target": {"entity_id": "button.garage_restart_session"}}]},
        ]}))
        self.bridge.cameras["192.168.10.2"]["state"] = "unavailable"
        self.hass.bus.async_fire("restart_garage")
        await self.hass.async_block_till_done()
        self.assertEqual(self.bridge.cameras["192.168.10.2"]["state"], "reconnecting")
        events = []
        self.hass.bus.async_listen("garage_down", events.append)
        self.bridge.cameras["192.168.10.2"]["state"] = "live"
        self.rtsp_available = False
        await entry.runtime_data.async_refresh()
        await self.hass.async_block_till_done()
        self.assertEqual(len(events), 1)

    async def migrate_interrupted(self):
        """A migration interrupted after five entities: the entry and the entities moved."""
        moved = []
        update_platform = er.EntityRegistry.async_update_entity_platform

        def fail_after_five(registry, entity_id, *args, **kwargs):
            if len(moved) == 5:
                raise HomeAssistantError("interrupted")
            moved.append(entity_id)
            return update_platform(registry, entity_id, *args, **kwargs)

        with patch.object(er.EntityRegistry, "async_update_entity_platform", fail_after_five):
            entry = await self.migrate()
        self.assertEqual(entry.state, ConfigEntryState.SETUP_RETRY)
        return entry, moved

    async def test_an_interrupted_migration_resumes_without_loss(self):
        before = self.registries(OLD, OLD_ID)
        expected_counts = len(before[0])
        entry, moved = await self.migrate_interrupted()
        # Nothing lost: every entity is on one of the two entries, under its id.
        (old,) = self.hass.config_entries.async_entries(OLD)
        on_old = self.registries(OLD, OLD_ID)[0]
        on_new = self.registries(DOMAIN, entry.entry_id)[0]
        self.assertEqual((len(on_new), len(on_old) + len(on_new)), (5, expected_counts))
        self.assertEqual(len(old.subentries), 2)

        # Restarted with the old folder meanwhile, the old code recreates the
        # entities already moved on its entry, under new entity ids.
        registry = er.async_get(self.hass)
        for entity_id in moved:
            item = registry.async_get(entity_id)
            registry.async_get_or_create(item.domain, OLD, item.unique_id,
                                         config_entry=old, device_id=item.device_id)
        self.assertEqual(len(self.registries(OLD, OLD_ID)[0]), expected_counts)

        # The next setup removes these duplicates, resumes and finishes.
        await self.hass.config_entries.async_reload(entry.entry_id)
        await self.hass.async_block_till_done()
        self.assert_migrated(entry, self.expected(before, entry.entry_id))

    async def test_a_camera_added_to_netvue_local_meanwhile_stops_the_migration(self):
        """Restarted with the old folder, Netvue Local got a camera Netvue Bridge
        lacks: removing its entry would lose it, so nothing more moves."""
        entry, _ = await self.migrate_interrupted()
        (old,) = self.hass.config_entries.async_entries(OLD)
        self.hass.config_entries.async_add_subentry(old, ConfigSubentry(
            data={"host": "192.168.10.4", "stream_name": "netvue_192_168_10_4", "quality": "hd"},
            subentry_type="camera", title="Porte", unique_id="netvue_192_168_10_4"))
        await self.hass.async_block_till_done()
        on_old = self.registries(OLD, OLD_ID)
        await self.hass.config_entries.async_reload(entry.entry_id)
        await self.hass.async_block_till_done()
        self.assertEqual(self.hass.config_entries.async_entries(OLD), [old])
        self.assertIn("Porte", [subentry.title for subentry in old.subentries.values()])
        self.assertEqual(self.registries(OLD, OLD_ID), on_old)
        issue = ir.async_get(self.hass).async_get_issue(DOMAIN, "old_entry_left")
        self.assertEqual(issue.config_entry_id, entry.entry_id)

    async def test_an_old_netvue_local_folder_left_by_hacs_keeps_the_sessions(self):
        # HACS installs custom_components/netvue_bridge and leaves netvue_local.
        sys.path.insert(0, str(FIXTURES / "netvue_local_double"))
        self.addCleanup(sys.path.remove, str(FIXTURES / "netvue_local_double"))
        # Home Assistant lists the custom integrations once: list them again.
        self.hass.data.pop(loader.DATA_CUSTOM_COMPONENTS, None)
        self.hass.data.get(loader.DATA_INTEGRATIONS, {}).pop(OLD, None)
        self.assertTrue(await async_setup_component(self.hass, OLD, {}))
        await self.hass.async_block_till_done()
        (old,) = self.hass.config_entries.async_entries(OLD)
        self.assertEqual(old.state, ConfigEntryState.LOADED)
        before = self.registries(OLD, OLD_ID)

        entry = await self.migrate()
        # The old entry was emptied of its cameras before its removal: no session stopped.
        self.assertNotIn("DELETE", {method for method, _ in self.bridge.requests})
        self.assert_migrated(entry, self.expected(before, entry.entry_id))

    async def test_a_netvue_bridge_entry_beside_netvue_local_moves_nothing(self):
        entry = ConfigEntry(
            data={}, domain=DOMAIN, title="Netvue Bridge", version=2, minor_version=2,
            source="user", options={}, unique_id=None, discovery_keys={}, subentries_data=())
        self.hass.config_entries._entries[entry.entry_id] = entry
        before = self.registries(OLD, OLD_ID)
        self.assertTrue(await async_setup_component(self.hass, DOMAIN, {}))
        await self.hass.async_block_till_done()
        self.assertEqual(entry.state, ConfigEntryState.LOADED)
        self.assertEqual(self.registries(OLD, OLD_ID), before)
        self.assertIsNotNone(ir.async_get(self.hass).async_get_issue(DOMAIN, "old_entry_left"))

    async def test_add_beside_a_netvue_local_entry_left_adds_a_bridge(self):
        await self.migrate()
        empty = ConfigEntry(
            data={}, domain=OLD, title="Netvue Bridge", version=2, minor_version=2,
            source="user", options={}, unique_id=None, discovery_keys={}, subentries_data=())
        self.hass.config_entries._entries[empty.entry_id] = empty
        # Add hub asks for another bridge, not for this one again through the migration.
        flow = self.hass.config_entries.flow
        result = await flow.async_init(DOMAIN, context={"source": "user"})
        self.assertEqual(result["step_id"], "user")
        result = await flow.async_configure(result["flow_id"], {})
        self.assertEqual((result["type"], result["reason"]), ("abort", "already_configured"))
        self.assertEqual(len(self.hass.config_entries.async_entries(DOMAIN)), 1)

    async def test_a_netvue_local_entry_added_after_the_migration_moves_nothing(self):
        entry = await self.migrate()
        before = self.registries(DOMAIN, entry.entry_id)
        # The old folder left by HACS lets the user add an empty Netvue Local entry.
        empty = ConfigEntry(
            data={}, domain=OLD, title="Netvue Bridge", version=2, minor_version=2,
            source="user", options={}, unique_id=None, discovery_keys={}, subentries_data=())
        self.hass.config_entries._entries[empty.entry_id] = empty
        await self.hass.config_entries.async_reload(entry.entry_id)
        await self.hass.async_block_till_done()
        self.assertEqual(entry.state, ConfigEntryState.LOADED)
        self.assertEqual(self.registries(DOMAIN, entry.entry_id), before)
        self.assertEqual(self.hass.config_entries.async_entries(OLD), [empty])
        issue = ir.async_get(self.hass).async_get_issue(DOMAIN, "old_entry_left")
        self.assertEqual(issue.config_entry_id, entry.entry_id)

    async def test_an_id_already_taken_on_netvue_bridge_stops_before_any_move(self):
        before = self.registries(OLD, OLD_ID)
        # An entity registered on netvue_bridge under a camera's unique id.
        garage_camera = next(item for item in er.async_entries_for_config_entry(
            er.async_get(self.hass), OLD_ID) if item.entity_id == "camera.garage_netvue")
        er.async_get(self.hass).async_get_or_create(
            "camera", DOMAIN, garage_camera.unique_id, suggested_object_id="stray")
        entry = await self.migrate()
        self.assertEqual(entry.state, ConfigEntryState.SETUP_RETRY)
        self.assertEqual(self.registries(OLD, OLD_ID), before)
        self.assertIn("camera.garage_netvue", entry.reason)

    async def test_a_disabled_netvue_local_entry_is_migrated_enabled(self):
        await self.hass.config_entries.async_set_disabled_by(
            OLD_ID, ConfigEntryDisabler.USER)
        await self.hass.async_block_till_done()
        before = self.registries(OLD, OLD_ID)
        entry = await self.migrate()
        self.assertEqual(entry.state, ConfigEntryState.LOADED)
        # Disabled with the entry, enabled again; the user's choice is kept.
        self.assertIsNone(er.async_get(self.hass).async_get("camera.garage_netvue").disabled_by)
        self.assertEqual(er.async_get(self.hass).async_get(
            "button.jardin_restart_session").disabled_by, er.RegistryEntryDisabler.USER)
        self.assertEqual({entity_id for entity_id, item in self.registries(DOMAIN, entry.entry_id)[0].items()
                          if not item[0].endswith("_cause")}, set(self.expected(before, entry.entry_id)[0]))


class OlderEntryTests(HassTestCase):
    """Entries that Netvue Local had not brought to version 2.2."""

    def add_old_entry(self, version: int, minor_version: int, cameras: list[dict]):
        entry = ConfigEntry(
            data={"turn_key_id": "", "turn_api_token": ""}, domain=OLD, title="Netvue Bridge",
            version=version, minor_version=minor_version, source="user", options={},
            unique_id=None, discovery_keys={}, subentries_data=[{
                "data": {"quality": "hd", "frigate_offered": True, **data},
                "subentry_type": "camera", "title": data["host"], "unique_id": data["host"]}
                for data in cameras])
        self.hass.config_entries._entries[entry.entry_id] = entry
        return entry

    async def test_an_entry_from_before_0_6_is_refused(self):
        self.add_old_entry(1, 1, [])
        result = await self.hass.config_entries.flow.async_init(
            DOMAIN, context={"source": "user"})
        self.assertEqual(result["reason"], "migration_too_old")
        self.assertEqual(len(self.hass.config_entries.async_entries(OLD)), 1)

    async def test_an_entry_from_before_0_18_gets_its_stream_names(self):
        # The camera moved from .3; Frigate still read the stream named after it.
        self.add_old_entry(2, 1, [{"host": "192.168.10.2", "frigate_host": "192.168.10.3"},
                                  {"host": "192.168.10.4"}])
        flow = self.hass.config_entries.flow
        result = await flow.async_init(DOMAIN, context={"source": "user"})
        result = await flow.async_configure(result["flow_id"], {})
        await self.hass.async_block_till_done()
        entry = result["result"]
        self.assertEqual({c.data["host"]: c.data["stream_name"] for c in entry.subentries.values()},
                         {"192.168.10.2": "netvue_192_168_10_3",
                          "192.168.10.4": "netvue_192_168_10_4"})
        self.assertFalse(any("frigate_host" in c.data for c in entry.subentries.values()))
        # The backup holds the entry before that change.
        backup = json.loads(Path(self.hass.config.path(
            ".storage", "netvue_bridge.migration")).read_text())["data"]
        self.assertEqual(sum("frigate_host" in s["data"] for s in backup["old_entry"]["subentries"]), 1)
