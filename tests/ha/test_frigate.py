"""Adding Netvue cameras to Frigate, against a fake Frigate API."""

from types import MappingProxyType, SimpleNamespace
from unittest.mock import AsyncMock, patch

from homeassistant import config_entries
from homeassistant.config_entries import ConfigSubentry
from homeassistant.helpers import device_registry as dr, issue_registry as ir

from custom_components.netvue_bridge import frigate
from custom_components.netvue_bridge.frigate import async_add_to_frigate, async_sync_frigate
from harness import HOST, STREAM_NAME, HassTestCase
from test_integration import _translated

STREAM_URL = f"rtsp://127.0.0.1:8554/{STREAM_NAME}"


class FrigateTests(HassTestCase):
    async def asyncSetUp(self) -> None:
        await super().asyncSetUp()
        await self.start_frigate()
        self.reloads = []
        schedule_reload = config_entries.ConfigEntries.async_schedule_reload

        def record_frigate_reload(manager, entry_id):
            # Frigate is not installed here: its reloads are only recorded.
            if manager.async_get_entry(entry_id).domain == "frigate":
                self.reloads.append(entry_id)
            else:
                schedule_reload(manager, entry_id)

        reload = patch.object(config_entries.ConfigEntries, "async_schedule_reload",
                              record_frigate_reload)
        reload.start()
        self.addCleanup(reload.stop)

    async def remove(self, cam):
        self.hass.config_entries.async_remove_subentry(cam.entry, cam.id)
        await self.hass.async_block_till_done()

    def changes(self):
        return [item for item in self.frigate.requests if item[0] != "GET"]

    def refused(self, cam):
        """Placeholders of the camera's repair "Frigate refused it", None without one."""
        issue = ir.async_get(self.hass).async_get_issue("netvue_bridge", f"frigate_refused_{cam.id}")
        if issue is None:
            return None
        self.assertEqual((issue.translation_key, issue.config_entry_id),
                         ("frigate_refused", cam.entry.entry_id))
        return issue.translation_placeholders

    async def test_new_camera_is_added_like_the_frigate_wizard(self):
        frigate = await self.add_frigate_entry()
        await self.create_entry(name="Entrée")
        sources = [f"{STREAM_URL}#backchannel=0", STREAM_URL, "ffmpeg:entree#audio=opus"]
        self.assertEqual(self.changes(), [
            ("PUT", "config/set", {
                "requires_restart": 1,
                "update_topic": "config/cameras/entree/add",
                "config_data": {"cameras": {"entree": {
                    "enabled": True,
                    "ffmpeg": {
                        "inputs": [
                            {"path": f"{STREAM_URL}_sd", "roles": ["detect"]},
                            {"path": STREAM_URL, "roles": ["record"]},
                        ],
                        "output_args": {"record": "preset-record-generic-audio-copy"},
                    },
                    "detect": {"enabled": True, "width": 640, "height": 360, "fps": 5},
                    "objects": {"track": ["person", "car", "dog", "cat"]},
                    "motion": {"mask": {
                        "timestamp": {"friendly_name": "Timestamp", "coordinates":
                                      "0.02,0.02,0.37,0.02,0.37,0.13,0.02,0.13"},
                        "logo": {"friendly_name": "Netvue logo", "coordinates":
                                 "0.8,0.02,0.98,0.02,0.98,0.13,0.8,0.13"},
                    }},
                    "friendly_name": "Entrée",
                }}},
            }, {}),
            ("PUT", "config/set", {
                "requires_restart": 0,
                "config_data": {"go2rtc": {"streams": {"entree": sources}}},
            }, {}),
            ("PUT", "go2rtc/streams/entree", None, {"src": sources[0]}),
        ])
        self.assertEqual(self.reloads, [frigate.entry_id])

        # Offered once: a camera removed from Frigate afterwards does not come back.
        self.frigate.requests.clear()
        entry = self.hass.config_entries.async_entries("netvue_bridge")[0]
        await self.hass.config_entries.async_reload(entry.entry_id)
        await self.hass.async_block_till_done()
        self.assertEqual(self.frigate.requests, [])

    async def test_a_camera_renamed_in_home_assistant_keeps_its_frigate_name(self):
        await self.add_frigate_entry()
        cam = await self.create_entry(name="Entrée")
        subentry = cam.entry.subentries[cam.id]
        self.assertEqual(subentry.data["frigate_camera"], "entree")
        self.hass.config_entries.async_update_subentry(cam.entry, subentry, title="Porte")
        await self.hass.async_block_till_done()
        self.assertEqual(cam.entry.subentries[cam.id].data["frigate_camera"], "entree")

    async def test_a_camera_renamed_in_frigate_is_found_again(self):
        await self.add_frigate_entry()
        cam = await self.create_entry(name="Entrée")
        self.frigate.config = {"cameras": {"porte": {"ffmpeg": {"inputs": [
            {"path": f"{STREAM_URL}_sd", "roles": ["detect"]}]}}}, "go2rtc": {}}
        # Frigate announces itself before its API answers.
        self.frigate.failures = 2
        with patch.object(frigate, "STARTUP_RETRY_DELAY", 0):
            await async_sync_frigate(self.hass, cam.entry)
        self.assertEqual(cam.entry.subentries[cam.id].data["frigate_camera"], "porte")
        # A camera Frigate no longer reads keeps its name.
        self.frigate.config = {"cameras": {}, "go2rtc": {}}
        await async_sync_frigate(self.hass, cam.entry)
        self.assertEqual(cam.entry.subentries[cam.id].data["frigate_camera"], "porte")
        # A Frigate that never answers keeps the names, and says so.
        self.frigate.failures = frigate.STARTUP_ATTEMPTS
        with (patch.object(frigate, "STARTUP_RETRY_DELAY", 0),
              self.assertLogs("custom_components.netvue_bridge", "WARNING") as logs):
            await async_sync_frigate(self.hass, cam.entry)
        self.assertIn("not checked", logs.output[0])
        self.assertEqual(self.frigate.failures, 0)

    async def test_frigate_shows_the_name_the_camera_has_in_home_assistant(self):
        await self.add_frigate_entry()
        self.frigate.config = {"cameras": {
            "entree": {"friendly_name": "Entrée", "ffmpeg": {"inputs": [
                {"path": STREAM_URL, "roles": ["record"]}]}},
            # Without a friendly name, Frigate shows "Garage".
            "garage": {"ffmpeg": {"inputs": [
                {"path": "rtsp://127.0.0.1:8554/netvue_192_168_10_3", "roles": ["record"]}]}},
        }, "go2rtc": {}}
        cam = await self.create_entry(name="Entrée")
        await self.create_entry(host="192.168.10.3", name="Garage")
        self.frigate.requests.clear()
        await async_sync_frigate(self.hass, cam.entry)
        self.assertEqual(self.changes(), [])

        def renamed(name):
            return ("PUT", "config/set", {"requires_restart": 0, "config_data": {
                "cameras": {"entree": {"friendly_name": name}}}}, {})

        # Renamed in the bridge: the entry follows and reloads, Frigate restarts nothing.
        self.bridge.cameras["192.168.10.2"]["name"] = "Porte"
        await self.refresh()
        await async_sync_frigate(self.hass, cam.entry)
        self.assertEqual(self.changes(), [renamed("Porte")])
        # Frigate's nginx caches its GET answers 5 s: Netvue Bridge reads what it wrote.
        self.assertEqual(set(self.frigate.cache_bypass), {"1"})
        # Refused by Frigate: said, the name tried again at the next sync.
        self.frigate.refusals = 1
        with self.assertLogs(frigate.__name__, "WARNING") as logs:
            await async_sync_frigate(self.hass, cam.entry)
        self.assertIn("did not take the cameras' new names", logs.output[-1])
        self.frigate.config["cameras"]["entree"]["friendly_name"] = "Porte"
        # Renamed on its device page: at once.
        self.frigate.requests.clear()
        devices = dr.async_get(self.hass)
        device = devices.async_get_device_by_identifier(("netvue_bridge", cam.id), cam.entry.entry_id)
        devices.async_update_device(device.id, name_by_user="Portail")
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(self.changes(), [renamed("Portail")])
        # Another change of the device leaves Frigate alone.
        self.frigate.requests.clear()
        devices.async_update_device(device.id, sw_version="2")
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(self.frigate.requests, [])
        # Found by a go2rtc stream alone: no camera to rename.
        self.frigate.config = {"cameras": {}, "go2rtc": {"streams": {"entree": [STREAM_URL]}}}
        await async_sync_frigate(self.hass, cam.entry)
        self.assertEqual(self.changes(), [])

    async def test_cameras_are_added_one_after_the_other_with_one_frigate_reload(self):
        await self.create_entry(name="Garage")
        await self.create_entry(host="192.168.10.3", name="Jardin")
        frigate = await self.add_frigate_entry()
        await self.hass.config_entries.async_reload(self.bridge_entry.entry_id)
        await self.hass.async_block_till_done()
        self.assertEqual([method for method, *_ in self.frigate.requests],
                         ["GET", "PUT", "PUT", "PUT"] * 2)
        self.assertEqual(self.reloads, [frigate.entry_id])

    async def test_camera_whose_stream_frigate_reads_is_left_alone(self):
        await self.add_frigate_entry()
        reader = {"ffmpeg": {"inputs": [
            {"path": "rtsp://192.168.1.5/live", "roles": ["record"]},
            {"path": f"rtsp://localhost:8554/{STREAM_NAME}_sd", "roles": ["detect"]},
        ]}}
        for config in (
            # Under another name, read directly or through a go2rtc restream.
            {"cameras": {"other": {}, "porch": reader}, "go2rtc": {}},
            {"cameras": {}, "go2rtc": {"streams": {
                "porch": [f"ffmpeg:rtsp://192.168.1.4:8554/{STREAM_NAME}#video=copy"]}}},
        ):
            with self.subTest(config=config):
                self.frigate.requests.clear()
                self.frigate.config = config
                cam = await self.create_entry(name="Garage")
                self.assertEqual(self.changes(), [])
                self.assertEqual(self.reloads, [])
                data = cam.entry.subentries[cam.id].data
                self.assertEqual((data["frigate_offered"], data["frigate_camera"]),
                                 (True, "porch"))
                await self.remove(cam)

    async def test_name_taken_in_frigate_is_not_overwritten(self):
        await self.add_frigate_entry()
        other = {"ffmpeg": {"inputs": [{"path": "rtsp://192.168.1.5/live", "roles": ["detect"]}]}}
        for config in ({"cameras": {"garage": other}, "go2rtc": {}},
                       {"cameras": {}, "go2rtc": {"streams": {"garage": ["rtsp://192.168.1.9/x"]}}}):
            with self.subTest(config=config):
                self.frigate.config = config
                with self.assertLogs("custom_components.netvue_bridge", "WARNING") as logs:
                    cam = await self.create_entry(name="Garage")
                self.assertIn("already named garage", logs.output[0])
                self.assertEqual(self.changes(), [])
                self.assertIs(cam.entry.state, config_entries.ConfigEntryState.LOADED)
                # Not offered: retried at the next load.
                self.assertNotIn("frigate_offered", cam.entry.subentries[cam.id].data)
                self.assertEqual(self.refused(cam), {
                    "camera": "Garage",
                    "error": "a Frigate camera or go2rtc stream is already named garage"})
                # The repair goes with the camera.
                await self.remove(cam)
                self.assertIsNone(self.refused(cam))

    async def test_camera_removed_while_frigate_answers_is_left_removed(self):
        await self.add_frigate_entry()
        self.frigate.config["go2rtc"]["streams"] = {"porch": [STREAM_URL]}
        cam = await self.create_entry()
        camera = cam.entry.subentries[cam.id]
        await self.remove(cam)
        await async_add_to_frigate(self.hass, cam.entry, [ConfigSubentry(
            data=MappingProxyType({"host": camera.data["host"], "stream_name": STREAM_NAME}),
            subentry_type="camera",
            title=camera.title, unique_id=camera.unique_id, subentry_id=cam.id)])
        self.assertEqual(cam.entry.subentries, {})

    async def test_cameras_of_a_bridge_on_another_host_are_not_offered(self):
        await self.add_frigate_entry()
        cam = await self.create_entry()
        self.frigate.requests.clear()
        entry = cam.entry
        # A Frigate next to HA would get 127.0.0.1, where the remote bridge is not.
        self.hass.config_entries.async_update_entry(
            entry, data={**entry.data, "url": "http://192.0.2.10:8765"})
        camera = entry.subentries[cam.id]
        await async_add_to_frigate(self.hass, entry, [ConfigSubentry(
            data=MappingProxyType({"host": "192.168.1.60", "stream_name": "garden"}),
            subentry_type="camera", title="Garden", unique_id="192.168.1.60")])
        self.assertEqual(self.changes(), [])
        self.assertEqual(camera, entry.subentries[cam.id])

    async def test_refusing_frigate_does_not_block_the_camera(self):
        await self.add_frigate_entry()
        self.frigate.status = 401
        with self.assertLogs("custom_components.netvue_bridge", "WARNING") as logs:
            cam = await self.create_entry()
        self.assertIn("HTTP 401", logs.output[0])
        self.assertIs(cam.entry.state, config_entries.ConfigEntryState.LOADED)
        self.assertEqual(self.reloads, [])
        # Frigate's authenticated port: the user changes its integration's URL.
        self.assertEqual(self.refused(cam), {"camera": "Test",
                                             "error": "GET /api/config: HTTP 401"})
        self.assertTrue(all((await _translated(
            self.hass, "issues", "frigate_refused.description")).values()))

        async def reload():
            with self.assertLogs("custom_components.netvue_bridge", "WARNING"):
                await self.hass.config_entries.async_reload(cam.entry.entry_id)
                await self.hass.async_block_till_done()

        # Frigate starting, or unreachable, tells nothing: the repair stays.
        self.frigate.failures = 1
        await reload()
        self.assertIsNotNone(self.refused(cam))
        await self.frigate.stop()
        await reload()
        self.assertIsNotNone(self.refused(cam))
        await self.frigate.start()
        self.frigate.status = 200
        await self.hass.config_entries.async_reload(cam.entry.entry_id)
        await self.hass.async_block_till_done()
        self.assertTrue(cam.entry.subentries[cam.id].data["frigate_offered"])
        self.assertIsNone(self.refused(cam))

    async def test_frigate_ai_is_left_to_frigate(self):
        """Since 0.22.0 the AI is set up in Frigate alone (docs/frigate.md): Netvue
        Bridge writes neither its prompt, nor its objects, nor its JSON schema."""
        await self.add_frigate_entry()
        cam = await self.create_entry(name="Entrée")
        self.frigate.config = {
            "cameras": {"entree": {"friendly_name": "Entrée", "ffmpeg": {"inputs": [
                {"path": f"{STREAM_URL}_sd", "roles": ["detect"]}]},
                "objects": {"track": ["person", "car"], "genai": {"enabled": True}}}},
            "go2rtc": {},
            "genai": {"gemini": {"provider": "gemini", "roles": ["descriptions"],
                                 "runtime_options": {}}},
            "objects": {"genai": {"enabled": True, "objects": [], "prompt": "Frigate's"}},
        }
        self.frigate.requests.clear()
        await async_sync_frigate(self.hass, cam.entry)
        self.assertEqual(self.changes(), [])

    async def test_frigate_starting_checks_the_camera_names_again(self):
        listeners = []

        async def subscribe(_hass, topic, listener):
            listeners.append((topic, listener))
            return lambda: listeners.remove((topic, listener))

        with (patch.object(frigate.mqtt, "async_wait_for_mqtt_client", AsyncMock(return_value=True)),
              patch.object(frigate.mqtt, "async_subscribe", subscribe),
              patch.object(frigate, "async_sync_frigate", AsyncMock()) as follow):
            cam = await self.create_entry(name="Garage")
            await self.hass.async_block_till_done(wait_background_tasks=True)
            # Only Frigate's start: neither its reviews nor its objects.
            (topic, listener), = listeners
            self.assertEqual(topic, "frigate/available")
            listener(SimpleNamespace(payload="offline"))
            follow.assert_not_called()
            listener(SimpleNamespace(payload="online"))
            await self.hass.async_block_till_done(wait_background_tasks=True)
            follow.assert_awaited_once_with(self.hass, cam.entry)
            await self.hass.config_entries.async_unload(cam.entry.entry_id)
        self.assertEqual(listeners, [])

    async def test_without_mqtt_frigate_starts_are_not_followed(self):
        subscribe = AsyncMock()
        with (patch.object(frigate.mqtt, "async_wait_for_mqtt_client", AsyncMock(return_value=False)),
              patch.object(frigate.mqtt, "async_subscribe", subscribe)):
            cam = await self.create_entry(name="Garage")
            await self.hass.async_block_till_done(wait_background_tasks=True)
        subscribe.assert_not_called()
        self.assertIs(cam.entry.state, config_entries.ConfigEntryState.LOADED)

    async def test_without_enabled_frigate_nothing_is_requested(self):
        frigate = await self.add_frigate_entry()
        await self.hass.config_entries.async_set_disabled_by(
            frigate.entry_id, config_entries.ConfigEntryDisabler.USER)
        cam = await self.create_entry()
        self.assertEqual(self.frigate.requests, [])
        self.assertIs(cam.entry.state, config_entries.ConfigEntryState.LOADED)

    async def test_a_bridge_linking_frigate_is_its_only_writer(self):
        self.bridge.frigate_link = True
        await self.add_frigate_entry()
        cam = await self.create_entry(name="Entrée")
        # Home Assistant gives the bridge the camera's name and mode, nothing to Frigate.
        self.assertEqual(self.bridge.added[-1]["name"], "Entrée")
        self.assertEqual(self.bridge.added[-1]["frigate"], "link")
        self.assertEqual(self.changes(), [])
        # The bridge linked it: the next update stores the Frigate camera, and
        # the next session (after an address change) adopts it.
        await cam.entry.runtime_data.async_refresh()
        await self.hass.async_block_till_done()
        data = cam.entry.subentries[cam.id].data
        self.assertEqual((data["frigate_offered"], data["frigate_camera"]),
                         (True, self.bridge.cameras[HOST]["stream_name"]))
        # A rename on the device page reaches the bridge, not Frigate; the link stays.
        device = dr.async_get(self.hass).async_get_device_by_identifier(
            ("netvue_bridge", cam.id), cam.entry.entry_id)
        dr.async_get(self.hass).async_update_device(device.id, name_by_user="Porte")
        await self.hass.async_block_till_done(wait_background_tasks=True)
        await cam.entry.runtime_data.async_refresh()
        await self.hass.async_block_till_done()
        self.assertEqual(self.bridge.cameras[HOST]["name"], "Porte")
        self.assertEqual(self.bridge.cameras[HOST]["frigate"]["mode"], "link")
        self.assertEqual(self.changes(), [])
        # Unlinked in the bridge's page: Home Assistant follows, and links nothing again.
        self.bridge.cameras[HOST]["frigate"] = {"mode": "", "key": "", "state": "off"}
        await self.refresh()
        await self.refresh()
        self.assertFalse(cam.entry.subentries[cam.id].data["frigate"])
        self.assertEqual(self.bridge.cameras[HOST]["frigate"]["mode"], "")

    async def test_a_camera_offered_by_home_assistant_is_adopted_by_the_bridge(self):
        await self.add_frigate_entry()
        cam = await self.create_entry(name="Entrée")
        self.assertEqual(cam.entry.subentries[cam.id].data["frigate_camera"], "entree")
        writes = len(self.changes())
        # The bridge now links Frigate: it takes on the camera Home Assistant added.
        self.bridge.frigate_link, self.bridge.frigate_key = True, "entree"
        await cam.entry.runtime_data.async_refresh()
        await self.hass.async_block_till_done()
        self.assertEqual(self.bridge.updated[-1], (HOST, {"frigate": "adopt"}))
        self.assertEqual(self.bridge.cameras[HOST]["frigate"]["key"], "entree")
        self.assertEqual(len(self.changes()), writes)

    async def test_a_link_conflict_is_a_repair_but_frigate_s_own_camera_is_left_alone(self):
        self.bridge.frigate_link = True
        self.bridge.frigate_conflict = "key_exists"
        cam = await self.create_entry(name="Garage " + "x" * 70)
        self.assertEqual(len(self.bridge.added[-1]["name"]), 64)
        await cam.entry.runtime_data.async_refresh()
        await self.hass.async_block_till_done()
        issue_id = f"frigate_conflict_{cam.id}"
        issue = ir.async_get(self.hass).async_get_issue("netvue_bridge", issue_id)
        self.assertEqual(issue.translation_placeholders["error"], "key_exists")
        # The link turned off on the bridge: the repair goes with it.
        self.bridge.frigate_link = False
        await cam.entry.runtime_data.async_refresh()
        await self.hass.async_block_till_done()
        self.assertIsNone(ir.async_get(self.hass).async_get_issue("netvue_bridge", issue_id))
        self.bridge.frigate_link = True
        # A Frigate camera of its own reads the stream: no repair, never taken on.
        self.bridge.cameras[HOST]["frigate"]["error"] = "stream_in_use:garage_cam"
        added = len(self.bridge.added)
        for _ in range(2):
            await cam.entry.runtime_data.async_refresh()
            await self.hass.async_block_till_done()
        self.assertIsNone(ir.async_get(self.hass).async_get_issue("netvue_bridge", issue_id))
        self.assertEqual(len(self.bridge.added), added)
        self.assertEqual(self.bridge.cameras[HOST]["frigate"]["mode"], "link")
        self.assertEqual(self.changes(), [])

    async def test_a_camera_left_out_of_frigate_is_not_added(self):
        await self.add_frigate_entry()
        await self.setup_bridge()
        result = await self.camera_flow({"name": "Garage", "host": HOST, "frigate": False})
        self.assertEqual(result["type"], "create_entry", result)
        await self.hass.async_block_till_done()
        self.assertEqual(self.changes(), [])
        self.bridge.frigate_link = True
        await self.bridge_entry.runtime_data.async_refresh()
        await self.hass.async_block_till_done()
        self.assertEqual(self.bridge.cameras[HOST]["frigate"]["mode"], "")

    async def test_a_camera_moved_to_a_new_address_keeps_its_frigate_stream(self):
        await self.add_frigate_entry()
        cam = await self.create_entry(name="Entrée")
        self.frigate.requests.clear()
        manager = self.hass.config_entries.subentries
        result = await manager.async_init((cam.entry.entry_id, "camera"),
                                          context={"source": "reconfigure", "subentry_id": cam.id})
        await manager.async_configure(result["flow_id"], {"name": "Entrée", "host": "192.168.10.9"})
        await self.hass.async_block_till_done()
        # Frigate reads the same bridge stream, now from the new address.
        self.assertEqual(self.frigate.requests, [])
        self.assertEqual(self.bridge.cameras["192.168.10.9"]["rtsp_url"], STREAM_URL)
        self.assertEqual(cam.entry.subentries[cam.id].data["frigate_camera"], "entree")

    async def test_camera_offered_before_names_were_stored_gets_its_name_from_frigate(self):
        await self.add_frigate_entry()
        self.frigate.config = {"cameras": {"entree": {"ffmpeg": {"inputs": [
            {"path": STREAM_URL, "roles": ["detect"]}]}}}, "go2rtc": {}}
        cam = await self.create_entry(name="Entrée")
        subentry = cam.entry.subentries[cam.id]
        self.hass.config_entries.async_update_subentry(cam.entry, subentry, data={
            "host": subentry.data["host"], "stream_name": STREAM_NAME, "frigate_offered": True})
        self.frigate.requests.clear()
        await self.hass.config_entries.async_reload(cam.entry.entry_id)
        await self.hass.async_block_till_done()
        self.assertEqual(self.frigate.requests, [])  # offered: not added again
        await async_sync_frigate(self.hass, cam.entry)
        self.assertEqual(cam.entry.subentries[cam.id].data["frigate_camera"], "entree")
        # Frigate showed "Entree"; it now shows the name in Home Assistant.
        self.assertEqual(self.changes(), [("PUT", "config/set", {"requires_restart": 0, "config_data": {
            "cameras": {"entree": {"friendly_name": "Entrée"}}}}, {})])
