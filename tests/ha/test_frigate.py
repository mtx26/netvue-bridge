"""Adding Netvue cameras to Frigate, against a fake Frigate API."""

import asyncio
from types import MappingProxyType, SimpleNamespace
from unittest.mock import AsyncMock, patch

from aiohttp import ClientResponseError, InvalidURL, RequestInfo

from homeassistant import config_entries
from homeassistant.config_entries import ConfigSubentry
from homeassistant.helpers import device_registry as dr, issue_registry as ir
from multidict import CIMultiDict, CIMultiDictProxy
from yarl import URL

from custom_components.netvue_bridge import frigate
from custom_components.netvue_bridge.frigate import async_add_to_frigate, async_sync_frigate
from custom_components.netvue_bridge.rtsp import rtsp_password
from harness import HOST, STREAM_NAME, Camera, FakeBridge, FakeFrigate, HassTestCase
from test_integration import _fields, _translated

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
        await self.hass.async_block_till_done(wait_background_tasks=True)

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
                    "detect": {"enabled": True, "width": 640, "height": 360},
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
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(self.frigate.requests, [])

    async def test_without_the_substream_frigate_detects_on_the_main_stream(self):
        # NETVUE_SUB_STREAM=0: no `_sd` stream to detect on, the HD stream at 720p.
        self.bridge.sub_stream = False
        await self.add_frigate_entry()
        await self.create_entry(name="Entrée")
        camera = self.changes()[0][2]["config_data"]["cameras"]["entree"]
        self.assertEqual(camera["ffmpeg"]["inputs"], [{"path": STREAM_URL, "roles": ["detect", "record"]}])
        self.assertEqual(camera["detect"], {"enabled": True, "width": 1280, "height": 720})

    async def test_an_sd_camera_is_detected_on_its_sd_stream(self):
        # Its `_sd` stream is its main stream, whatever NETVUE_SUB_STREAM: still
        # right once the camera is switched to HD.
        self.bridge.sub_stream = False
        await self.add_frigate_entry()
        await self.setup_bridge()
        result = await self.camera_flow({"name": "Entrée", "host": HOST, "quality": "sd"})
        self.assertEqual(result["type"], "create_entry", result)
        await self.hass.async_block_till_done(wait_background_tasks=True)
        camera = self.changes()[0][2]["config_data"]["cameras"]["entree"]
        self.assertEqual(camera["ffmpeg"]["inputs"], [{"path": f"{STREAM_URL}_sd", "roles": ["detect"]},
                                                      {"path": STREAM_URL, "roles": ["record"]}])

    async def test_a_camera_renamed_in_home_assistant_keeps_its_frigate_name(self):
        await self.add_frigate_entry()
        cam = await self.create_entry(name="Entrée")
        subentry = cam.entry.subentries[cam.id]
        self.assertEqual(subentry.data["frigate_camera"], "entree")
        self.hass.config_entries.async_update_subentry(cam.entry, subentry, title="Porte")
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(cam.entry.subentries[cam.id].data["frigate_camera"], "entree")

    async def test_a_bridge_on_another_rtsp_port_is_read_there_by_frigate(self):
        # --rtsp-listen on 9554 (#105): Frigate gets the streams there and Home
        # Assistant finds them there, not on 8554.
        self.bridge.rtsp_port = 9554
        await self.add_frigate_entry()
        cam = await self.create_entry(name="Entrée")
        url = STREAM_URL.replace(":8554/", ":9554/")
        inputs = self.changes()[0][2]["config_data"]["cameras"]["entree"]["ffmpeg"]["inputs"]
        self.assertEqual([item["path"] for item in inputs], [f"{url}_sd", url])
        self.frigate.config = {"cameras": {"porte": {"ffmpeg": {"inputs": [
            {"path": f"{url}_sd", "roles": ["detect"]}]}}}, "go2rtc": {}}
        await async_sync_frigate(self.hass, cam.entry)
        self.assertEqual(cam.entry.subentries[cam.id].data["frigate_camera"], "porte")
        self.frigate.config = {"cameras": {"autre": {"ffmpeg": {"inputs": [
            {"path": f"{STREAM_URL}_sd", "roles": ["detect"]}]}}}, "go2rtc": {}}
        await async_sync_frigate(self.hass, cam.entry)
        self.assertEqual(cam.entry.subentries[cam.id].data["frigate_camera"], "porte")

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

    async def test_a_frigate_cutting_its_connections_while_it_starts_is_waited_for(self):
        await self.add_frigate_entry()
        cam = await self.create_entry(name="Entrée")
        self.frigate.config = {"cameras": {"porte": {"ffmpeg": {"inputs": [
            {"path": f"{STREAM_URL}_sd", "roles": ["detect"]}]}}}, "go2rtc": {}}
        # Its port is open before its API: no HTTP status, the connection is cut.
        self.frigate.drops = 2
        with patch.object(frigate, "STARTUP_RETRY_DELAY", 0):
            await async_sync_frigate(self.hass, cam.entry)
        self.assertEqual(self.frigate.drops, 0)
        self.assertEqual(cam.entry.subentries[cam.id].data["frigate_camera"], "porte")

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
        # This host's bridge: streams without credentials, no password to follow (#78).
        self.assertEqual(self.frigate.requests, [("GET", "config", None, {})])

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
        # Frigate chosen in the bridge settings: the entry reloads and offers them.
        await self.reconfigure_bridge({"frigate": {"frigate_entry": frigate.entry_id}})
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

    async def second_bridge_camera(self, name: str, host: str = HOST) -> Camera:
        """A camera of a second bridge, on 127.0.0.2, offered to the same Frigate."""
        remote = await self.add_bridge()
        entry = await self.setup_bridge(frigate=self.frigate_entry.entry_id, bridge=remote)
        result = await self.camera_flow({"name": name, "host": host}, entry=entry)
        self.assertEqual(result["type"], "create_entry", result)
        await self.hass.async_block_till_done(wait_background_tasks=True)
        return Camera(entry, next(iter(entry.subentries)))

    async def test_same_title_on_two_bridges_keeps_the_first(self):
        self.frigate.keeps = True
        self.frigate_entry = await self.add_frigate_entry()
        first = await self.create_entry(name="Jardin")
        self.frigate.requests.clear()
        with self.assertLogs("custom_components.netvue_bridge", "WARNING") as logs:
            cam = await self.second_bridge_camera("Jardin")
        self.assertIn("already named jardin", logs.output[0])
        self.assertEqual(self.changes(), [])
        self.assertNotIn("frigate_offered", cam.entry.subentries[cam.id].data)
        self.assertEqual(self.refused(cam), {
            "camera": "Jardin", "error": "a Frigate camera or go2rtc stream is already named jardin"})
        self.assertEqual(first.entry.subentries[first.id].data["frigate_camera"], "jardin")

    async def test_same_stream_on_two_bridges_is_a_camera_of_each(self):
        # Two homes, a camera at the same address on each: the same stream name on two
        # bridges with the same RTSP port.
        self.frigate.keeps = True
        self.frigate_entry = await self.add_frigate_entry()
        first = await self.create_entry(name="Jardin")
        self.frigate.requests.clear()
        cam = await self.second_bridge_camera("Atelier")
        data = cam.entry.subentries[cam.id].data
        self.assertEqual((data.get("frigate_offered"), data.get("frigate_camera")), (True, "atelier"))
        added = self.changes()[0][2]["config_data"]["cameras"]["atelier"]
        self.assertIn(f"@127.0.0.2:8554/{STREAM_NAME}", added["ffmpeg"]["inputs"][0]["path"])
        self.frigate.requests.clear()
        # Each bridge's sync finds its own camera and leaves the other's name alone.
        for entry in (first.entry, cam.entry):
            await async_sync_frigate(self.hass, entry)
        self.assertEqual(self.changes(), [])
        self.assertEqual(first.entry.subentries[first.id].data["frigate_camera"], "jardin")
        self.assertEqual(cam.entry.subentries[cam.id].data["frigate_camera"], "atelier")

    async def test_cameras_of_two_bridges_go_to_frigate_one_at_a_time(self):
        # Home Assistant loads both bridges at once, each with a camera titled Jardin
        # not offered yet: Frigate was down when they were added.
        self.frigate.keeps = True
        self.frigate_entry = await self.add_frigate_entry()
        self.frigate.status = 503
        with self.assertLogs("custom_components.netvue_bridge", "WARNING"):
            cams = [await self.create_entry(name="Jardin"), await self.second_bridge_camera("Jardin")]
        self.frigate.status = 200
        self.frigate.requests.clear()
        self.frigate.hold = asyncio.Event()
        with self.assertLogs("custom_components.netvue_bridge", "WARNING") as logs:
            await asyncio.gather(*(self.hass.config_entries.async_reload(cam.entry.entry_id)
                                   for cam in cams))
            while not self.frigate.requests:
                await asyncio.sleep(0.01)
            # Long enough for the other load to ask Frigate too, were it let.
            await asyncio.sleep(0.3)
            self.frigate.hold.set()
            await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertIn("already named jardin", "\n".join(logs.output))
        offered = [cam.entry.subentries[cam.id].data.get("frigate_camera") for cam in cams]
        self.assertEqual(sorted(map(str, offered)), ["None", "jardin"])
        self.assertEqual(list(self.frigate.config["cameras"]), ["jardin"])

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

    async def test_cameras_of_a_bridge_on_another_host_are_offered_at_its_address(self):
        """Frigate reads the stream where Home Assistant reads it: on the bridge's host,
        with the RTSP credentials derived from its API token."""
        await self.add_frigate_entry()
        cam = await self.create_entry()
        self.frigate.requests.clear()
        entry = cam.entry
        # Without the reload to that unreachable bridge, which would unload the entry.
        with patch.object(config_entries.ConfigEntries, "async_schedule_reload"):
            self.hass.config_entries.async_update_entry(
                entry, data={**entry.data, "url": "http://192.0.2.10:8765", "api_token": "token"})
            # A camera the bridge has not reported yet: detected on its `_sd` stream.
            await async_add_to_frigate(self.hass, entry, [ConfigSubentry(
                data=MappingProxyType({"host": "192.168.1.60", "stream_name": "garden"}),
                subentry_type="camera", title="Garden", unique_id="192.168.1.60")])
        url = f"rtsp://netvue:{rtsp_password('token')}@192.0.2.10:8554/garden"
        self.assertEqual(len(self.changes()), 3)  # camera, go2rtc stream, live stream
        camera, streams = (body["config_data"] for _, _, body, _ in self.changes()[:2])
        self.assertEqual(camera["cameras"]["garden"]["ffmpeg"]["inputs"], [
            {"path": f"{url}_sd", "roles": ["detect"]}, {"path": url, "roles": ["record"]}])
        self.assertEqual(streams["go2rtc"]["streams"]["garden"],
                         [f"{url}#backchannel=0", url, "ffmpeg:garden#audio=opus"])

    async def test_a_new_bridge_token_reaches_frigate(self):
        """A bridge on another host: Frigate reads its streams with a password derived
        from its API token. Once Home Assistant has the new token, Frigate's URLs of
        those streams get the new password, without restarting Frigate (#78)."""
        remote = FakeBridge("127.0.0.2")
        remote.api_token = old_token = "old-token-0123456789"
        await remote.start()
        self.addAsyncCleanup(remote.stop)
        frigate_entry = await self.add_frigate_entry()
        flow = self.hass.config_entries.flow
        result = await flow.async_init("netvue_bridge", context={"source": "user"})
        await flow.async_configure(result["flow_id"], {
            "connection": {"url": remote.url, "api_token": old_token},
            "frigate": {"frigate_entry": frigate_entry.entry_id}})
        await self.hass.async_block_till_done(wait_background_tasks=True)
        cam = await self.create_entry(name="Entrée")
        # A camera not offered to Frigate: its stream is left alone.
        result = await self.camera_flow({"name": "Garage", "host": "192.168.10.3",
                                         "frigate": False})
        self.assertEqual(result["type"], "create_entry", result)
        await self.hass.async_block_till_done(wait_background_tasks=True)
        [garage] = [subentry.data["stream_name"] for subentry in cam.entry.subentries.values()
                    if subentry.title == "Garage"]

        def url(token, stream=STREAM_NAME, host="127.0.0.2"):
            return f"rtsp://netvue:{rtsp_password(token)}@{host}:8554/{stream}"

        old = url(old_token)
        self.assertEqual(self.changes()[0][2]["config_data"]["cameras"]["entree"]["ffmpeg"]
                         ["inputs"][1]["path"], old)
        # Frigate as Netvue Bridge left it, with an input argument set by hand; then
        # sources Netvue Bridge leaves alone.
        self.frigate.config = {"cameras": {
            "entree": {"friendly_name": "Entrée", "ffmpeg": {"inputs": [
                {"path": f"{old}_sd", "roles": ["detect"], "global_args": [],
                 "input_args": "preset-rtsp-restream"},
                {"path": old, "roles": ["record"], "global_args": [], "hwaccel_args": []}]}},
            # A second camera of Frigate on the same stream.
            "porche": {"ffmpeg": {"inputs": [
                {"path": f"{old}_sd", "roles": ["detect"]}, {"path": old, "roles": ["record"]}]}},
            # Frigate on the bridge's host reads its loopback without credentials.
            "local": {"ffmpeg": {"inputs": [
                {"path": f"rtsp://127.0.0.1:8554/{STREAM_NAME}_sd", "roles": ["detect"]}]}},
            # Changed in Frigate between its two reads: left to the next sync.
            "late": {"ffmpeg": {"inputs": [{"path": old, "roles": ["record"]}]}},
            "swapped": {"ffmpeg": {"inputs": [
                {"path": f"{old}_sd", "roles": ["detect"]}, {"path": old, "roles": ["record"]}]}},
        }, "go2rtc": {"streams": {
            "entree": [f"{old}#backchannel=0", old, "ffmpeg:entree#audio=opus"],
            "copy": f"ffmpeg:{old}#video=copy",
            # A password Frigate reads from its own secret or set by hand, another host,
            # port, stream or user, a camera not offered.
            "secret": [f"rtsp://netvue:{{FRIGATE_NETVUE}}@127.0.0.2:8554/{STREAM_NAME}"],
            "hand_set": [f"rtsp://netvue:deadbeef@127.0.0.2:8554/{STREAM_NAME}"],
            "other_host": [url(old_token, host="192.0.2.99")],
            "other_port": [f"rtsp://netvue:{rtsp_password(old_token)}@127.0.0.2:554/{STREAM_NAME}"],
            "other_stream": [url(old_token, "netvue_other")],
            "other_user": [f"rtsp://admin:{rtsp_password(old_token)}@127.0.0.2:8554/{STREAM_NAME}"],
            "not_offered": [url(old_token, garage)],
            # Its bridge URL second: go2rtc keeps the first source until Frigate restarts.
            "mixed": ["ffmpeg:entree#audio=opus", old],
        }}}
        masked = self.frigate._masked

        def read_before_changes():
            """GET config, read before raw_paths: without the camera added since, and
            with the inputs of another in their order of then."""
            config = masked()
            del config["cameras"]["late"]
            config["cameras"]["swapped"]["ffmpeg"]["inputs"].reverse()
            return config

        self.frigate._masked = read_before_changes
        self.frigate.requests.clear()
        await async_sync_frigate(self.hass, cam.entry)
        self.assertEqual(self.changes(), [])

        # The token changes on the bridge, Home Assistant asks for it and reloads.
        remote.api_token = new_token = "new-token-0123456789"
        await self.refresh()
        [reauth] = [progress for progress in flow.async_progress_by_handler("netvue_bridge")
                    if progress["context"]["source"] == "reauth"]
        result = await flow.async_configure(reauth["flow_id"], {"api_token": new_token})
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(result["reason"], "reauth_successful")
        new = url(new_token)
        # One input already given the new password by hand: written as it is.
        self.frigate.config["cameras"]["porche"]["ffmpeg"]["inputs"][0]["path"] = f"{new}_sd"
        entree_camera, porche_camera, entree_go2rtc, entree_live, *others = expected = [
            # The camera's ffmpeg restarts with its new inputs; Frigate does not.
            ("PUT", "config/set", {
                "requires_restart": 0, "update_topic": "config/cameras/entree/ffmpeg",
                "config_data": {"cameras": {"entree": {"ffmpeg": {"inputs": [
                    {"path": f"{new}_sd", "roles": ["detect"],
                     "input_args": "preset-rtsp-restream"},
                    {"path": new, "roles": ["record"]}]}}}}}, {}),
            ("PUT", "config/set", {
                "requires_restart": 0, "update_topic": "config/cameras/porche/ffmpeg",
                "config_data": {"cameras": {"porche": {"ffmpeg": {"inputs": [
                    {"path": f"{new}_sd", "roles": ["detect"]},
                    {"path": new, "roles": ["record"]}]}}}}}, {}),
            # One go2rtc stream at a time; go2rtc takes its first source at once, all of
            # them at Frigate's next restart.
            ("PUT", "config/set", {"requires_restart": 0, "config_data": {"go2rtc": {"streams": {
                "entree": [f"{new}#backchannel=0", new, "ffmpeg:entree#audio=opus"]}}}}, {}),
            ("PUT", "go2rtc/streams/entree", None, {"src": f"{new}#backchannel=0"}),
            ("PUT", "config/set", {"requires_restart": 0, "config_data": {"go2rtc": {"streams": {
                "copy": [f"ffmpeg:{new}#video=copy"]}}}}, {}),
            ("PUT", "go2rtc/streams/copy", None, {"src": f"ffmpeg:{new}#video=copy"}),
            ("PUT", "config/set", {"requires_restart": 0, "config_data": {"go2rtc": {"streams": {
                "mixed": ["ffmpeg:entree#audio=opus", new]}}}}, {}),
        ]
        # Frigate refusing both cameras and a go2rtc stream: said, the other streams
        # changed all the same, the refused ones at the next sync. The cameras changed in
        # Frigate meanwhile: said, left alone.
        self.frigate.refusals = 3
        self.frigate.requests.clear()
        with self.assertLogs(frigate.__name__, "WARNING") as logs:
            await async_sync_frigate(self.hass, cam.entry)
        self.assertEqual(self.changes(), [entree_camera, porche_camera, entree_go2rtc, *others])
        for warning in ("late changed while", "swapped changed while",
                        "did not take the bridge's new RTSP password (entree: PUT /api/config/set:"
                        " HTTP 400; porche: PUT /api/config/set: HTTP 400; entree: PUT"):
            self.assertTrue(any(warning in line for line in logs.output), (warning, logs.output))
        self.assertNotIn(rtsp_password(new_token), "\n".join(logs.output))
        self.frigate.requests.clear()
        await async_sync_frigate(self.hass, cam.entry)
        self.assertEqual(self.changes(), expected)

        # Frigate has it: nothing more to change.
        self.frigate.config["cameras"]["entree"]["ffmpeg"]["inputs"] = inputs = [
            {"path": f"{new}_sd", "roles": ["detect"]}, {"path": new, "roles": ["record"]}]
        self.frigate.config["cameras"]["porche"]["ffmpeg"]["inputs"][1]["path"] = new
        self.frigate.config["go2rtc"]["streams"].update(
            entree=[f"{new}#backchannel=0", new, "ffmpeg:entree#audio=opus"],
            copy=[f"ffmpeg:{new}#video=copy"], mixed=["ffmpeg:entree#audio=opus", new])
        self.frigate.requests.clear()
        await async_sync_frigate(self.hass, cam.entry)
        self.assertEqual(self.changes(), [])

        # Frigate not giving its paths: said, tried again at its next start.
        raw_paths, self.frigate._raw_paths = self.frigate._raw_paths, lambda: 1 / 0
        with self.assertLogs(frigate.__name__, "WARNING") as logs:
            await async_sync_frigate(self.hass, cam.entry)
        self.assertIn("did not take the bridge's new RTSP password "
                      "(GET /api/config/raw_paths: HTTP 500)", logs.output[0])
        self.frigate._raw_paths = raw_paths

        # Inputs Netvue Bridge did not write: raw_paths gives the value of a {FRIGATE_*}
        # variable, in any form, and a camera's inputs are written together. The camera
        # is left to the user rather than another secret written in clear.
        inputs[1]["path"] = old
        for extra in ("rtsp://admin:secret@127.0.0.1:8554/entree",  # Frigate's restream
                      "rtsp://192.168.1.5/audio?pwd=secret",  # another source
                      f"{old}_sd?key=secret",  # a bridge URL with another secret
                      f"rtsp://netvue:secret@127.0.0.2:8554/{STREAM_NAME}_sd"):
            with self.subTest(extra=extra):
                inputs.append({"path": extra, "roles": ["audio"]})
                self.frigate.requests.clear()
                with self.assertLogs(frigate.__name__, "WARNING") as logs:
                    await async_sync_frigate(self.hass, cam.entry)
                self.assertTrue(any("entree reads another source or a bridge URL set by hand"
                                    in line for line in logs.output), logs.output)
                self.assertEqual(self.changes(), [])
                del inputs[2]
        inputs[1]["path"] = new

        # Frigate set by hand to a token Home Assistant does not have yet: kept, as
        # only a password the bridge accepts is written.
        remote.api_token = newer_token = "newer-token-0123456789"
        self.frigate.config["go2rtc"]["streams"]["entree"] = [url(newer_token)]
        self.frigate.requests.clear()
        await async_sync_frigate(self.hass, cam.entry)
        self.assertEqual(self.changes(), [])

        # No camera offered to Frigate any more: its paths are not even read.
        remote.api_token = new_token
        subentry = cam.entry.subentries[cam.id]
        self.hass.config_entries.async_update_subentry(cam.entry, subentry, data={
            key: value for key, value in subentry.data.items() if key != "frigate_offered"})
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.frigate.requests.clear()
        await async_sync_frigate(self.hass, cam.entry)
        self.assertNotIn("config/raw_paths", [path for _, path, *_ in self.frigate.requests])

    def test_a_failed_frigate_call_never_tells_its_url(self):
        """The URL of a go2rtc change carries the source (`src=`), which can hold the
        bridge's RTSP password: the warnings and repairs give only the status."""
        url = URL("http://frigate:5005/api/go2rtc/streams/entree").with_query(
            src="rtsp://netvue:0123456789abcdef0123456789abcdef@192.168.1.20:8554/cam")
        info = RequestInfo(url, "PUT", CIMultiDictProxy(CIMultiDict()), url)
        self.assertEqual(frigate._reason(ClientResponseError(info, (), status=307)), "HTTP 307")
        self.assertEqual(frigate._reason(InvalidURL(url)), "InvalidURL")
        self.assertEqual(frigate._reason(frigate.FrigateError("PUT /api/x: HTTP 400", 400)),
                         "PUT /api/x: HTTP 400")

    async def test_a_slow_frigate_does_not_hold_home_assistant(self):
        """Home Assistant waits for an entry's tasks before it has started: offering
        the cameras to Frigate, which may take long, must not be one of them."""
        await self.add_frigate_entry()
        await self.setup_bridge()
        self.frigate.hold = asyncio.Event()
        result = await self.camera_flow({"name": "Entrée", "host": HOST})
        self.assertEqual(result["type"], "create_entry", result)
        await asyncio.wait_for(self.hass.async_block_till_done(), 3)
        self.assertEqual(self.bridge_entry.state, config_entries.ConfigEntryState.LOADED)
        self.frigate.hold.set()
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(self.bridge_entry.subentries[next(iter(self.bridge_entry.subentries))]
                         .data["frigate_camera"], "entree")

    async def test_an_add_cut_off_by_an_unload_says_what_is_missing(self):
        """Unloading the entry cancels its background tasks: a camera created in
        Frigate without its go2rtc stream is reported, as when Frigate refuses it."""
        cam = await self.create_entry(name="Entrée")
        puts, blocked = [], asyncio.Event()

        async def request(method, path, **_):
            if method == "GET":
                return {"cameras": {}, "go2rtc": {}}
            puts.append(path)
            if len(puts) == 2:
                blocked.set()
                await asyncio.Event().wait()
            return {}

        task = asyncio.ensure_future(frigate._async_add_camera(
            self.hass, cam.entry, cam.entry.subentries[cam.id], request))
        await blocked.wait()
        with self.assertLogs("custom_components.netvue_bridge.frigate", "WARNING") as logs:
            task.cancel()
            with self.assertRaises(asyncio.CancelledError):
                await task
        self.assertIn("but not its go2rtc stream", logs.output[0])

    async def cut_off_add(self, at: int, error: Exception):
        """Offer a camera to Frigate, `error` raised once Frigate answered its `at`-th
        change; the camera and the warnings."""
        frigate_entry = await self.add_frigate_entry()
        self.frigate.status = 503  # starting: the camera waits
        with self.assertLogs("custom_components.netvue_bridge", "WARNING"):
            cam = await self.create_entry(name="Entrée")
        self.frigate.status = 200
        request, changes = frigate._requester(self.hass, frigate_entry), []

        async def cut_off(method, path, **kwargs):
            answer = await request(method, path, **kwargs)
            if method != "GET":
                changes.append(path)
                if len(changes) == at:
                    raise error
            return answer

        with self.assertLogs("custom_components.netvue_bridge", "WARNING") as logs:
            await frigate._async_add_camera(
                self.hass, cam.entry, cam.entry.subentries[cam.id], cut_off)
        self.assertNotIn("frigate_offered", cam.entry.subentries[cam.id].data)
        return cam, logs.output

    async def assert_stream_added_at_the_next_load(self, cam):
        # Frigate has the camera, without its go2rtc stream.
        self.frigate.config["cameras"]["entree"] = {"ffmpeg": {"inputs": [
            {"path": f"{STREAM_URL}_sd", "roles": ["detect"]},
            {"path": STREAM_URL, "roles": ["record"]}]}}
        self.frigate.requests.clear()
        await self.hass.config_entries.async_reload(cam.entry.entry_id)
        await self.hass.async_block_till_done(wait_background_tasks=True)
        sources = [f"{STREAM_URL}#backchannel=0", STREAM_URL, "ffmpeg:entree#audio=opus"]
        self.assertEqual(self.changes(), [
            ("PUT", "config/set", {
                "requires_restart": 0,
                "config_data": {"go2rtc": {"streams": {"entree": sources}}},
            }, {}),
            ("PUT", "go2rtc/streams/entree", None, {"src": sources[0]}),
        ])
        self.assertEqual(cam.entry.subentries[cam.id].data["frigate_camera"], "entree")
        self.assertIsNone(self.refused(cam))

    async def test_a_camera_added_without_its_go2rtc_stream_gets_it_at_the_next_load(self):
        cam, logs = await self.cut_off_add(2, frigate.FrigateError(
            "PUT /api/config/set: HTTP 500", 500))
        self.assertIn("but not its go2rtc stream (PUT /api/config/set: HTTP 500)", logs[0])
        self.assertEqual(self.refused(cam), {
            "camera": "Entrée",
            "error": "go2rtc entree: PUT /api/config/set: HTTP 500"})
        await self.assert_stream_added_at_the_next_load(cam)

    async def test_a_camera_frigate_took_too_late_gets_its_go2rtc_stream_at_the_next_load(self):
        cam, logs = await self.cut_off_add(1, TimeoutError())
        # Frigate may have it: no advice to add it again.
        self.assertIn("Camera Entrée is not in Frigate yet (TimeoutError)", logs[0])
        self.assertNotIn("wizard", logs[0])
        await self.assert_stream_added_at_the_next_load(cam)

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
                await self.hass.async_block_till_done(wait_background_tasks=True)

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
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertTrue(cam.entry.subentries[cam.id].data["frigate_offered"])
        self.assertIsNone(self.refused(cam))

    async def test_an_answer_that_is_not_frigates_is_a_refusal(self):
        await self.add_frigate_entry()
        # Another service at the URL of the Frigate integration: JSON, but no configuration.
        self.frigate.config = ["not", "a", "configuration"]
        with self.assertLogs("custom_components.netvue_bridge", "WARNING") as logs:
            cam = await self.create_entry()
        self.assertIn("was not added to Frigate", logs.output[0])
        self.assertEqual(self.refused(cam), {"camera": "Test",
                                             "error": "GET /api/config: invalid response"})
        self.assertEqual(self.changes(), [])
        self.assertNotIn("frigate_offered", cam.entry.subentries[cam.id].data)
        self.assertIs(cam.entry.state, config_entries.ConfigEntryState.LOADED)

    async def test_a_configuration_that_is_not_frigates_is_a_refusal(self):
        """An object, but not Frigate's configuration: refused as a whole, and each
        camera has its repair."""
        await self.add_frigate_entry()
        self.bridge.add("192.168.10.3", "second", name="Second")
        self.frigate.config = {"cameras": ["entree"]}
        with self.assertLogs("custom_components.netvue_bridge", "WARNING"):
            cam = await self.create_entry()
        for config in ({"cameras": ["entree"]}, {"cameras": {"entree": None}},
                       {"cameras": {"entree": {"ffmpeg": None}}},
                       {"cameras": {"entree": {"ffmpeg": {"inputs": "rtsp://127.0.0.1:8554/x"}}}},
                       {"cameras": {"entree": {"ffmpeg": {"inputs": ["rtsp://127.0.0.1:8554/x"]}}}},
                       {"go2rtc": ["entree"]}, {"go2rtc": {"streams": ["entree"]}}):
            with self.subTest(config):
                self.frigate.config = config
                with self.assertLogs("custom_components.netvue_bridge", "WARNING") as logs:
                    await self.hass.config_entries.async_reload(cam.entry.entry_id)
                    await self.hass.async_block_till_done(wait_background_tasks=True)
                self.assertNotIn("Traceback", "\n".join(logs.output))
                self.assertEqual(
                    [issue.translation_placeholders["error"]
                     for issue in ir.async_get(self.hass).issues.values()
                     if issue.translation_key == "frigate_refused"],
                    ["GET /api/config: invalid response"] * 2)
                self.assertEqual(self.changes(), [])
        # Its camera names are not checked either, and nothing waits for it.
        self.frigate.requests.clear()
        with self.assertLogs("custom_components.netvue_bridge", "WARNING") as logs:
            await async_sync_frigate(self.hass, cam.entry)
        self.assertIn("camera names were not checked (GET /api/config: invalid response)",
                      logs.output[0])
        self.assertEqual(len(self.frigate.requests), 1)

    async def test_raw_paths_that_are_not_frigates_leave_the_password(self):
        remote = await self.add_bridge()
        await self.add_frigate_entry()
        self.frigate.keeps = True
        await self.setup_bridge(bridge=remote)
        cam = await self.create_entry(name="Entrée")
        self.frigate._raw_paths = lambda: {"cameras": {"entree": None}}
        with self.assertLogs("custom_components.netvue_bridge", "WARNING") as logs:
            await async_sync_frigate(self.hass, cam.entry)
        self.assertIn("did not take the bridge's new RTSP password "
                      "(GET /api/config/raw_paths: invalid response)", logs.output[0])

    async def test_frigate_ai_is_left_to_frigate(self):
        """Since 0.22.0 the AI is set up in Frigate alone
        (https://github.com/mtx26/ha-blueprints/blob/main/docs/frigate-ai.md):
        Netvue Bridge writes neither its prompt, nor its objects, nor its JSON
        schema."""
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

        await self.add_frigate_entry()
        # A second Frigate on the same broker needs its own prefix (#105).
        self.frigate.config["mqtt"] = {"topic_prefix": "frigate_garage"}
        with (patch.object(frigate.mqtt, "async_wait_for_mqtt_client", AsyncMock(return_value=True)),
              patch.object(frigate.mqtt, "async_subscribe", subscribe),
              patch.object(frigate, "async_sync_frigate", AsyncMock()) as follow):
            cam = await self.create_entry(name="Garage")
            await self.hass.async_block_till_done(wait_background_tasks=True)
            # Only Frigate's start: neither its reviews nor its objects.
            (topic, listener), = listeners
            self.assertEqual(topic, "frigate_garage/available")
            listener(SimpleNamespace(payload="offline"))
            follow.assert_not_called()
            listener(SimpleNamespace(payload="online"))
            await self.hass.async_block_till_done(wait_background_tasks=True)
            follow.assert_awaited_once_with(self.hass, cam.entry)
            await self.hass.config_entries.async_unload(cam.entry.entry_id)
            self.assertEqual(listeners, [])
            # A Frigate that never answers: its default prefix, said in the log.
            self.frigate.failures = frigate.STARTUP_ATTEMPTS
            with (patch.object(frigate, "STARTUP_RETRY_DELAY", 0),
                  self.assertLogs("custom_components.netvue_bridge", "WARNING") as logs):
                await self.hass.config_entries.async_setup(cam.entry.entry_id)
                await self.hass.async_block_till_done(wait_background_tasks=True)
            self.assertEqual([topic for topic, _ in listeners], ["frigate/available"])
            self.assertIn("topic prefix was not read", "\n".join(logs.output))
            self.assertEqual(self.frigate.failures, 0)
            await self.hass.config_entries.async_unload(cam.entry.entry_id)

    async def test_frigate_starting_takes_the_cameras_it_could_not_take(self):
        listeners = []

        async def subscribe(_hass, topic, listener):
            listeners.append(listener)
            return lambda: listeners.remove(listener)

        frigate_entry = await self.add_frigate_entry()
        self.frigate.keeps = True
        self.frigate.status = 503  # starting: the camera waits
        with (patch.object(frigate.mqtt, "async_wait_for_mqtt_client", AsyncMock(return_value=True)),
              patch.object(frigate.mqtt, "async_subscribe", subscribe),
              patch.object(frigate, "STARTUP_RETRY_DELAY", 0)):
            with self.assertLogs("custom_components.netvue_bridge", "WARNING"):
                cam = await self.create_entry(name="Entrée")
            self.assertNotIn("frigate_offered", cam.entry.subentries[cam.id].data)
            self.assertEqual(self.changes(), [])
            [listener] = listeners
            self.frigate.status = 200
            listener(SimpleNamespace(payload="online"))
            await self.hass.async_block_till_done(wait_background_tasks=True)
            self.assertEqual([change[:2] for change in self.changes()], [
                ("PUT", "config/set"), ("PUT", "config/set"), ("PUT", "go2rtc/streams/entree")])
            self.assertEqual(cam.entry.subentries[cam.id].data["frigate_camera"], "entree")
            self.assertTrue(cam.entry.subentries[cam.id].data["frigate_offered"])
            self.assertIsNone(self.refused(cam))
            self.assertEqual(self.reloads, [frigate_entry.entry_id])
            # Without a reload of the bridge entry, and once: the next start adds nothing.
            self.assertEqual(listeners, [listener])
            listener(SimpleNamespace(payload="online"))
            await self.hass.async_block_till_done(wait_background_tasks=True)
            self.assertEqual(len(self.changes()), 3)
            await self.hass.config_entries.async_unload(cam.entry.entry_id)

    async def test_without_mqtt_frigate_starts_are_not_followed(self):
        await self.add_frigate_entry()
        subscribe = AsyncMock()
        with (patch.object(frigate.mqtt, "async_wait_for_mqtt_client", AsyncMock(return_value=False)),
              patch.object(frigate.mqtt, "async_subscribe", subscribe)):
            cam = await self.create_entry(name="Garage")
            await self.hass.async_block_till_done(wait_background_tasks=True)
        subscribe.assert_not_called()
        self.assertIs(cam.entry.state, config_entries.ConfigEntryState.LOADED)

    async def test_without_a_chosen_frigate_its_starts_are_not_followed(self):
        subscribe = AsyncMock()
        with (patch.object(frigate.mqtt, "async_wait_for_mqtt_client", AsyncMock(return_value=True)),
              patch.object(frigate.mqtt, "async_subscribe", subscribe)):
            cam = await self.create_entry(name="Garage")
            await self.hass.async_block_till_done(wait_background_tasks=True)
        subscribe.assert_not_called()
        self.assertEqual(self.frigate.requests, [])
        self.assertIs(cam.entry.state, config_entries.ConfigEntryState.LOADED)

    async def test_a_frigate_refusing_its_configuration_is_not_waited_for(self):
        await self.add_frigate_entry()
        cam = await self.create_entry(name="Garage")
        self.frigate.status = 401
        self.frigate.requests.clear()
        with (patch.object(frigate, "STARTUP_RETRY_DELAY", 0),
              self.assertLogs("custom_components.netvue_bridge", "WARNING")):
            await async_sync_frigate(self.hass, cam.entry)
        self.assertEqual(len(self.frigate.requests), 1)

    async def test_without_enabled_frigate_nothing_is_requested(self):
        frigate = await self.add_frigate_entry()
        await self.hass.config_entries.async_set_disabled_by(
            frigate.entry_id, config_entries.ConfigEntryDisabler.USER)
        cam = await self.create_entry()
        self.assertEqual(self.frigate.requests, [])
        self.assertIs(cam.entry.state, config_entries.ConfigEntryState.LOADED)

    async def test_a_camera_left_out_of_frigate_is_not_added(self):
        await self.add_frigate_entry()
        await self.setup_bridge()
        result = await self.camera_flow({"name": "Garage", "host": HOST, "frigate": False})
        self.assertEqual(result["type"], "create_entry", result)
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(self.changes(), [])
        self.assertNotIn("frigate", self.bridge.added[-1])

    def choice_issue(self):
        entry = self.hass.config_entries.async_entries("netvue_bridge")[0]
        return ir.async_get(self.hass).async_get_issue("netvue_bridge", f"frigate_choice_{entry.entry_id}")

    async def reconfigure_bridge(self, user_input: dict):
        flow = self.hass.config_entries.flow
        result = await flow.async_init("netvue_bridge", context={
            "source": "reconfigure", "entry_id": self.bridge_entry.entry_id})
        result = await flow.async_configure(result["flow_id"], user_input)
        await self.hass.async_block_till_done(wait_background_tasks=True)
        return result

    async def test_the_bridge_form_chooses_the_frigate_instance(self):
        frigate = await self.add_frigate_entry()
        for source in ("user", "reconfigure"):
            with self.subTest(source):
                if source == "user":
                    result = await self.hass.config_entries.flow.async_init(
                        "netvue_bridge", context={"source": "user"})
                else:
                    # Among two instances, the one saved comes back.
                    saved = await self.add_frigate_entry()
                    await self.setup_bridge(frigate=saved.entry_id)
                    result = await self.hass.config_entries.flow.async_init("netvue_bridge", context={
                        "source": "reconfigure", "entry_id": self.bridge_entry.entry_id})
                section = next(field for field in _fields(result) if field["name"] == "frigate")
                self.assertTrue(section["type"] == "expandable" and not section["expanded"])
                [field] = section["schema"]
                self.assertEqual((field["name"], field["selector"]),
                                 ("frigate_entry", {"config_entry": {"integration": "frigate"}}))
                # The only Frigate is suggested for a new entry; a saved choice is kept.
                self.assertEqual((field.get("description") or {}).get("suggested_value"),
                                 frigate.entry_id if source == "user" else saved.entry_id)
                for key in ("name", "description", "data.frigate_entry",
                            "data_description.frigate_entry"):
                    self.assertTrue(all((await _translated(
                        self.hass, "config", f"step.{source}.sections.frigate.{key}")).values()))
                self.hass.config_entries.flow.async_abort(result["flow_id"])

    async def test_without_a_chosen_frigate_nothing_goes_to_frigate(self):
        await self.add_frigate_entry()
        await self.setup_bridge(frigate="")
        self.assertEqual(self.bridge_entry.data["frigate_entry"], "")
        # No "Add to Frigate" choice.
        result = await self.camera_flow()
        self.assertNotIn("frigate", [field["name"] for field in _fields(result)])
        self.hass.config_entries.subentries.async_abort(result["flow_id"])
        cam = await self.create_entry(name="Entrée")
        device = dr.async_get(self.hass).async_get_device_by_identifier(
            ("netvue_bridge", cam.id), cam.entry.entry_id)
        dr.async_get(self.hass).async_update_device(device.id, name_by_user="Porte")
        await self.hass.async_block_till_done(wait_background_tasks=True)
        await async_sync_frigate(self.hass, cam.entry)
        self.assertEqual(self.frigate.requests, [])
        self.assertNotIn("frigate_offered", cam.entry.subentries[cam.id].data)
        self.assertIsNone(self.choice_issue())

    async def test_the_chosen_frigate_gets_the_cameras(self):
        other = FakeFrigate()
        await other.start()
        self.addAsyncCleanup(other.stop)
        await self.add_frigate_entry()
        chosen = await self.add_frigate_entry(other)
        await self.setup_bridge(frigate=chosen.entry_id)
        result = await self.camera_flow()
        self.assertIn("frigate", [field["name"] for field in _fields(result)])
        self.hass.config_entries.subentries.async_abort(result["flow_id"])
        await self.create_entry(name="Entrée")
        self.assertEqual(self.frigate.requests, [])
        self.assertIn(("PUT", "config/set"), [request[:2] for request in other.requests])
        self.assertEqual(self.reloads, [chosen.entry_id])

    async def test_another_frigate_chosen_gets_the_cameras(self):
        other = FakeFrigate()
        await other.start()
        self.addAsyncCleanup(other.stop)
        first = await self.add_frigate_entry()
        second = await self.add_frigate_entry(other)
        await self.setup_bridge(frigate=first.entry_id)
        cam = await self.create_entry(name="Entrée")
        result = await self.camera_flow({"name": "Garage", "host": "192.168.10.3", "frigate": False})
        self.assertEqual(result["type"], "create_entry", result)
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(cam.entry.subentries[cam.id].data["frigate_camera"], "entree")
        self.frigate.requests.clear()
        result = await self.reconfigure_bridge({"frigate": {"frigate_entry": second.entry_id}})
        self.assertEqual(result["reason"], "reconfigure_successful")
        # Only the cameras with "Add to Frigate" on, and nothing changes in the first one.
        self.assertEqual([request[:2] for request in other.requests if request[0] != "GET"], [
            ("PUT", "config/set"), ("PUT", "config/set"), ("PUT", "go2rtc/streams/entree")])
        self.assertEqual(self.frigate.requests, [])
        self.assertEqual(self.reloads, [first.entry_id, second.entry_id])
        self.assertTrue(cam.entry.subentries[cam.id].data["frigate_offered"])
        # The same instance saved again: offered once.
        other.requests.clear()
        await self.reconfigure_bridge({"frigate": {"frigate_entry": second.entry_id}})
        await self.hass.config_entries.async_reload(cam.entry.entry_id)
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual([request for request in other.requests if request[0] != "GET"], [])

    async def test_an_entry_of_0_24_takes_the_only_frigate(self):
        """Before 0.25 the cameras went to the first Frigate entry: an entry from
        then takes the only one, and its cameras are offered to it."""
        frigate = await self.add_frigate_entry()
        cam = await self.create_entry(name="Entrée")
        self.frigate.requests.clear()
        subentry = cam.entry.subentries[cam.id]
        self.hass.config_entries.async_update_subentry(cam.entry, subentry, data={
            key: value for key, value in subentry.data.items()
            if key not in ("frigate_offered", "frigate_camera")})
        self.hass.config_entries.async_update_entry(cam.entry, data={})
        await self.hass.config_entries.async_reload(cam.entry.entry_id)
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(cam.entry.data["frigate_entry"], frigate.entry_id)
        self.assertIsNone(self.choice_issue())
        self.assertEqual(cam.entry.subentries[cam.id].data["frigate_camera"], "entree")

    async def test_an_entry_of_0_24_with_several_frigates_asks_which_one(self):
        await self.add_frigate_entry()
        other = FakeFrigate()
        await other.start()
        self.addAsyncCleanup(other.stop)
        chosen = await self.add_frigate_entry(other)
        cam = await self.create_entry(name="Entrée")
        self.hass.config_entries.async_update_entry(cam.entry, data={})
        await self.hass.config_entries.async_reload(cam.entry.entry_id)
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(cam.entry.data["frigate_entry"], "")
        issue = self.choice_issue()
        self.assertEqual((issue.translation_key, issue.config_entry_id, issue.is_persistent,
                          issue.translation_placeholders),
                         ("frigate_choice", cam.entry.entry_id, True, {"bridge": "Netvue Bridge"}))
        for key in ("title", "description"):
            self.assertTrue(all((await _translated(
                self.hass, "issues", f"frigate_choice.{key}")).values()))
        self.assertEqual(self.frigate.requests + other.requests, [])
        # Chosen in Reconfigure: the repair goes, the cameras go to that Frigate.
        result = await self.reconfigure_bridge({"frigate": {"frigate_entry": chosen.entry_id}})
        self.assertEqual(result["reason"], "reconfigure_successful")
        self.assertEqual(cam.entry.data["frigate_entry"], chosen.entry_id)
        self.assertIsNone(self.choice_issue())
        self.assertEqual(self.frigate.requests, [])
        self.assertIn(("PUT", "config/set"), [request[:2] for request in other.requests])
        # Emptied again: nothing more goes to Frigate.
        result = await self.reconfigure_bridge({})
        self.assertEqual(cam.entry.data["frigate_entry"], "")
        other.requests.clear()
        await self.create_entry(host="192.168.10.3", name="Garage")
        self.assertEqual(other.requests, [])

    async def test_a_camera_moved_to_a_new_address_keeps_its_frigate_stream(self):
        await self.add_frigate_entry()
        cam = await self.create_entry(name="Entrée")
        self.frigate.requests.clear()
        manager = self.hass.config_entries.subentries
        result = await manager.async_init((cam.entry.entry_id, "camera"),
                                          context={"source": "reconfigure", "subentry_id": cam.id})
        await manager.async_configure(result["flow_id"], {"name": "Entrée", "local": {"host": "192.168.10.9"}})
        await self.hass.async_block_till_done(wait_background_tasks=True)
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
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(self.frigate.requests, [])  # offered: not added again
        await async_sync_frigate(self.hass, cam.entry)
        self.assertEqual(cam.entry.subentries[cam.id].data["frigate_camera"], "entree")
        # Frigate showed "Entree"; it now shows the name in Home Assistant.
        self.assertEqual(self.changes(), [("PUT", "config/set", {"requires_restart": 0, "config_data": {
            "cameras": {"entree": {"friendly_name": "Entrée"}}}}, {})])
