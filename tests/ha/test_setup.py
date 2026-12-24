"""Setting up a new or reset camera from Home Assistant (#132): the serial from a
photo of its label, its Wi-Fi QR code, the bridge's search and binding, then the
usual add."""

import contextlib
import json
import tempfile
import uuid
from pathlib import Path
from unittest.mock import patch

import probatio
from homeassistant.data_entry_flow import FlowResultType
from homeassistant.helpers import config_validation as cv
from homeassistant.helpers import entity_registry as er

from custom_components.netvue_bridge.const import SUBENTRY_CAMERA
from harness import HOST, HassTestCase
from test_integration import _translated

OTHER_HOST = "192.168.10.3"
SERIAL = "1234567890123456"
LABEL = {"serial": "1234 5678 9012 3456"}
WIRED = {"name": "Jardin", "link": "wired", "quality": "hd"}
WIFI = {"name": "Jardin", "link": "wifi", "wifi_ssid": "Maison", "wifi_password": "secret-pass",
        "quality": "hd"}


def _fields(result) -> list[dict]:
    fields = probatio.to_field_list(result["data_schema"], custom_serializer=cv.custom_serializer)
    json.dumps(fields)  # the frontend receives them as JSON
    return fields


def _field(result, name: str) -> dict:
    return next(field for field in _fields(result) if field["name"] == name)


class CameraSetupTests(HassTestCase):
    async def asyncSetUp(self) -> None:
        await super().asyncSetUp()
        self.hass.config.time_zone, self.hass.config.language = "Europe/Paris", "fr"
        self.bridge.accounts = [{"email": "owner@example.com", "state": "connected"}]
        self.bridge.setup_found = [{"host": OTHER_HOST, "serial": SERIAL}]
        self.bridge.label_photos = {b"label photo": SERIAL, b"other code": None, b"heic": (415, "unsupported_image"),
                                    b"huge": (413, "photo_too_large")}
        # The photos Home Assistant's file upload holds, by file id.
        self._uploads = tempfile.TemporaryDirectory()
        self.addCleanup(self._uploads.cleanup)

    def upload(self, data: bytes) -> str:
        """A photo uploaded through the form's file field: its file id."""
        file_id = uuid.uuid4().hex
        (Path(self._uploads.name) / file_id).write_bytes(data)
        return file_id

    @contextlib.contextmanager
    def _uploaded(self, hass, file_id: str):
        """Home Assistant's process_uploaded_file: the file, removed afterwards."""
        path = Path(self._uploads.name) / file_id
        if not path.exists():
            raise ValueError("File does not exist")
        try:
            yield path
        finally:
            path.unlink()

    @property
    def manager(self):
        return self.hass.config_entries.subentries

    async def new(self, label: dict | None = None, network: dict | None = None):
        """Open the "Add camera" flow on a new camera, then submit its label and
        network forms if asked."""
        if self.bridge_entry is None:
            await self.setup_bridge()
        result = await self.manager.async_init(
            (self.bridge_entry.entry_id, SUBENTRY_CAMERA), context={"source": "user"})
        result = await self.manager.async_configure(result["flow_id"], {"next_step_id": "new"})
        with patch("custom_components.netvue_bridge.config_flow.process_uploaded_file", self._uploaded):
            if label is not None:
                result = await self.manager.async_configure(result["flow_id"], label)
        if network is not None:
            result = await self.manager.async_configure(result["flow_id"], network)
        return result

    async def advance(self, result):
        """Wait for the bridge through the progress steps."""
        while result["type"] is FlowResultType.SHOW_PROGRESS:
            await self.hass.async_block_till_done(wait_background_tasks=True)
            result = await self.manager.async_configure(result["flow_id"])
        return result

    async def test_add_camera_asks_whether_it_is_installed(self):
        await self.setup_bridge()
        result = await self.manager.async_init(
            (self.bridge_entry.entry_id, SUBENTRY_CAMERA), context={"source": "user"})
        self.assertEqual((result["type"], result["menu_options"]), (FlowResultType.MENU, ["installed", "new"]))
        result = await self.manager.async_configure(result["flow_id"], {"next_step_id": "installed"})
        self.assertEqual((result["type"], result["step_id"]), (FlowResultType.FORM, "installed"))

    async def test_the_label_photo_gives_the_serial(self):
        result = await self.new()
        self.assertEqual((result["step_id"], _field(result, "label_photo")["selector"]),
                         ("new", {"file": {"accept": "image/jpeg,image/png"}}))
        result = await self.new({"label_photo": self.upload(b"label photo")})
        self.assertEqual((result["step_id"], result["description_placeholders"]["serial"]), ("network", SERIAL))
        self.assertEqual(self.bridge.labels_read, [b"label photo"])
        self.assertEqual(list(Path(self._uploads.name).iterdir()), [])  # not kept

    async def test_the_typed_serial_is_kept(self):
        result = await self.new({"serial": "12 34-56"})
        suggested = {key.schema: (key.description or {}).get("suggested_value")
                     for key in result["data_schema"].schema}
        self.assertEqual((result["errors"], suggested["serial"]), ({"serial": "serial_invalid"}, "12 34-56"))
        # A photo the bridge cannot read, with the serial typed as well.
        result = await self.new({"label_photo": self.upload(b"blurred"), **LABEL})
        self.assertEqual((result["step_id"], result["description_placeholders"]["serial"]), ("network", SERIAL))
        self.assertEqual(list(Path(self._uploads.name).iterdir()), [])

    async def test_the_bridge_status_is_read_once(self):
        result = await self.new()
        read = self.bridge.requests.count(("GET", "/api/v1/status"))
        result = await self.manager.async_configure(result["flow_id"], LABEL)
        result = await self.manager.async_configure(result["flow_id"], {**WIFI, "wifi_ssid": ""})
        self.assertEqual((result["step_id"], self.bridge.requests.count(("GET", "/api/v1/status"))),
                         ("network", read))

    async def test_the_label_is_checked(self):
        for label, error in (({"label_photo": self.upload(b"blurred")}, {"label_photo": "label_unreadable"}),
                             ({"label_photo": self.upload(b"other code")}, {"label_photo": "not_a_label"}),
                             ({"label_photo": self.upload(b"heic")}, {"label_photo": "unsupported_image"}),
                             ({"label_photo": self.upload(b"huge")}, {"label_photo": "photo_too_large"}),
                             ({"label_photo": uuid.uuid4().hex}, {"label_photo": "label_unreadable"}),
                             ({"serial": "12 34-56"}, {"serial": "serial_invalid"}),
                             ({}, {"base": "label_needed"})):
            with self.subTest(label=label):
                result = await self.new(label)
                self.assertEqual((result["step_id"], result["errors"]), ("new", error))

    async def test_a_wired_camera_is_bound_then_added(self):
        result = await self.advance(await self.new(LABEL, WIRED))
        self.assertEqual(result["type"], FlowResultType.CREATE_ENTRY, result)
        self.assertEqual((result["title"], result["data"]), ("Jardin", {
            "host": OTHER_HOST, "stream_name": f"netvue_{SERIAL}", "quality": "hd", "frigate": True,
            "serial_number": SERIAL}))
        self.assertEqual((self.bridge.qr_requests, self.bridge.searches), ([], [{"serial": SERIAL}]))
        self.assertEqual(self.bridge.bindings, [
            {"serial": SERIAL, "name": "Jardin", "time_zone": "Europe/Paris", "account": "owner@example.com"}])
        await self.hass.async_block_till_done()
        self.assertEqual((self.bridge.cameras[OTHER_HOST]["stream_name"],
                          self.bridge.cameras[OTHER_HOST]["name"]), (f"netvue_{SERIAL}", "Jardin"))

    async def test_a_wifi_camera_reads_its_code_and_the_password_is_not_kept(self):
        result = await self.new(LABEL, WIFI)
        self.assertEqual((result["type"], result["step_id"]), (FlowResultType.FORM, "code"))
        self.assertTrue(result["description_placeholders"]["qr"].startswith("![QR](data:image/png;base64,"))
        self.assertEqual(self.bridge.qr_requests, [
            {"ssid": "Maison", "password": "secret-pass", "language": "fr"}])
        self.assertEqual(self.bridge.searches, [])  # not before the camera says "ding-dong"
        result = await self.advance(await self.manager.async_configure(result["flow_id"], {}))
        self.assertEqual(result["type"], FlowResultType.CREATE_ENTRY, result)
        self.assertNotIn("secret-pass", json.dumps(
            [dict(subentry.data) for subentry in self.bridge_entry.subentries.values()]))
        self.assertNotIn("secret-pass", json.dumps(dict(self.bridge_entry.data)))

    async def test_a_long_name_is_cut_as_the_bridge_keeps_it(self):
        result = await self.advance(await self.new(LABEL, {**WIRED, "name": "J" * 70}))
        self.assertEqual(result["type"], FlowResultType.CREATE_ENTRY, result)
        self.assertEqual(self.bridge.bindings[0]["name"], "J" * 64)

    async def test_the_wifi_network_is_suggested(self):
        await self.setup_bridge()
        self.bridge.add(HOST, "netvue_cam", metadata={"wifi_ssid": "Maison"})
        registry = er.async_get(self.hass)
        # The Home Assistant app's sensors: Android's Wi-Fi connection, iOS's SSID.
        for object_id, state, platform in (("pixel_wifi_connection", "Bureau", "mobile_app"),
                                           ("tablette_wifi_connection", "<not connected>", "mobile_app"),
                                           ("vieux_wifi_connection", "unavailable", "mobile_app"),
                                           ("autre_wifi_connection", "Maison", "mobile_app"),
                                           ("iphone_ssid", "Atelier", "mobile_app"),
                                           ("ipad_ssid", "Not Connected", "mobile_app"),
                                           ("routeur_ssid", "Invités", "other")):
            entry = registry.async_get_or_create("sensor", platform, object_id, suggested_object_id=object_id)
            self.hass.states.async_set(entry.entity_id, state)
        result = await self.new(LABEL)
        ssid = _field(result, "wifi_ssid")
        self.assertEqual(ssid["selector"]["select"]["options"], ["Maison", "Bureau", "Atelier"])
        self.assertTrue(ssid["selector"]["select"]["custom_value"])
        suggested = {key.schema: (key.description or {}).get("suggested_value")
                     for key in result["data_schema"].schema}
        self.assertEqual((suggested["wifi_ssid"], _field(result, "link")["default"]), ("Maison", "wifi"))

    async def test_wifi_fields_are_checked_before_the_code(self):
        for fields, error in (({"wifi_ssid": ""}, {"wifi_ssid": "wifi_ssid_invalid"}),
                              ({"wifi_ssid": "x" * 33}, {"wifi_ssid": "wifi_ssid_invalid"}),
                              ({"wifi_password": "p" * 64}, {"wifi_password": "wifi_password_long"}),
                              ({"wifi_password": "mot de passe"}, {"wifi_password": "wifi_password_space"}),
                              ({"name": "  "}, {"name": "invalid_name"})):
            with self.subTest(fields=fields):
                result = await self.new(LABEL, {**WIFI, **fields})
                self.assertEqual((result["step_id"], result["errors"]), ("network", error))
                suggested = {key.schema: (key.description or {}).get("suggested_value")
                             for key in result["data_schema"].schema}
                self.assertIsNone(suggested.get("wifi_password"))  # never sent back
        self.assertEqual(self.bridge.qr_requests, [])

    async def test_no_camera_found_goes_back_to_the_network(self):
        self.bridge.setup_found = []
        result = await self.advance(await self.manager.async_configure(
            (await self.new(LABEL, WIFI))["flow_id"], {}))
        self.assertEqual((result["step_id"], result["errors"]), ("network", {"base": "none_found"}))
        # The password typed again, the camera is shown its code again.
        result = await self.manager.async_configure(result["flow_id"], WIFI)
        self.assertEqual((result["step_id"], len(self.bridge.qr_requests)), ("code", 2))
        result = await self.advance(await self.new(LABEL, WIRED))
        self.assertEqual((result["step_id"], result["errors"]), ("network", {"base": "none_found_wired"}))
        self.assertEqual(self.bridge.bindings, [])

    async def test_setup_needs_the_bridge_account(self):
        self.bridge.accounts = []
        result = await self.new()
        self.assertEqual((result["type"], result["reason"]), (FlowResultType.ABORT, "cloud_account_needed"))
        self.bridge.accounts = [{"email": "owner@example.com", "state": "authentication_failed"}]
        result = await self.new()
        self.assertEqual((result["type"], result["reason"]), (FlowResultType.ABORT, "cloud_login_failed"))
        # Netvue out of reach: the bridge's search and binding say so.
        self.bridge.accounts = [{"email": "owner@example.com", "state": "unreachable"}]
        result = await self.advance(await self.new(LABEL, WIRED))
        self.assertEqual(result["type"], FlowResultType.CREATE_ENTRY, result)
        # Removed while the camera reads its code.
        self.bridge.accounts = [{"email": "owner@example.com", "state": "connected"}]
        result = await self.new(LABEL, WIFI)
        self.bridge.accounts = []
        result = await self.advance(await self.manager.async_configure(result["flow_id"], {}))
        self.assertEqual((result["type"], result["reason"]), (FlowResultType.ABORT, "cloud_account_needed"))

    async def test_setup_needs_a_bridge_that_answers(self):
        await self.setup_bridge()
        await self.bridge.stop()
        result = await self.new()
        self.assertEqual((result["type"], result["reason"], result["description_placeholders"]),
                         (FlowResultType.ABORT, "setup_failed", {"error": "Cannot reach the Netvue bridge"}))

    async def test_a_label_the_bridge_fails_to_read_says_the_bridges_error(self):
        # Not about the photo: another photo would fail as well.
        self.bridge.label_photos[b"label photo"] = (500, "label reader failed")
        result = await self.new({"label_photo": self.upload(b"label photo")})
        self.assertEqual((result["step_id"], result["errors"]), ("new", {"base": "cannot_connect"}))
        self.assertEqual(result["description_placeholders"],
                         {"error": "Bridge returned HTTP 500: label reader failed"})

    async def test_a_code_the_bridge_fails_to_draw_can_be_asked_again(self):
        self.bridge.refuse = {("POST", "/api/v1/wifi-qr"): (500, "code not drawn")}
        result = await self.new(LABEL, WIFI)
        self.assertEqual((result["step_id"], result["errors"]), ("network", {"base": "cannot_connect"}))
        self.assertEqual(result["description_placeholders"],
                         {"serial": SERIAL, "error": "Bridge returned HTTP 500: code not drawn"})
        suggested = {key.schema: (key.description or {}).get("suggested_value")
                     for key in result["data_schema"].schema}
        self.assertEqual((suggested["wifi_ssid"], suggested.get("wifi_password")), ("Maison", None))
        self.bridge.refuse = {}
        result = await self.manager.async_configure(result["flow_id"], WIFI)
        self.assertEqual((result["type"], result["step_id"]), (FlowResultType.FORM, "code"))

    async def test_a_bound_camera_the_bridge_does_not_add_ends_the_setup(self):
        self.bridge.refuse = {("POST", "/api/v1/cameras"): (500, "cameras file not writable")}
        result = await self.advance(await self.new(LABEL, WIRED))
        self.assertEqual((result["type"], result["reason"], result["description_placeholders"]),
                         (FlowResultType.ABORT, "setup_failed",
                          {"error": "Bridge returned HTTP 500: cameras file not writable"}))
        # The Netvue account has the camera, to add as an installed one; Home Assistant has none.
        self.assertEqual([body["serial"] for body in self.bridge.bindings], [SERIAL])
        self.assertNotIn(OTHER_HOST, self.bridge.cameras)
        self.assertEqual(dict(self.bridge_entry.subentries), {})
        self.assertTrue(all((await _translated(
            self.hass, "config_subentries", "camera.abort.setup_failed")).values()))

    async def test_new_camera_asks_the_account_with_two_accounts(self):
        guest = {"email": "guest@example.com", "state": "connected"}
        refused = {"email": "old@example.com", "state": "authentication_failed"}
        self.bridge.accounts = [*self.bridge.accounts, refused, guest]
        result = await self.new()
        account = _field(result, "account")
        # The refused account cannot receive a camera; the first added is the default.
        self.assertEqual((account["selector"]["select"]["options"], account["default"]),
                         (["owner@example.com", "guest@example.com"], "owner@example.com"))
        self.manager.async_abort(result["flow_id"])
        result = await self.advance(await self.new({**LABEL, "account": "guest@example.com"}, WIRED))
        self.assertEqual(result["type"], FlowResultType.CREATE_ENTRY, result)
        self.assertEqual(self.bridge.bindings[-1]["account"], "guest@example.com")
        # One account: nothing to choose, it gets the camera.
        self.bridge.accounts = [guest]
        result = await self.new()
        self.assertNotIn("account", [field["name"] for field in _fields(result)])
        self.manager.async_abort(result["flow_id"])

    async def test_a_binding_refusal_ends_the_setup(self):
        for refusal, reason in (((409, "owned_elsewhere"), "owned_elsewhere"),
                                ((409, "binding_refused"), "binding_refused"),
                                ((502, "netvue_unreachable"), "setup_failed"),
                                ((403, "netvue_refused"), "setup_failed")):
            with self.subTest(refusal=refusal):
                self.bridge.bind_refusal = refusal
                result = await self.advance(await self.new(LABEL, WIRED))
                self.assertEqual((result["type"], result["reason"]), (FlowResultType.ABORT, reason))
                if reason == "setup_failed":
                    self.assertIn(refusal[1], result["description_placeholders"]["error"])
                self.assertNotIn(OTHER_HOST, self.bridge.cameras)

    async def test_a_bound_camera_already_in_home_assistant(self):
        await self.setup_bridge()
        result = await self.camera_flow({"name": "Garage", "host": OTHER_HOST})
        self.assertEqual(result["type"], FlowResultType.CREATE_ENTRY)
        result = await self.advance(await self.new(LABEL, WIRED))
        self.assertEqual((result["type"], result["reason"]),
                         (FlowResultType.ABORT, "bound_already_configured"))
        self.assertEqual(len(self.bridge.bindings), 1)
        self.assertEqual(len(self.bridge_entry.subentries), 1)

    async def test_a_bridge_error_during_the_search_can_be_retried(self):
        self.bridge.search_refusal = (409, "discovery already in progress")
        result = await self.advance(await self.new(LABEL, WIRED))
        self.assertEqual((result["step_id"], result["errors"]), ("network", {"base": "cannot_connect"}))
        self.assertIn("discovery already in progress", result["description_placeholders"]["error"])
        self.bridge.search_refusal = None
        result = await self.advance(await self.manager.async_configure(result["flow_id"], WIRED))
        self.assertEqual(result["type"], FlowResultType.CREATE_ENTRY, result)
