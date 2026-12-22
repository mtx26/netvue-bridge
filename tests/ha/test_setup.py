"""Setting up a new or reset camera from Home Assistant (#132): its Wi-Fi QR code,
the bridge's search and binding, then the usual add."""

import json

import probatio
from homeassistant.data_entry_flow import FlowResultType
from homeassistant.helpers import config_validation as cv

from custom_components.netvue_bridge.const import SUBENTRY_CAMERA
from harness import HOST, HassTestCase

OTHER_HOST = "192.168.10.3"
THIRD_HOST = "192.168.10.4"
WIRED = {"name": "Jardin", "link": "wired", "quality": "hd"}
WIFI = {"name": "Jardin", "link": "wifi", "wifi_ssid": "Maison", "wifi_password": "secret-pass",
        "quality": "hd"}


def _field(result, name: str) -> dict:
    fields = probatio.to_field_list(result["data_schema"], custom_serializer=cv.custom_serializer)
    json.dumps(fields)  # the frontend receives them as JSON
    return next(field for field in fields if field["name"] == name)


class CameraSetupTests(HassTestCase):
    async def asyncSetUp(self) -> None:
        await super().asyncSetUp()
        self.hass.config.time_zone, self.hass.config.language = "Europe/Paris", "fr"
        self.bridge.cloud = {"state": "connected", "email": "owner@example.com"}
        self.bridge.setup_found = [{"host": OTHER_HOST, "serial": "SN1", "wifi_ssid": "Maison"}]

    @property
    def manager(self):
        return self.hass.config_entries.subentries

    async def new(self, user_input: dict | None = None):
        """Open the "Add camera" flow on a new camera (and submit its form if asked)."""
        if self.bridge_entry is None:
            await self.setup_bridge()
        result = await self.manager.async_init(
            (self.bridge_entry.entry_id, SUBENTRY_CAMERA), context={"source": "user"})
        result = await self.manager.async_configure(result["flow_id"], {"next_step_id": "new"})
        if user_input is not None:
            result = await self.manager.async_configure(result["flow_id"], user_input)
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

    async def test_a_wired_camera_is_bound_then_added(self):
        result = await self.advance(await self.new(WIRED))
        self.assertEqual(result["type"], FlowResultType.CREATE_ENTRY, result)
        self.assertEqual((result["title"], result["data"]), ("Jardin", {
            "host": OTHER_HOST, "stream_name": "netvue_sn1", "quality": "hd", "frigate": True,
            "serial_number": "SN1"}))
        self.assertEqual(self.bridge.qr_requests, [])
        self.assertEqual(self.bridge.bindings, [
            {"host": OTHER_HOST, "name": "Jardin", "time_zone": "Europe/Paris"}])
        await self.hass.async_block_till_done()
        self.assertEqual((self.bridge.cameras[OTHER_HOST]["stream_name"],
                          self.bridge.cameras[OTHER_HOST]["name"]), ("netvue_sn1", "Jardin"))

    async def test_a_wifi_camera_reads_its_code_and_the_password_is_not_kept(self):
        result = await self.new(WIFI)
        self.assertEqual((result["type"], result["step_id"]), (FlowResultType.FORM, "code"))
        self.assertTrue(result["description_placeholders"]["qr"].startswith("![QR](data:image/png;base64,"))
        self.assertEqual(self.bridge.qr_requests, [
            {"ssid": "Maison", "password": "secret-pass", "language": "fr"}])
        self.assertEqual(self.bridge.bindings, [])  # not before the camera says "ding-dong"
        result = await self.advance(await self.manager.async_configure(result["flow_id"], {}))
        self.assertEqual(result["type"], FlowResultType.CREATE_ENTRY, result)
        self.assertNotIn("secret-pass", json.dumps(
            [dict(subentry.data) for subentry in self.bridge_entry.subentries.values()]))
        self.assertNotIn("secret-pass", json.dumps(dict(self.bridge_entry.data)))

    async def test_the_wifi_network_is_suggested(self):
        await self.setup_bridge()
        self.bridge.add(HOST, "netvue_cam", metadata={"wifi_ssid": "Maison"})
        for entity_id, state in (("sensor.pixel_wifi_connection", "Bureau"),
                                 ("sensor.tablette_wifi_connection", "<not connected>"),
                                 ("sensor.vieux_wifi_connection", "unavailable"),
                                 ("sensor.autre_wifi_connection", "Maison")):
            self.hass.states.async_set(entity_id, state)
        result = await self.new()
        ssid = _field(result, "wifi_ssid")
        self.assertEqual(ssid["selector"]["select"]["options"], ["Maison", "Bureau"])
        self.assertTrue(ssid["selector"]["select"]["custom_value"])
        suggested = {key.schema: (key.description or {}).get("suggested_value")
                     for key in result["data_schema"].schema}
        self.assertEqual((suggested["wifi_ssid"], _field(result, "link")["default"]), ("Maison", "wifi"))

    async def test_wifi_fields_are_checked_before_the_code(self):
        for fields, error in (({"wifi_ssid": ""}, {"wifi_ssid": "wifi_ssid_invalid"}),
                              ({"wifi_ssid": "x" * 33}, {"wifi_ssid": "wifi_ssid_invalid"}),
                              ({"wifi_password": "p" * 64}, {"wifi_password": "wifi_password_long"}),
                              ({"name": "  "}, {"name": "invalid_name"})):
            with self.subTest(fields=fields):
                result = await self.new({**WIFI, **fields})
                self.assertEqual((result["step_id"], result["errors"]), ("new", error))
                suggested = {key.schema: (key.description or {}).get("suggested_value")
                             for key in result["data_schema"].schema}
                self.assertIsNone(suggested.get("wifi_password"))  # never sent back
        self.assertEqual(self.bridge.qr_requests, [])

    async def test_no_camera_found_goes_back_to_the_code(self):
        self.bridge.setup_found = []
        result = await self.advance(await self.manager.async_configure(
            (await self.new(WIFI))["flow_id"], {}))
        self.assertEqual((result["step_id"], result["errors"]), ("code", {"base": "none_found"}))
        self.assertTrue(result["description_placeholders"]["qr"].startswith("![QR](data:image/png;base64,"))
        result = await self.advance(await self.new(WIRED))
        self.assertEqual((result["step_id"], result["errors"]), ("new", {"base": "none_found_wired"}))
        self.assertEqual(self.bridge.bindings, [])

    async def test_several_cameras_are_offered(self):
        self.bridge.setup_found.append({"host": THIRD_HOST, "serial": "SN0000004071", "wifi_ssid": ""})
        result = await self.advance(await self.new(WIRED))
        self.assertEqual((result["type"], result["step_id"]), (FlowResultType.FORM, "pick"))
        self.assertEqual(_field(result, "host")["selector"]["select"]["options"], [
            {"value": OTHER_HOST, "label": f"{OTHER_HOST} (…SN1)"},
            {"value": THIRD_HOST, "label": f"{THIRD_HOST} (…4071)"}])
        result = await self.advance(await self.manager.async_configure(
            result["flow_id"], {"host": THIRD_HOST}))
        self.assertEqual((result["type"], result["data"]["serial_number"]),
                         (FlowResultType.CREATE_ENTRY, "SN0000004071"))
        self.assertEqual([binding["host"] for binding in self.bridge.bindings], [THIRD_HOST])

    async def test_setup_needs_the_bridge_account(self):
        self.bridge.cloud = {"state": "not_configured"}
        result = await self.new()
        self.assertEqual((result["type"], result["reason"]), (FlowResultType.ABORT, "cloud_account_needed"))
        # Removed while the camera reads its code.
        self.bridge.cloud = {"state": "connected"}
        result = await self.new(WIFI)
        self.bridge.cloud = {"state": "not_configured"}
        result = await self.advance(await self.manager.async_configure(result["flow_id"], {}))
        self.assertEqual((result["type"], result["reason"]), (FlowResultType.ABORT, "cloud_account_needed"))

    async def test_a_camera_of_another_account_is_not_taken(self):
        self.bridge.bind_refusal = (409, "owned_elsewhere")
        result = await self.advance(await self.new(WIRED))
        self.assertEqual((result["type"], result["reason"]), (FlowResultType.ABORT, "owned_elsewhere"))
        self.assertNotIn(OTHER_HOST, self.bridge.cameras)

    async def test_a_bound_camera_already_in_home_assistant(self):
        await self.setup_bridge()
        result = await self.camera_flow({"name": "Garage", "host": OTHER_HOST})
        self.assertEqual(result["type"], FlowResultType.CREATE_ENTRY)
        result = await self.advance(await self.new(WIRED))
        self.assertEqual((result["type"], result["reason"]),
                         (FlowResultType.ABORT, "bound_already_configured"))
        self.assertEqual(len(self.bridge.bindings), 1)
        self.assertEqual(len(self.bridge_entry.subentries), 1)

    async def test_a_bridge_error_during_the_search_can_be_retried(self):
        self.bridge.search_refusal = (409, "discovery already in progress")
        result = await self.advance(await self.new(WIRED))
        self.assertEqual((result["step_id"], result["errors"]), ("new", {"base": "cannot_connect"}))
        self.assertIn("discovery already in progress", result["description_placeholders"]["error"])
        self.bridge.search_refusal = None
        result = await self.advance(await self.manager.async_configure(result["flow_id"], WIRED))
        self.assertEqual(result["type"], FlowResultType.CREATE_ENTRY, result)
