"""Real Home Assistant tests: flows, entities, lifecycle, image, WebRTC.

Run from the repository root; see tests/ha/harness.py for the isolation model.
"""

import asyncio
import json
from io import BytesIO
from ipaddress import ip_address
from pathlib import Path
from types import MappingProxyType
from unittest.mock import AsyncMock, patch
from urllib.parse import urlsplit

from PIL import Image
import probatio
from homeassistant.components import camera, repairs, websocket_api
from homeassistant.components.camera.webrtc import DATA_WEBRTC_PROVIDERS
from homeassistant.config_entries import ConfigEntryState
from homeassistant.auth.const import GROUP_ID_ADMIN, GROUP_ID_READ_ONLY
from homeassistant.core import Context, callback
from homeassistant.const import (
    ATTR_DEVICE_CLASS, ATTR_UNIT_OF_MEASUREMENT, EVENT_CALL_SERVICE, EntityCategory, UnitOfTime,
)
from homeassistant.data_entry_flow import FlowResultType
from homeassistant.exceptions import HomeAssistantError, ServiceValidationError, Unauthorized
from homeassistant.helpers import config_validation as cv
from homeassistant.helpers import device_registry as dr
from homeassistant.helpers import entity_registry as er
from homeassistant.helpers import issue_registry as ir
from homeassistant.helpers.service_info.hassio import HassioServiceInfo
from homeassistant.helpers.service_info.zeroconf import ZeroconfServiceInfo
from homeassistant.helpers.translation import async_get_translations
from homeassistant.setup import async_setup_component
from homeassistant.components.web_rtc import async_register_ice_servers
from homeassistant.components.number import NumberDeviceClass
from homeassistant.components.update import UpdateEntityFeature
from webrtc_models import RTCIceServer

from custom_components import netvue_bridge as integration
from custom_components.netvue_bridge import coordinator as coordinator_module, sensor
from custom_components.netvue_bridge.bridge_api import BRIDGE_REVISION, BridgeError
from custom_components.netvue_bridge.const import DOMAIN
from custom_components.netvue_bridge.diagnostics import async_get_config_entry_diagnostics
from harness import HOST, STREAM_NAME, Camera, FakeBridge, HassTestCase

OTHER_HOST = "192.168.10.3"
THIRD_HOST = "192.168.10.4"
REMOTE_TOKEN = "0123456789abcdef-token"
ENTITY_SUFFIXES = [("binary_sensor", "_detection"), ("binary_sensor", "_unavailable"),
                   ("button", "_restart"), ("camera", ""),
                   ("sensor", "_bitrate"), ("sensor", "_cause"), ("sensor", "_diagnostic"), ("sensor", "_frame_rate"),
                   ("sensor", "_resolution")]


def _jpeg(size=(160, 90)) -> bytes:
    out = BytesIO()
    Image.new("RGB", size, "white").save(out, format="JPEG")
    return out.getvalue()


def _fields(result) -> list[dict]:
    fields = probatio.to_field_list(result["data_schema"], custom_serializer=cv.custom_serializer)
    json.dumps(fields)  # the frontend receives them as JSON
    return fields


async def _translated(hass, category: str, key: str) -> dict[str, str]:
    """Text Home Assistant shows for a key of the integration, in each language."""
    return {language: (await async_get_translations(hass, language, category, [DOMAIN]))
            .get(f"component.{DOMAIN}.{category}.{key}") for language in ("en", "fr")}


class BridgeFlowTests(HassTestCase):
    async def test_bridge_entry(self):
        flow = self.hass.config_entries.flow
        result = await flow.async_init(DOMAIN, context={"source": "user"})
        self.assertEqual((result["type"], result["step_id"]), ("form", "user"))
        self.assertEqual([field["name"] for field in _fields(result)], ["connection"])
        await self.bridge.stop()
        result = await flow.async_configure(result["flow_id"], {})
        self.assertEqual(result["errors"], {"base": "cannot_connect"})
        await self.bridge.start()
        result = await flow.async_configure(result["flow_id"], {})
        self.assertEqual(result["type"], "create_entry")
        self.assertEqual(result["title"], "Netvue Bridge")
        self.assertEqual(result["data"], {})
        await self.hass.async_block_till_done()
        self.assertEqual(result["result"].state, ConfigEntryState.LOADED)

    def _announced(self, bridge: FakeBridge, **config) -> HassioServiceInfo:
        """The bridge as the Home Assistant OS app announces it to the Supervisor."""
        parts = urlsplit(bridge.url)
        return HassioServiceInfo(config={"host": parts.hostname, "port": parts.port, **config},
                                 name="Netvue Bridge", slug="local_netvue_bridge", uuid="1234")

    async def test_the_app_bridge_is_offered_by_itself(self):
        flow = self.hass.config_entries.flow
        result = await flow.async_init(DOMAIN, context={"source": "hassio"}, data=self._announced(self.bridge))
        self.assertEqual((result["type"], result["step_id"]), ("form", "hassio_confirm"))
        self.assertEqual(result["description_placeholders"], {"name": "Netvue Bridge"})
        self.assertIsNone(result["data_schema"])
        for key in ("flow_title", "step.hassio_confirm.title", "step.hassio_confirm.description",
                    "abort.cannot_connect"):
            self.assertTrue(all((await _translated(self.hass, "config", key)).values()), key)
        result = await flow.async_configure(result["flow_id"], {})
        self.assertEqual((result["type"], result["title"]), ("create_entry", "Netvue Bridge"))
        # This host's bridge: no URL kept.
        self.assertEqual(result["data"], {})
        entry = result["result"]
        self.assertEqual(entry.unique_id, "bridge-1")
        await self.hass.async_block_till_done()
        self.assertEqual(entry.state, ConfigEntryState.LOADED)
        # Announced again, at each start of the app: not offered twice.
        result = await flow.async_init(DOMAIN, context={"source": "hassio"}, data=self._announced(self.bridge))
        self.assertEqual((result["type"], result["reason"]), ("abort", "already_configured"))

    async def test_the_app_bridge_with_a_token_is_offered_with_it(self):
        remote = await self._remote_bridge()
        flow = self.hass.config_entries.flow
        # Without its token, or while it does not answer: not offered.
        for announced in (self._announced(remote), self._announced(remote, api_token="wrong-token-0123456789"),
                          HassioServiceInfo(config={"host": "127.0.0.1", "port": 1}, name="Netvue Bridge",
                                            slug="local_netvue_bridge", uuid="1234"),
                          HassioServiceInfo(config={}, name="Netvue Bridge", slug="local_netvue_bridge", uuid="1234")):
            result = await flow.async_init(DOMAIN, context={"source": "hassio"}, data=announced)
            self.assertEqual((result["type"], result["reason"]), ("abort", "cannot_connect"))
        result = await flow.async_init(DOMAIN, context={"source": "hassio"},
                                       data=self._announced(remote, api_token=REMOTE_TOKEN))
        result = await flow.async_configure(result["flow_id"], {})
        self.assertEqual(result["data"], {"url": remote.url, "api_token": REMOTE_TOKEN})
        entry = result["result"]
        await self.hass.async_block_till_done()
        self.assertEqual(entry.state, ConfigEntryState.LOADED)
        # The app's token changed: the entry follows it, without a new offer.
        remote.api_token = new_token = "fedcba9876543210-token"
        reloads = []
        schedule = self.hass.config_entries.async_schedule_reload
        self.hass.config_entries.async_schedule_reload = lambda entry_id: (reloads.append(entry_id), schedule(entry_id))[1]
        result = await flow.async_init(DOMAIN, context={"source": "hassio"},
                                       data=self._announced(remote, api_token=new_token))
        self.assertEqual((result["type"], result["reason"]), ("abort", "already_configured"))
        await self.hass.async_block_till_done()
        self.assertEqual(entry.data["api_token"], new_token)
        self.assertEqual(entry.state, ConfigEntryState.LOADED)
        self.assertEqual(len(reloads), 1, "reloaded once, by the entry's own listener")

    async def test_the_app_new_token_loads_an_entry_that_failed_on_the_old_one(self):
        remote = await self._remote_bridge()
        entry = await self.setup_bridge(bridge=remote)
        # The app's token changed while Home Assistant was stopped: the setup fails.
        remote.api_token = new_token = "fedcba9876543210-token"
        await self.hass.config_entries.async_reload(entry.entry_id)
        self.assertEqual(entry.state, ConfigEntryState.SETUP_ERROR)
        result = await self.hass.config_entries.flow.async_init(
            DOMAIN, context={"source": "hassio"}, data=self._announced(remote, api_token=new_token))
        self.assertEqual((result["type"], result["reason"]), ("abort", "already_configured"))
        await self.hass.async_block_till_done()
        self.assertEqual(entry.data["api_token"], new_token)
        self.assertEqual(entry.state, ConfigEntryState.LOADED)

    def _on_the_lan(self, bridge: FakeBridge, **changes) -> ZeroconfServiceInfo:
        """The bridge as it announces itself on the LAN (mDNS)."""
        parts = urlsplit(bridge.url)
        return ZeroconfServiceInfo(**{
            "ip_address": ip_address(parts.hostname), "ip_addresses": [ip_address(parts.hostname)],
            "port": parts.port, "hostname": "netvue-bridge-bridge-2.local.", "type": "_netvue-bridge._tcp.local.",
            "name": "Netvue Bridge._netvue-bridge._tcp.local.",
            "properties": {"instance_id": bridge.instance_id}, **changes})

    async def test_a_bridge_on_the_lan_is_offered_and_asks_its_token(self):
        remote = await self._remote_bridge()
        flow = self.hass.config_entries.flow
        result = await flow.async_init(DOMAIN, context={"source": "zeroconf"}, data=self._on_the_lan(remote))
        self.assertEqual((result["type"], result["step_id"]), ("form", "zeroconf_confirm"))
        self.assertEqual(result["description_placeholders"], {"url": remote.url})
        fields = _fields(result)
        self.assertEqual([field["name"] for field in fields], ["api_token"])
        self.assertEqual(fields[0]["selector"]["text"]["type"], "password")
        for key in ("title", "description", "data.api_token", "data_description.api_token"):
            self.assertTrue(all((await _translated(self.hass, "config", f"step.zeroconf_confirm.{key}")).values()), key)
        # Announced again meanwhile: one offer.
        again = await flow.async_init(DOMAIN, context={"source": "zeroconf"}, data=self._on_the_lan(remote))
        self.assertEqual((again["type"], again["reason"]), ("abort", "already_in_progress"))
        result = await flow.async_configure(result["flow_id"], {"api_token": "wrong-token-0123456789"})
        self.assertEqual(result["errors"], {"base": "invalid_auth"})
        await remote.stop()
        result = await flow.async_configure(result["flow_id"], {"api_token": REMOTE_TOKEN})
        self.assertEqual(result["errors"], {"base": "cannot_connect"})
        await remote.start()
        # Another bridge answers there: not added under the announced identity.
        remote.instance_id = "bridge-3"
        result = await flow.async_configure(result["flow_id"], {"api_token": REMOTE_TOKEN})
        self.assertEqual(result["errors"], {"base": "another_bridge"})
        self.assertTrue(all((await _translated(self.hass, "config", "error.another_bridge")).values()))
        remote.instance_id = "bridge-2"
        result = await flow.async_configure(result["flow_id"], {"api_token": REMOTE_TOKEN})
        self.assertEqual(result["type"], "create_entry")
        self.assertEqual(result["data"], {"url": remote.url, "api_token": REMOTE_TOKEN})
        entry = result["result"]
        self.assertEqual(entry.unique_id, "bridge-2")
        await self.hass.async_block_till_done()
        self.assertEqual(entry.state, ConfigEntryState.LOADED)

    async def test_a_known_bridge_announced_elsewhere_keeps_its_address(self):
        # Anything on the LAN can announce a bridge's identity: its entry, and
        # the token it holds, stay with the address the user gave.
        remote = await self._remote_bridge()
        entry = await self.setup_bridge(bridge=remote)
        result = await self.hass.config_entries.flow.async_init(
            DOMAIN, context={"source": "zeroconf"},
            data=self._on_the_lan(remote, ip_address=ip_address("192.0.2.66"), port=9999))
        self.assertEqual((result["type"], result["reason"]), ("abort", "already_configured"))
        await self.hass.async_block_till_done()
        self.assertEqual(entry.data["url"], remote.url)

    async def test_a_discovered_bridge_added_by_hand_takes_over_its_offer(self):
        # #186: the offer waiting under Discovered does not refuse the manual add.
        remote = await self._remote_bridge()
        flow = self.hass.config_entries.flow
        offered = await flow.async_init(DOMAIN, context={"source": "zeroconf"}, data=self._on_the_lan(remote))
        self.assertEqual(offered["step_id"], "zeroconf_confirm")
        result = await flow.async_init(DOMAIN, context={"source": "user"})
        result = await flow.async_configure(
            result["flow_id"], {"connection": {"url": remote.url, "api_token": REMOTE_TOKEN}})
        self.assertEqual(result["type"], "create_entry")
        self.assertEqual(result["result"].unique_id, "bridge-2")
        await self.hass.async_block_till_done()
        self.assertEqual(flow.async_progress_by_handler(DOMAIN), [])

    async def test_a_known_bridge_with_a_new_identity_is_not_offered_again(self):
        # #187: a bridge that lost its data announces a new identity at the
        # address of its entry, which takes that identity by itself.
        remote = await self._remote_bridge()
        entry = await self.setup_bridge(bridge=remote)
        remote.instance_id = "bridge-lost-its-data"
        result = await self.hass.config_entries.flow.async_init(
            DOMAIN, context={"source": "zeroconf"}, data=self._on_the_lan(remote))
        self.assertEqual((result["type"], result["reason"]), ("abort", "already_configured"))
        self.assertEqual(entry.data["url"], remote.url)

    async def test_an_announcement_without_identity_or_port_is_ignored(self):
        remote = await self._remote_bridge()
        for changes in ({"properties": {}}, {"properties": {"instance_id": ""}}, {"port": None}):
            result = await self.hass.config_entries.flow.async_init(
                DOMAIN, context={"source": "zeroconf"}, data=self._on_the_lan(remote, **changes))
            self.assertEqual((result["type"], result["reason"]), ("abort", "cannot_connect"))
        # An IPv6 address goes between brackets in the URL.
        result = await self.hass.config_entries.flow.async_init(
            DOMAIN, context={"source": "zeroconf"},
            data=self._on_the_lan(remote, ip_address=ip_address("fd00::20"), port=8765))
        self.assertEqual(result["description_placeholders"], {"url": "http://[fd00::20]:8765"})

    async def test_the_app_announcement_never_moves_a_bridge(self):
        # Another app could announce a known bridge's address: the entry keeps
        # its address and its token unless it is reached at that same address.
        remote = await self._remote_bridge()
        other = FakeBridge()
        other.api_token, other.instance_id = "another-token-0123456789", "bridge-2"
        await other.start()
        self.addAsyncCleanup(other.stop)
        entry = await self.setup_bridge(bridge=remote)
        flow = self.hass.config_entries.flow
        result = await flow.async_init(DOMAIN, context={"source": "hassio"},
                                       data=self._announced(other, api_token=other.api_token))
        self.assertEqual((result["type"], result["reason"]), ("abort", "already_configured"))
        await self.hass.async_block_till_done()
        self.assertEqual(dict(entry.data) | {"url": remote.url, "api_token": REMOTE_TOKEN}, dict(entry.data))
        # An app's bridge is on this host: another address is not followed.
        result = await flow.async_init(DOMAIN, context={"source": "hassio"}, data=HassioServiceInfo(
            config={"host": "192.0.2.66", "port": 8765}, name="Netvue Bridge", slug="x", uuid="1234"))
        self.assertEqual((result["type"], result["reason"]), ("abort", "cannot_connect"))

    async def test_a_bridge_added_by_hand_is_not_offered_again(self):
        await self.setup_bridge()
        result = await self.hass.config_entries.flow.async_init(
            DOMAIN, context={"source": "hassio"}, data=self._announced(self.bridge))
        self.assertEqual((result["type"], result["reason"]), ("abort", "already_configured"))

    async def _remote_bridge(self, token: str = REMOTE_TOKEN) -> FakeBridge:
        """A second bridge, as on another host: its own port and an API token."""
        remote = FakeBridge()
        remote.api_token, remote.instance_id = token, "bridge-2"
        await remote.start()
        self.addAsyncCleanup(remote.stop)
        return remote

    async def test_bridge_on_another_host_needs_its_url_and_token(self):
        remote = await self._remote_bridge()
        flow = self.hass.config_entries.flow
        result = await flow.async_init(DOMAIN, context={"source": "user"})
        connection = next(field for field in _fields(result) if field["name"] == "connection")
        fields = {field["name"]: field for field in connection["schema"]}
        self.assertEqual(set(fields), {"url", "api_token"})
        self.assertEqual(fields["api_token"]["selector"]["text"]["type"], "password")
        self.assertTrue(all((await _translated(
            self.hass, "config", "step.user.sections.connection.name")).values()))
        for label, connection, error in [
            ("path", {"url": f"{remote.url}/api/v1"}, "invalid_connection"),
            ("scheme", {"url": "ftp://127.0.0.1:8765"}, "invalid_connection"),
            ("credentials", {"url": "http://user:pass@127.0.0.1:8765"}, "invalid_connection"),
            ("port", {"url": "http://127.0.0.1:99999"}, "invalid_connection"),
            ("no token", {"url": remote.url}, "invalid_auth"),
            ("wrong token", {"url": remote.url, "api_token": "wrong-token-0123456789"},
             "invalid_auth"),
            ("control character", {"url": remote.url, "api_token": "token\r\nX-Other: 1"},
             "invalid_connection"),
            ("unreachable", {"url": "http://127.0.0.1:1", "api_token": REMOTE_TOKEN},
             "cannot_connect"),
        ]:
            with self.subTest(label):
                result = await flow.async_init(DOMAIN, context={"source": "user"})
                result = await flow.async_configure(result["flow_id"], {"connection": connection})
                self.assertEqual(result["errors"], {"base": error})
                self.assertTrue(all((await _translated(
                    self.hass, "config", f"error.{error}")).values()))
                flow.async_abort(result["flow_id"])
        result = await flow.async_init(DOMAIN, context={"source": "user"})
        result = await flow.async_configure(result["flow_id"], {
            "connection": {"url": f" {remote.url}/ ", "api_token": f" {REMOTE_TOKEN} "}})
        self.assertEqual(result["type"], "create_entry")
        self.assertEqual(result["data"], {"url": remote.url, "api_token": REMOTE_TOKEN})
        await self.hass.async_block_till_done()
        cam = await self.create_entry()
        self.assertEqual(cam.entry.state, ConfigEntryState.LOADED)
        self.assertEqual(list(remote.cameras), [HOST])
        self.assertEqual(self.bridge.requests, [])
        self.assertEqual(self.state(cam, "sensor", "diagnostic").state, "live")
        # Removing the integration leaves the bridge its cameras.
        cam_entry = cam.entry
        diagnostics = await async_get_config_entry_diagnostics(self.hass, cam.entry)
        for secret in (REMOTE_TOKEN, remote.url):
            self.assertNotIn(secret, json.dumps(diagnostics, default=str))
            self.assertNotIn(secret, json.dumps(
                [state.as_dict() for state in self.hass.states.async_all()], default=str))
        await self.hass.config_entries.async_remove(cam_entry.entry_id)
        await self.hass.async_block_till_done()
        self.assertEqual(list(remote.cameras), [HOST])
        self.assertEqual(self.bridge.requests, [])

    async def _remote_entry(self, remote: FakeBridge) -> Camera:
        """The bridge entry on `remote`, with one camera."""
        flow = self.hass.config_entries.flow
        result = await flow.async_init(DOMAIN, context={"source": "user"})
        await flow.async_configure(result["flow_id"], {
            "connection": {"url": remote.url, "api_token": REMOTE_TOKEN}})
        await self.hass.async_block_till_done()
        return await self.create_entry()

    def _reauth_flows(self) -> list:
        return [progress for progress in self.hass.config_entries.flow.async_progress_by_handler(
            DOMAIN) if progress["context"]["source"] == "reauth"]

    def _reauth_issue(self, entry):
        return ir.async_get(self.hass).async_get_issue(
            "homeassistant", f"config_entry_reauth_{DOMAIN}_{entry.entry_id}")

    async def test_a_refused_token_starts_reauthentication(self):
        remote = await self._remote_bridge()
        cam = await self._remote_entry(remote)
        entry, before = cam.entry, self.entity_id(cam, "camera")
        flow = self.hass.config_entries.flow

        # The token changed on the bridge: the next update asks for the new one,
        # once, and a stream still served stays visible meanwhile.
        remote.api_token = new_token = "fedcba9876543210-token"
        await self.refresh()
        await self.refresh()
        self.assertEqual(len(self._reauth_flows()), 1)
        self.assertIsNotNone(self._reauth_issue(entry))
        self.assertNotEqual(self.state(cam, "camera").state, "unavailable")
        self.assertEqual(self.state(cam, "sensor", "diagnostic").state, "unavailable")

        flow_id = self._reauth_flows()[0]["flow_id"]
        result = await flow.async_configure(flow_id)
        self.assertEqual((result["type"], result["step_id"]), ("form", "reauth_confirm"))
        self.assertEqual([field["name"] for field in _fields(result)], ["api_token"])
        self.assertEqual(_fields(result)[0]["selector"]["text"]["type"], "password")
        self.assertNotIn(REMOTE_TOKEN, json.dumps([_fields(result),
                                                   result["description_placeholders"]]))
        self.assertTrue(all((await _translated(
            self.hass, "config", "step.reauth_confirm.description")).values()))
        for token, error in [(REMOTE_TOKEN, "invalid_auth"), ("", "invalid_auth"),
                             ("token\r\nX-Other: 1", "invalid_connection")]:
            with self.subTest(token=token):
                result = await flow.async_configure(flow_id, {"api_token": token})
                self.assertEqual(result["errors"], {"base": error})
        remote.status_override = 503
        result = await flow.async_configure(flow_id, {"api_token": new_token})
        self.assertEqual(result["errors"], {"base": "cannot_connect"})
        remote.status_override = None
        # Another bridge answers at that address: it does not get the entry, nor
        # is its token kept.
        remote.instance_id = "bridge-3"
        result = await flow.async_configure(flow_id, {"api_token": new_token})
        self.assertEqual((result["type"], result["errors"]), ("form", {"base": "another_bridge"}))
        self.assertEqual((entry.data["api_token"], entry.unique_id), (REMOTE_TOKEN, "bridge-2"))
        remote.instance_id = "bridge-2"

        # Reloaded once, on the same bridge, with its cameras and entities.
        with patch.object(integration, "async_setup_entry",
                          wraps=integration.async_setup_entry) as setup:
            result = await flow.async_configure(flow_id, {"api_token": f" {new_token} "})
            await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual((result["type"], result["reason"]), ("abort", "reauth_successful"))
        self.assertEqual(setup.call_count, 1)
        self.assertEqual(dict(entry.data), {"url": remote.url, "api_token": new_token,
                                            "bridge_id": "bridge-2",
                                            "followed_streams": ["netvue_192_168_10_2"]})
        self.assertEqual(entry.state, ConfigEntryState.LOADED)
        self.assertEqual(list(entry.subentries), [cam.id])
        self.assertEqual(self.entity_id(cam, "camera"), before)
        self.assertEqual(self.state(cam, "sensor", "diagnostic").state, "live")
        self.assertEqual(list(remote.cameras), [HOST])
        self.assertEqual(self._reauth_flows(), [])
        self.assertIsNone(self._reauth_issue(entry))

    async def test_reauthentication_of_an_entry_without_identity_takes_the_bridge_that_answers(self):
        # An entry from before the bridges had an identity: nothing to compare.
        remote = await self._remote_bridge()
        cam = await self._remote_entry(remote)
        entry = cam.entry
        remote.api_token, remote.instance_id = "fedcba9876543210-token", "bridge-3"
        self.hass.config_entries.async_update_entry(entry, unique_id=None)
        await self.hass.async_block_till_done(wait_background_tasks=True)
        await self.hass.config_entries.async_reload(entry.entry_id)
        await self.hass.async_block_till_done()
        self.assertEqual(entry.state, ConfigEntryState.SETUP_ERROR)
        result = await self.hass.config_entries.flow.async_configure(
            self._reauth_flows()[0]["flow_id"], {"api_token": remote.api_token})
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(result["reason"], "reauth_successful")
        self.assertEqual((entry.state, entry.unique_id), (ConfigEntryState.LOADED, "bridge-3"))

    async def test_a_token_refused_at_start_waits_for_the_new_one(self):
        remote = await self._remote_bridge()
        cam = await self._remote_entry(remote)
        entry, before = cam.entry, self.entity_id(cam, "camera")
        flow = self.hass.config_entries.flow
        remote.api_token = new_token = "fedcba9876543210-token"
        await self.hass.config_entries.async_reload(entry.entry_id)
        await self.hass.async_block_till_done()
        self.assertEqual(entry.state, ConfigEntryState.SETUP_ERROR)
        self.assertEqual(len(self._reauth_flows()), 1)
        self.assertTrue(all((await _translated(
            self.hass, "exceptions", "token_refused.message")).values()))
        # Reauthentication, as Home Assistant offers it, loads the entry.
        result = await flow.async_configure(self._reauth_flows()[0]["flow_id"],
                                            {"api_token": new_token})
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(result["reason"], "reauth_successful")
        self.assertEqual(entry.state, ConfigEntryState.LOADED)
        self.assertEqual(self.entity_id(cam, "camera"), before)
        # So does Reconfigure with the same URL and the new token.
        remote.api_token = newer_token = "0f1e2d3c4b5a6978-token"
        await self.hass.config_entries.async_reload(entry.entry_id)
        await self.hass.async_block_till_done()
        self.assertEqual(entry.state, ConfigEntryState.SETUP_ERROR)
        result = await flow.async_init(
            DOMAIN, context={"source": "reconfigure", "entry_id": entry.entry_id})
        result = await flow.async_configure(result["flow_id"], {
            "connection": {"url": remote.url, "api_token": newer_token}})
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(result["reason"], "reconfigure_successful")
        self.assertEqual(entry.state, ConfigEntryState.LOADED)
        self.assertEqual(entry.data["api_token"], newer_token)
        self.assertEqual(list(entry.subentries), [cam.id])
        self.assertEqual(self.state(cam, "sensor", "diagnostic").state, "live")

    async def test_a_token_given_to_this_hosts_bridge_is_asked_for_and_kept(self):
        # The production setup of docs/network-and-security.md, "Token on the
        # loopback": an entry without URL, then a token on the bridge.
        entry = await self.setup_bridge()
        cam = await self.create_entry()
        flow = self.hass.config_entries.flow
        self.bridge.api_token = token = "a1b2c3d4e5f60718-token"
        await self.refresh()
        await self.refresh()
        self.assertEqual(len(self._reauth_flows()), 1)
        self.assertIsNotNone(self._reauth_issue(entry))
        result = await flow.async_configure(self._reauth_flows()[0]["flow_id"],
                                            {"api_token": f" {token} "})
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual((result["type"], result["reason"]), ("abort", "reauth_successful"))
        # Still this host's bridge: no URL is stored, only the token.
        self.assertEqual(dict(entry.data), {"api_token": token, "bridge_id": "bridge-1", "followed_streams": ["netvue_192_168_10_2"]})
        self.assertEqual(entry.state, ConfigEntryState.LOADED)
        self.assertEqual(self.state(cam, "sensor", "diagnostic").state, "live")
        self.assertEqual(self._reauth_flows(), [])
        self.assertIsNone(self._reauth_issue(entry))
        # RTSP stays without credentials on the loopback, whatever the API token.
        entity = camera.get_camera_from_entity_id(self.hass, self.entity_id(cam, "camera"))
        self.assertEqual(await entity.stream_source(), f"rtsp://127.0.0.1:8554/{STREAM_NAME}")
        # Reconfigure with nothing typed keeps the token, as the bridge is the same;
        # dropping it would fail the status check with invalid_auth.
        result = await flow.async_init(
            DOMAIN, context={"source": "reconfigure", "entry_id": entry.entry_id})
        result = await flow.async_configure(result["flow_id"], {})
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(result["reason"], "reconfigure_successful")
        self.assertEqual(dict(entry.data), {"api_token": token, "bridge_id": "bridge-1", "followed_streams": ["netvue_192_168_10_2"]})
        self.assertEqual(entry.state, ConfigEntryState.LOADED)
        self.assertEqual(self.state(cam, "sensor", "diagnostic").state, "live")

    async def test_the_streams_are_read_on_the_bridges_rtsp_port(self):
        # A bridge whose RTSP port is not 8554 (--rtsp-listen, #105).
        self.bridge.rtsp_port = 9554
        entry = await self.setup_bridge()
        cam = await self.create_entry()
        await self.refresh()
        self.assertEqual(entry.data.get("rtsp_port"), 9554)
        self.assertEqual(entry.state, ConfigEntryState.LOADED)
        self.assertEqual(self.state(cam, "sensor", "diagnostic").state, "live")
        entity = camera.get_camera_from_entity_id(self.hass, self.entity_id(cam, "camera"))
        self.assertEqual(await entity.stream_source(), f"rtsp://127.0.0.1:9554/{STREAM_NAME}")
        # The bridge restarted on another port: Home Assistant follows it.
        self.bridge.rtsp_port = 7554
        for item in self.bridge.cameras.values():
            item["rtsp_url"] = f"rtsp://127.0.0.1:7554/{item['stream_name']}"
        await self.refresh()
        await self.refresh()
        self.assertEqual(entry.data.get("rtsp_port"), 7554)
        self.assertEqual(self.state(cam, "sensor", "diagnostic").state, "live")
        entity = camera.get_camera_from_entity_id(self.hass, self.entity_id(cam, "camera"))
        self.assertEqual(await entity.stream_source(), f"rtsp://127.0.0.1:7554/{STREAM_NAME}")
        # A port no reader could use is an invalid status: the bridge shows unavailable.
        for invalid in (0, 65536, "8554"):
            self.bridge.rtsp_port = invalid
            await self.refresh()
            self.assertEqual(self.state(cam, "sensor", "diagnostic").state, "unavailable")
            self.assertEqual(entry.data.get("rtsp_port"), 7554)
        # The bounds of a port, then a bridge older than the field, on 8554.
        for given, stored in ((1, 1), (65535, 65535), (None, 8554)):
            self.bridge.rtsp_port = given
            await self.refresh()
            await self.refresh()
            self.assertEqual(entry.data.get("rtsp_port"), stored)
            self.assertEqual(self.state(cam, "sensor", "diagnostic").state, "live")

    async def test_another_bridge_gets_the_cameras_and_nothing_is_removed(self):
        entry = await self.setup_bridge()
        cam = await self.create_entry()
        before = self.entity_id(cam, "camera")
        remote = await self._remote_bridge()
        flow = self.hass.config_entries.flow

        async def reconfigure(values):
            result = await flow.async_init(
                DOMAIN, context={"source": "reconfigure", "entry_id": entry.entry_id})
            self.assertEqual(result["step_id"], "reconfigure")
            self.assertNotIn(REMOTE_TOKEN, json.dumps(_fields(result)))
            # Nothing untranslated in the text, such as "—" for no token.
            self.assertFalse(result["description_placeholders"])
            result = await flow.async_configure(result["flow_id"], values)
            await self.hass.async_block_till_done()
            return result

        result = await reconfigure({"connection": {"url": remote.url}})
        self.assertEqual(result["errors"], {"base": "invalid_auth"})
        flow.async_abort(result["flow_id"])
        result = await reconfigure({"connection": {"url": remote.url, "api_token": REMOTE_TOKEN}})
        self.assertEqual(result["reason"], "reconfigure_successful")
        # Home Assistant's own text, for the bridge as for a camera: none is kept here.
        self.assertEqual(result["translation_domain"], "homeassistant")
        self.assertEqual(dict(entry.data), {
            "url": remote.url, "api_token": REMOTE_TOKEN, "bridge_id": "bridge-2",
            "followed_streams": ["netvue_192_168_10_2"]})
        self.assertEqual(entry.state, ConfigEntryState.LOADED)
        # Same camera, entities, stream and name, now on the other bridge.
        self.assertEqual(self.entity_id(cam, "camera"), before)
        self.assertEqual((remote.cameras[HOST]["stream_name"], remote.cameras[HOST]["name"]),
                         (STREAM_NAME, "Test"))
        # The previous bridge keeps its own.
        self.assertEqual(list(self.bridge.cameras), [HOST])
        # An empty token keeps the stored one.
        result = await reconfigure({"connection": {"url": remote.url}})
        self.assertEqual(result["reason"], "reconfigure_successful")
        self.assertEqual(entry.data["api_token"], REMOTE_TOKEN)
        # An unreachable bridge is not saved.
        remote.status_override = 503
        result = await reconfigure({"connection": {"url": remote.url}})
        self.assertEqual(result["errors"], {"base": "cannot_connect"})
        flow.async_abort(result["flow_id"])
        remote.status_override = None
        # Back to this host's bridge: no URL, and the other bridge's token stays out.
        result = await reconfigure({})
        self.assertEqual(result["reason"], "reconfigure_successful")
        self.assertNotIn("url", entry.data)
        self.assertNotIn("api_token", entry.data)
        # Nor does it go to another bridge typed in.
        remote.requests.clear()
        result = await reconfigure({"connection": {"url": remote.url}})
        self.assertEqual(result["errors"], {"base": "invalid_auth"})
        flow.async_abort(result["flow_id"])
        self.assertEqual(entry.state, ConfigEntryState.LOADED)
        self.assertEqual(self.entity_id(cam, "camera"), before)


class CameraFlowTests(HassTestCase):
    async def test_add_camera_lists_discovered_cameras_and_starts_only_the_chosen_one(self):
        await self.setup_bridge()
        self.bridge.discovered = [HOST, OTHER_HOST]
        result = await self.camera_flow()
        self.assertEqual((result["type"], result["step_id"]), ("form", "installed"))
        self.assertEqual(result["errors"], {})
        host = next(field for field in _fields(result) if field["name"] == "host")
        self.assertEqual(host["selector"]["select"]["options"], [HOST, OTHER_HOST])
        self.assertTrue(host["selector"]["select"]["custom_value"])
        self.assertEqual(self.bridge.cameras, {})  # discovery starts nothing
        result = await self.hass.config_entries.subentries.async_configure(
            result["flow_id"], {"name": "Cuisine", "host": OTHER_HOST})
        self.assertEqual(result["type"], "create_entry")
        self.assertEqual((result["title"], result["data"]), ("Cuisine", {
            "host": OTHER_HOST, "stream_name": "netvue_192_168_10_3", "quality": "hd"}))
        await self.hass.async_block_till_done()
        self.assertEqual(list(self.bridge.cameras), [OTHER_HOST])
        camera = self.bridge.cameras[OTHER_HOST]
        self.assertEqual((camera["stream_name"], camera["name"]), ("netvue_192_168_10_3", "Cuisine"))
        # Known by its stream, which never changes.
        self.assertEqual([subentry.unique_id for subentry in self.bridge_entry.subentries.values()],
                         ["netvue_192_168_10_3"])

    async def test_the_network_search_is_shown_while_it_runs(self):
        await self.setup_bridge()
        self.bridge.discovered = [HOST]
        manager = self.hass.config_entries.subentries

        def searches() -> int:
            return self.bridge.requests.count(("POST", "/api/v1/discovery"))

        async def installed():
            result = await manager.async_init(
                (self.bridge_entry.entry_id, "camera"), context={"source": "user"})
            result = await manager.async_configure(result["flow_id"], {"next_step_id": "installed"})
            self.assertEqual((result["type"], result["step_id"], result["progress_action"]),
                             (FlowResultType.SHOW_PROGRESS, "discover", "discover"))
            return await self.advance(result)

        for key in ("progress.discover", "step.discover.title"):
            self.assertTrue(all((await _translated(
                self.hass, "config_subentries", f"camera.{key}")).values()), key)
        # The search fails: the form, for a typed address, and no second search by it.
        self.bridge.refuse = {("POST", "/api/v1/discovery"): (409, "discovery already running")}
        result = await installed()
        self.assertEqual((result["type"], result["step_id"], result["errors"]),
                         (FlowResultType.FORM, "installed", {"base": "discovery_failed"}))
        result = await manager.async_configure(result["flow_id"], {"name": " ", "host": HOST})
        self.assertEqual((result["type"], result["step_id"], result["errors"]),
                         (FlowResultType.FORM, "installed", {"base": "invalid_name"}))
        self.assertEqual(searches(), 1)
        manager.async_abort(result["flow_id"])
        # Asked again, the bridge searches again, and the camera found is added.
        self.bridge.refuse = {}
        result = await installed()
        self.assertEqual((result["type"], result["step_id"], result["errors"]), (FlowResultType.FORM, "installed", {}))
        host = next(field for field in _fields(result) if field["name"] == "host")
        self.assertEqual(host["selector"]["select"]["options"], [HOST])
        self.assertEqual(searches(), 2)
        result = await manager.async_configure(result["flow_id"], {"name": "Jardin", "host": HOST})
        self.assertEqual((result["type"], result["title"]), (FlowResultType.CREATE_ENTRY, "Jardin"))
        self.assertEqual(searches(), 2)

    async def test_a_camera_of_the_netvue_account_is_offered_through_the_cloud(self):
        await self.setup_bridge()
        self.bridge.discovered = [HOST]
        self.bridge.relay = [{"host": "relay-AB12CD34", "name": "Chalet", "serial_number": "AB12CD34"}]
        result = await self.camera_flow()
        host = next(field for field in _fields(result) if field["name"] == "host")
        self.assertEqual(host["selector"]["select"]["options"],
                         [{"value": HOST, "label": HOST},
                          {"value": "relay-AB12CD34", "label": "Chalet · Netvue cloud"}])
        result = await self.hass.config_entries.subentries.async_configure(
            result["flow_id"], {"name": "Chalet", "host": "relay-AB12CD34", "quality": "sd"})
        self.assertEqual(result["type"], "create_entry")
        self.assertEqual(result["data"], {"host": "relay-AB12CD34", "stream_name": "netvue_ab12cd34",
                                          "quality": "sd", "serial_number": "AB12CD34"})
        await self.hass.async_block_till_done()
        self.assertEqual(self.bridge.cameras["relay-AB12CD34"]["stream_name"], "netvue_ab12cd34")
        # Added, it is no longer offered.
        result = await self.camera_flow()
        host = next(field for field in _fields(result) if field["name"] == "host")
        self.assertEqual(host["selector"]["select"]["options"], [HOST])

    async def test_an_invalid_relay_camera_fails_the_search(self):
        await self.setup_bridge()
        for record in ({"host": "relay-a b", "name": "x", "serial_number": "a b"},
                       {"host": "192.168.10.9", "name": "x", "serial_number": "S"},
                       {"host": "relay-S", "name": "x"}):
            self.bridge.relay = [record]
            result = await self.camera_flow()
            self.assertEqual(result["errors"], {"base": "discovery_failed"})

    async def test_a_discovered_camera_is_named_after_its_serial_number(self):
        await self.setup_bridge()
        self.bridge.discovered = [{"host": OTHER_HOST, "metadata": {"serial_number": "AB12CD34"}}]
        result = await self.camera_flow({"name": "Cuisine", "host": OTHER_HOST})
        self.assertEqual(result["data"], {"host": OTHER_HOST, "stream_name": "netvue_ab12cd34",
                                          "quality": "hd", "serial_number": "AB12CD34"})
        await self.hass.async_block_till_done()
        self.assertEqual(self.bridge.cameras[OTHER_HOST]["stream_name"], "netvue_ab12cd34")
        # The same camera, typed at another address, is already configured.
        self.bridge.discovered = [{"host": HOST, "metadata": {"serial_number": "AB12CD34"}}]
        result = await self.camera_flow({"name": "Encore", "host": HOST})
        self.assertEqual(result["errors"], {"base": "already_configured"})

    async def test_typed_address_is_validated_and_duplicates_refused(self):
        cam = await self.create_entry()
        self.bridge.discovered = [HOST]  # already configured: not offered
        result = await self.camera_flow()
        self.assertEqual(result["errors"], {"base": "no_cameras"})
        host = next(field for field in _fields(result) if field["name"] == "host")
        self.assertEqual(host["selector"]["select"]["options"], [])
        # The bridge decides which addresses it takes (private ones unless
        # NETVUE_ALLOW_NONPRIVATE=1): its refusal is shown with its reason.
        reason = 'invalid camera configuration: invalid camera address: "8.8.8.8" is not a private or loopback IPv4 address'
        self.bridge.status_override, self.bridge.error = 400, reason
        result = await self.hass.config_entries.subentries.async_configure(
            result["flow_id"], {"name": "Cam", "host": "8.8.8.8"})
        self.assertEqual((result["errors"], result["description_placeholders"]), (
            {"base": "cannot_connect"}, {"error": f"Bridge returned HTTP 400: {reason}"}))
        self.bridge.status_override = None
        for user_input, error in (
            ({"name": "Cam", "host": "not-an-ip"}, "invalid_host"),
            ({"name": "Cam", "host": "192.168.10.999"}, "invalid_host"),
            ({"name": "   ", "host": OTHER_HOST}, "invalid_name"),
            ({"name": "Cam", "host": HOST}, "already_configured"),
        ):
            with self.subTest(**user_input):
                result = await self.hass.config_entries.subentries.async_configure(
                    result["flow_id"], user_input)
                self.assertEqual(result["errors"], {"base": error})
        self.assertEqual(list(cam.entry.subentries), [cam.id])
        self.assertEqual(list(self.bridge.cameras), [HOST])

    async def test_discovery_failure_still_allows_a_typed_address(self):
        await self.setup_bridge()
        self.bridge.status_override = 409  # a discovery already in progress
        result = await self.camera_flow()
        self.assertEqual(result["errors"], {"base": "discovery_failed"})
        self.bridge.status_override = None
        result = await self.hass.config_entries.subentries.async_configure(
            result["flow_id"], {"name": "Garage", "host": f" {HOST} "})
        self.assertEqual(result["type"], "create_entry")
        await self.hass.async_block_till_done()
        self.assertIn(HOST, self.bridge.cameras)

    async def test_reconfigure_moves_the_session_and_keeps_the_entities_and_stream(self):
        cam = await self.create_entry(name="Salon")
        await self.create_entry(host="192.168.10.4", name="Other")
        before = self.entity_id(cam, "camera")
        manager = self.hass.config_entries.subentries
        result = await manager.async_init((cam.entry.entry_id, "camera"),
                                          context={"source": "reconfigure", "subentry_id": cam.id})
        self.assertEqual(result["step_id"], "camera")
        result = await manager.async_configure(
            result["flow_id"], {"name": "Salon", "local": {"host": "192.168.10.4"}})
        self.assertEqual(result["errors"], {"base": "already_configured"})
        result = await manager.async_configure(
            result["flow_id"], {"name": "Séjour", "local": {"host": OTHER_HOST}})
        self.assertEqual(result["reason"], "reconfigure_successful")
        self.assertEqual(result["translation_domain"], "homeassistant")
        await self.hass.async_block_till_done()
        self.assertEqual(cam.entry.state, ConfigEntryState.LOADED)
        self.assertEqual(sorted(self.bridge.cameras), [OTHER_HOST, "192.168.10.4"])
        # Recorders keep reading the camera's stream.
        self.assertEqual(self.bridge.cameras[OTHER_HOST]["stream_name"], STREAM_NAME)
        self.assertEqual(self.entity_id(cam, "camera"), before)
        device = dr.async_get(self.hass).async_get_device_by_identifier((DOMAIN, cam.id), cam.entry.entry_id)
        self.assertEqual(device.name, "Séjour")
        entity = camera.get_camera_from_entity_id(self.hass, before)
        self.assertEqual(await entity.stream_source(), f"rtsp://127.0.0.1:8554/{STREAM_NAME}")
        # A new camera at the address left gets a stream of its own.
        await self.create_entry(name="Nouvelle")
        self.assertEqual(self.bridge.cameras[HOST]["stream_name"], f"{STREAM_NAME}_2")

    async def test_quality_change_restarts_the_session_in_that_quality(self):
        cam = await self.create_entry(name="Entrée")
        before = self.entity_id(cam, "camera")
        manager = self.hass.config_entries.subentries

        async def reconfigure(quality):
            result = await manager.async_init(
                (cam.entry.entry_id, "camera"),
                context={"source": "reconfigure", "subentry_id": cam.id})
            # On the local network only: no account lists it, so no online section.
            self.assertEqual([field["name"] for field in _fields(result)], ["name", "local"])
            result = await manager.async_configure(
                result["flow_id"], {"name": "Entrée", "local": {"host": HOST, "quality": quality}})
            self.assertEqual(result["reason"], "reconfigure_successful")
            await self.hass.async_block_till_done()

        self.bridge.added.clear()
        await reconfigure("sd")
        self.assertEqual(self.bridge.cameras[HOST]["quality"], "sd")
        await reconfigure("hd")
        self.assertEqual(self.bridge.cameras[HOST]["quality"], "hd")
        # Changed in place, never removed and added again.
        self.assertEqual([body["quality"] for _, body in self.bridge.updated], ["sd", "hd"])
        self.assertEqual(self.bridge.added, [])
        self.assertEqual(self.entity_id(cam, "camera"), before)
        self.assertEqual(self.state(cam, "sensor", "diagnostic").state, "live")

    async def test_removed_camera_loses_its_session_device_and_entities(self):
        cam = await self.create_entry()
        other = await self.create_entry(host=OTHER_HOST, name="Other")
        camera_entity = self.entity_id(cam, "camera")
        self.hass.config_entries.async_remove_subentry(cam.entry, cam.id)
        await self.hass.async_block_till_done()
        self.assertEqual(list(self.bridge.cameras), [OTHER_HOST])
        self.assertIsNone(self.hass.states.get(camera_entity))
        self.assertIsNone(er.async_get(self.hass).async_get(camera_entity))
        self.assertIsNone(dr.async_get(self.hass).async_get_device_by_identifier((DOMAIN, cam.id), cam.entry.entry_id))
        self.assertEqual(self.state(other, "sensor", "diagnostic").state, "live")

    async def test_a_change_the_bridge_refuses_is_shown_in_the_form(self):
        cam = await self.create_entry(name="Salon")
        manager = self.hass.config_entries.subentries
        result = await manager.async_init((cam.entry.entry_id, "camera"),
                                          context={"source": "reconfigure", "subentry_id": cam.id})
        # Another camera took the address in the bridge since the last update.
        self.bridge.add(OTHER_HOST, "web_camera")
        result = await manager.async_configure(
            result["flow_id"], {"name": "Salon", "local": {"host": OTHER_HOST}})
        self.assertEqual(result["errors"], {"base": "already_configured"})
        self.bridge.status_override = 503
        result = await manager.async_configure(result["flow_id"], {"name": "Séjour", "local": {"host": HOST}})
        self.assertEqual(result["errors"], {"base": "cannot_connect"})
        # The bridge's reason is shown, as for an address it refuses.
        reason = "invalid camera configuration: camera and source addresses must differ"
        self.bridge.status_override, self.bridge.error = 400, reason
        result = await manager.async_configure(result["flow_id"], {"name": "Séjour", "local": {"host": HOST}})
        self.assertEqual((result["errors"], result["description_placeholders"]), (
            {"base": "cannot_connect"}, {"error": f"Bridge returned HTTP 400: {reason}"}))
        self.assertTrue(all("{error}" in text for text in (await _translated(
            self.hass, "config_subentries", "camera.error.cannot_connect")).values()))
        self.bridge.status_override = None
        self.assertEqual(cam.entry.subentries[cam.id].title, "Salon")
        self.assertEqual(self.bridge.cameras[HOST].get("name"), "Salon")


class BridgeListTests(HassTestCase):
    """Home Assistant follows the bridge's cameras, and changes them there."""

    def changes(self) -> list[tuple[str, str]]:
        """The bridge requests that changed a camera."""
        return [request for request in self.bridge.requests
                if request[0] != "GET" and "/cameras" in request[1]]

    async def test_a_bridge_just_added_gives_its_cameras_at_once(self):
        # No wait for the next poll: the cameras the bridge already has are in
        # Home Assistant as soon as the bridge is added.
        self.bridge.cameras[HOST] = {"host": HOST, "stream_name": STREAM_NAME, "name": "Garage", "state": "live",
                                     "rtsp_url": f"rtsp://127.0.0.1:8554/{STREAM_NAME}"}
        await self.setup_bridge()
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual([(subentry.title, subentry.data["host"])
                          for subentry in self.bridge_entry.subentries.values()], [("Garage", HOST)])
        self.assertTrue(self.hass.states.async_entity_ids("camera"))

    async def test_removing_a_camera_never_removes_another_at_its_address(self):
        """Removed in Home Assistant, a camera leaves the bridge by its stream: another
        camera now at its address stays."""
        cam = await self.create_entry(name="Garage")
        # Another bridge, which has another camera at that address.
        self.bridge.cameras.clear()
        self.bridge.add(HOST, "other")
        self.bridge.instance_id = "bridge-2"
        with self.assertLogs("custom_components.netvue_bridge", "WARNING"):
            await self.refresh()
        # The refusal is logged once, not at every update.
        with self.assertNoLogs("custom_components.netvue_bridge", "WARNING"):
            await self.refresh()
        self.hass.config_entries.async_remove_subentry(cam.entry, cam.id)
        await self.hass.async_block_till_done()
        self.assertEqual(self.bridge.cameras[HOST]["stream_name"], "other")

    async def test_a_camera_removed_while_the_bridge_refuses_never_comes_back(self):
        """Removed in Home Assistant while the bridge refuses the deletion, a camera
        stays removed after the reload, and is deleted again at each update until the
        bridge accepts (#97)."""
        cam = await self.create_entry(name="Garage")
        other = await self.create_entry(host=OTHER_HOST, name="Jardin")
        self.bridge.refuse_delete = 503
        with self.assertLogs("custom_components.netvue_bridge", "WARNING"):
            self.hass.config_entries.async_remove_subentry(cam.entry, cam.id)
            await self.hass.async_block_till_done(wait_background_tasks=True)
        # Refused again at the next update, logged only once.
        with self.assertNoLogs("custom_components.netvue_bridge", "WARNING"):
            await self.refresh()
        self.assertIn(HOST, self.bridge.cameras)
        self.assertEqual(list(self.bridge_entry.subentries), [other.id])
        # Also after a restart of Home Assistant.
        await self.hass.config_entries.async_reload(self.bridge_entry.entry_id)
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(list(self.bridge_entry.subentries), [other.id])
        self.bridge.refuse_delete = None
        await self.refresh()
        self.assertNotIn(HOST, self.bridge.cameras)
        self.assertEqual(list(self.bridge_entry.subentries), [other.id])
        self.assertNotIn("deleted_streams", self.bridge_entry.data)
        self.assertEqual(self.state(other, "sensor", "diagnostic").state, "live")

    async def test_a_camera_removed_during_a_deletion_is_kept_for_deletion(self):
        """A camera removed while the deletion of another one waits for the bridge is
        not forgotten when that deletion ends."""
        cam = await self.create_entry(name="Garage")
        other = await self.create_entry(host=OTHER_HOST, name="Jardin")
        entry = self.bridge_entry
        self.bridge.refuse_delete = 503
        with self.assertLogs("custom_components.netvue_bridge", "WARNING"):
            self.hass.config_entries.async_remove_subentry(entry, cam.id)
            await self.hass.async_block_till_done(wait_background_tasks=True)
        self.bridge.refuse_delete = None
        started, release = asyncio.Event(), asyncio.Event()
        delete = coordinator_module.async_delete_camera

        async def slow_delete(hass, address, host):
            started.set()
            await release.wait()
            return await delete(hass, address, host)

        with patch.object(coordinator_module, "async_delete_camera", side_effect=slow_delete):
            refresh = self.hass.async_create_task(entry.runtime_data.async_refresh())
            await started.wait()
            self.hass.config_entries.async_remove_subentry(entry, other.id)
            release.set()
            await refresh
            await self.hass.async_block_till_done(wait_background_tasks=True)
        await self.refresh()
        self.assertEqual(self.bridge.cameras, {})
        self.assertEqual(list(entry.subentries), [])

    async def test_a_camera_removed_while_the_bridge_is_away_stays_removed(self):
        """Removed while the entry waits for the bridge, which has no listener then, a
        camera is deleted once the bridge answers again."""
        cam = await self.create_entry(name="Garage")
        other = await self.create_entry(host=OTHER_HOST, name="Jardin")
        entry = self.bridge_entry
        self.bridge.status_override = 503
        await self.hass.config_entries.async_reload(entry.entry_id)
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(entry.state, ConfigEntryState.SETUP_RETRY)
        self.hass.config_entries.async_remove_subentry(entry, cam.id)
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.bridge.status_override = None
        await self.hass.config_entries.async_reload(entry.entry_id)
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(entry.state, ConfigEntryState.LOADED)
        self.assertEqual(list(entry.subentries), [other.id])
        self.assertEqual(list(self.bridge.cameras), [OTHER_HOST])

    async def test_a_camera_added_again_before_its_deletion_stays(self):
        """Added back in Home Assistant before the bridge accepted its deletion, a
        camera is not deleted from the bridge any more."""
        cam = await self.create_entry(name="Garage")
        self.bridge.refuse_delete = 503
        with self.assertLogs("custom_components.netvue_bridge", "WARNING"):
            self.hass.config_entries.async_remove_subentry(cam.entry, cam.id)
            await self.hass.async_block_till_done(wait_background_tasks=True)
        again = await self.create_entry(name="Garage")
        self.bridge.refuse_delete = None
        await self.refresh()
        self.assertIn(HOST, self.bridge.cameras)
        self.assertEqual(list(self.bridge_entry.subentries), [again.id])
        self.assertNotIn("deleted_streams", self.bridge_entry.data)

    async def test_a_camera_without_its_stream_name_is_an_invalid_status(self):
        cam = await self.create_entry()
        self.bridge.cameras[OTHER_HOST] = {"host": OTHER_HOST, "quality": "hd", "state": "live"}
        await self.refresh()
        self.assertEqual(self.state(cam, "sensor", "diagnostic").state, "unavailable")
        self.assertEqual(self.bridge_entry.state, ConfigEntryState.LOADED)
        self.assertEqual([subentry.unique_id for subentry in self.bridge_entry.subentries.values()],
                         [STREAM_NAME])

    async def test_a_camera_added_in_the_bridge_appears_in_home_assistant(self):
        await self.create_entry(name="Garage")
        self.bridge.add(OTHER_HOST, "web_camera", name="Jardin", quality="sd")
        self.bridge.add("192.168.10.4", "unnamed")
        self.bridge.requests.clear()
        await self.refresh()
        entry = self.bridge_entry
        cameras = {subentry.unique_id: (subentry.title, dict(subentry.data))
                   for subentry in entry.subentries.values()}
        self.assertEqual(cameras["web_camera"], ("Jardin", {
            "host": OTHER_HOST, "stream_name": "web_camera", "quality": "sd"}))
        self.assertEqual(cameras["unnamed"][0], "unnamed")
        # Read-only at once, as Home Assistant gives it back after a restart.
        self.assertEqual({type(subentry.data) for subentry in entry.subentries.values()},
                         {MappingProxyType})
        self.assertEqual(entry.state, ConfigEntryState.LOADED)
        jardin = Camera(entry, next(subentry_id for subentry_id, subentry in entry.subentries.items()
                                    if subentry.unique_id == "web_camera"))
        self.assertEqual(self.state(jardin, "sensor", "diagnostic").state, "live")
        device = dr.async_get(self.hass).async_get_device_by_identifier((DOMAIN, jardin.id), entry.entry_id)
        self.assertEqual(device.name, "Jardin")
        # Copied from the bridge: nothing is written back, and nothing reloads in a loop.
        await self.refresh()
        self.assertEqual(self.changes(), [])
        coordinator = entry.runtime_data
        await self.refresh()
        self.assertIs(entry.runtime_data, coordinator)

    async def test_a_camera_removed_from_the_bridge_leaves_home_assistant(self):
        cam = await self.create_entry(name="Garage")
        other = await self.create_entry(host=OTHER_HOST, name="Jardin")
        entity_id = self.entity_id(cam, "camera")
        del self.bridge.cameras[HOST]
        self.bridge.requests.clear()
        await self.refresh()
        self.assertEqual(list(cam.entry.subentries), [other.id])
        self.assertIsNone(er.async_get(self.hass).async_get(entity_id))
        self.assertIsNone(dr.async_get(self.hass).async_get_device_by_identifier(
            (DOMAIN, cam.id), cam.entry.entry_id))
        # Not deleted from the bridge again.
        self.assertEqual(self.changes(), [])
        self.assertEqual(self.state(other, "sensor", "diagnostic").state, "live")

    async def test_a_camera_changed_in_the_bridge_is_changed_in_home_assistant(self):
        cam = await self.create_entry(name="Garage")
        entity_id = self.entity_id(cam, "camera")
        devices = dr.async_get(self.hass)
        device = devices.async_get_device_by_identifier((DOMAIN, cam.id), cam.entry.entry_id)
        devices.async_update_device(device.id, name_by_user="Garage 1")
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(self.bridge.cameras[HOST]["name"], "Garage 1")
        # Moved, set to SD and renamed in the bridge's page.
        record = self.bridge.cameras.pop(HOST)
        self.bridge.cameras[OTHER_HOST] = {**record, "host": OTHER_HOST, "quality": "sd",
                                           "name": "Atelier"}
        self.bridge.requests.clear()
        await self.refresh()
        await self.hass.async_block_till_done(wait_background_tasks=True)
        subentry = cam.entry.subentries[cam.id]
        self.assertEqual((subentry.title, subentry.data["host"], subentry.data["quality"]),
                         ("Atelier", OTHER_HOST, "sd"))
        # The bridge's name shows, in place of the one given on the device page.
        device = devices.async_get(device.id)
        self.assertEqual((device.name, device.name_by_user), ("Atelier", None))
        self.assertEqual(self.entity_id(cam, "camera"), entity_id)
        self.assertEqual(self.state(cam, "sensor", "diagnostic").state, "live")
        # Nothing is sent back, and the entry reloads once.
        coordinator = cam.entry.runtime_data
        await self.refresh()
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(self.changes(), [])
        self.assertIs(cam.entry.runtime_data, coordinator)

    async def test_a_camera_renamed_in_home_assistant_is_renamed_in_the_bridge(self):
        cam = await self.create_entry(name="Garage")
        manager = self.hass.config_entries.subentries
        result = await manager.async_init((cam.entry.entry_id, "camera"),
                                          context={"source": "reconfigure", "subentry_id": cam.id})
        await manager.async_configure(result["flow_id"], {"name": "Atelier", "local": {"host": HOST}})
        await self.hass.async_block_till_done()
        self.assertEqual(self.bridge.cameras[HOST]["name"], "Atelier")
        self.assertEqual(self.bridge.updated[-1], (HOST, {
            "host": HOST, "quality": "hd", "name": "Atelier"}))
        # On the device page: sent once; the bridge already has it at the next update.
        devices = dr.async_get(self.hass)
        device = devices.async_get_device_by_identifier((DOMAIN, cam.id), cam.entry.entry_id)
        devices.async_update_device(device.id, name_by_user="Porte")
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(self.bridge.cameras[HOST]["name"], "Porte")
        updates = len(self.bridge.updated)
        await self.refresh()
        devices.async_update_device(device.id, sw_version="2")
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(len(self.bridge.updated), updates)
        self.assertEqual(devices.async_get(device.id).name_by_user, "Porte")

    async def test_a_name_the_bridge_already_has_is_not_sent_back(self):
        cam = await self.create_entry(name="Garage")
        devices = dr.async_get(self.hass)
        device = devices.async_get_device_by_identifier((DOMAIN, cam.id), cam.entry.entry_id)
        updates = len(self.bridge.updated)
        # Named on its device page as the bridge names it: nothing to tell the bridge.
        devices.async_update_device(device.id, name_by_user="Garage")
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(devices.async_get(device.id).name_by_user, "Garage")
        self.assertEqual(len(self.bridge.updated), updates)

    async def test_a_rename_the_bridge_refuses_is_only_logged(self):
        cam = await self.create_entry(name="Garage")
        devices = dr.async_get(self.hass)
        device = devices.async_get_device_by_identifier((DOMAIN, cam.id), cam.entry.entry_id)
        self.bridge.refuse[("PATCH", f"/api/v1/cameras/{HOST}")] = (500, "cameras file not writable")
        with self.assertLogs("custom_components.netvue_bridge", "WARNING") as logs:
            devices.async_update_device(device.id, name_by_user="Porte")
            await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertIn("Unable to rename camera Garage in the bridge: "
                      "Bridge returned HTTP 500: cameras file not writable", logs.output[0])
        # Home Assistant keeps its name, the bridge its own, and the camera works on.
        self.assertEqual(devices.async_get(device.id).name_by_user, "Porte")
        self.assertEqual(self.bridge.cameras[HOST]["name"], "Garage")
        self.assertEqual(cam.entry.state, ConfigEntryState.LOADED)
        self.assertEqual(self.state(cam, "sensor", "diagnostic").state, "live")

    async def test_reconfigure_keeps_the_name_given_on_the_device_page(self):
        cam = await self.create_entry(name="Garage")
        devices = dr.async_get(self.hass)
        device = devices.async_get_device_by_identifier((DOMAIN, cam.id), cam.entry.entry_id)
        devices.async_update_device(device.id, name_by_user="Porte")
        await self.hass.async_block_till_done(wait_background_tasks=True)
        manager = self.hass.config_entries.subentries
        result = await manager.async_init((cam.entry.entry_id, "camera"),
                                          context={"source": "reconfigure", "subentry_id": cam.id})
        name = next(field for field in _fields(result) if field["name"] == "name")
        self.assertEqual(name["description"]["suggested_value"], "Porte")
        # Only the quality changes.
        await manager.async_configure(result["flow_id"], {"name": "Porte", "local": {"host": HOST,
                                                          "quality": "sd"}})
        await self.hass.async_block_till_done(wait_background_tasks=True)
        await self.refresh()
        device = devices.async_get(device.id)
        self.assertEqual((self.bridge.cameras[HOST]["name"], device.name_by_user or device.name),
                         ("Porte", "Porte"))

    async def test_cameras_of_0_23_keep_their_ids_and_give_their_names_to_the_bridge(self):
        """0.23 kept the cameras in Home Assistant: unnamed in the bridge, known by
        their address, the entry following no bridge yet."""
        garage = await self.create_entry(name="garage")
        jardin = await self.create_entry(host=OTHER_HOST, name="jardin")
        entree = await self.create_entry(host="192.168.10.4", name="entrée")
        devices = dr.async_get(self.hass)
        device = devices.async_get_device_by_identifier((DOMAIN, jardin.id), jardin.entry.entry_id)
        devices.async_update_device(device.id, name_by_user="Jardin")
        await self.hass.async_block_till_done(wait_background_tasks=True)
        entry = self.bridge_entry
        await self.hass.config_entries.async_unload(entry.entry_id)
        manager = self.hass.config_entries
        manager.async_update_entry(entry, data={
            key: value for key, value in entry.data.items() if key != "bridge_id"})
        for record in self.bridge.cameras.values():
            record.pop("name")
        streams = {host: record["stream_name"] for host, record in self.bridge.cameras.items()}
        before = {entity.entity_id: entity.unique_id for entity in
                  er.async_entries_for_config_entry(er.async_get(self.hass), entry.entry_id)}
        self.bridge.requests.clear()
        await manager.async_setup(entry.entry_id)
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(entry.state, ConfigEntryState.LOADED)
        # The title, or the name given on the device page, becomes the bridge's name.
        self.assertEqual({host: camera["name"] for host, camera in self.bridge.cameras.items()},
                         {HOST: "garage", OTHER_HOST: "Jardin", "192.168.10.4": "entrée"})
        self.assertEqual({host: camera["stream_name"] for host, camera in self.bridge.cameras.items()},
                         streams)
        self.assertEqual(entry.data["bridge_id"], "bridge-1")
        self.assertEqual(sorted(entry.subentries), sorted([garage.id, jardin.id, entree.id]))
        self.assertEqual({entity.entity_id: entity.unique_id for entity in
                          er.async_entries_for_config_entry(er.async_get(self.hass), entry.entry_id)},
                         before)
        self.assertEqual(self.changes(), [("PATCH", f"/api/v1/cameras/{host}") for host in streams])
        # Nothing more to do at the next updates.
        self.bridge.requests.clear()
        await self.refresh()
        await self.refresh()
        self.assertEqual(self.changes(), [])

    async def test_a_bridge_that_lost_its_cameras_gets_them_back_and_removes_nothing(self):
        cam = await self.create_entry(name="Garage")
        other = await self.create_entry(host=OTHER_HOST, name="Jardin")
        # Its volume lost: no camera, a new identity.
        self.bridge.cameras.clear()
        self.bridge.instance_id = "bridge-new"
        # The address of Jardin is now another camera's, added in the page.
        self.bridge.add(OTHER_HOST, "web_camera", name="Portail")
        with self.assertLogs("custom_components.netvue_bridge", "WARNING"):
            await self.refresh()
        self.assertEqual((self.bridge.cameras[HOST]["stream_name"], self.bridge.cameras[HOST]["name"]),
                         (STREAM_NAME, "Garage"))
        self.assertIn(other.id, cam.entry.subentries)
        self.assertNotEqual(cam.entry.data["bridge_id"], "bridge-new")
        # Until the bridge has them all, nothing is removed.
        await self.refresh()
        self.assertIn(other.id, cam.entry.subentries)
        del self.bridge.cameras[OTHER_HOST]
        await self.refresh()
        self.assertEqual(cam.entry.data["bridge_id"], "bridge-new")
        self.assertEqual(self.bridge.cameras[OTHER_HOST]["name"], "Jardin")

    async def test_an_outdated_bridge_is_followed_only_once_updated(self):
        cam = await self.create_entry(name="Garage")
        self.bridge.version = {"version": "0.23.0", "revision": BRIDGE_REVISION - 1}
        del self.bridge.cameras[HOST]
        self.bridge.add(OTHER_HOST, "web_camera")
        self.bridge.requests.clear()
        await self.refresh()
        self.assertEqual(list(cam.entry.subentries), [cam.id])
        self.assertEqual(self.changes(), [])
        self.assertIsNotNone(ir.async_get(self.hass).async_get_issue(
            DOMAIN, f"bridge_outdated_{cam.entry.entry_id}"))


class DefaultEntitiesTests(HassTestCase):
    async def test_secondary_diagnostics_are_disabled_on_new_installs_only(self):
        registry = er.async_get(self.hass)
        cam = await self.create_entry()
        disabled = {e.unique_id.removeprefix(cam.id) for e in er.async_entries_for_config_entry(
            registry, cam.entry.entry_id) if e.disabled_by is er.RegistryEntryDisabler.INTEGRATION}
        self.assertEqual(disabled, {"_bitrate", "_resolution"})
        self.assertIsNotNone(self.state(cam, "sensor", "frame_rate"))  # still on
        self.assertEqual(self.state(cam, "sensor", "diagnostic").state, "live")

    async def test_an_upgrade_keeps_the_sensors_the_user_had(self):
        # As created by 0.21, when the bitrate sensor was on by default.
        with patch.object(sensor.NetvueBitrateSensor, "_attr_entity_registry_enabled_default", True):
            cam = await self.create_entry()
        self.assertTrue(await self.hass.config_entries.async_reload(cam.entry.entry_id))
        await self.hass.async_block_till_done()
        entry = er.async_get(self.hass).async_get(self.entity_id(cam, "sensor", "bitrate"))
        self.assertIsNone(entry.disabled_by)
        self.assertEqual(entry.entity_category, EntityCategory.DIAGNOSTIC)
        self.assertIsNotNone(self.state(cam, "sensor", "bitrate"))


class EntityTests(HassTestCase):
    async def test_entities_device_and_initial_states(self):
        cam = await self.create_entry(name="Salon")
        entities = er.async_entries_for_config_entry(er.async_get(self.hass), cam.entry.entry_id)
        self.assertEqual(sorted((e.domain, e.unique_id.removeprefix(cam.id)) for e in entities
                                if e.config_subentry_id == cam.id), ENTITY_SUFFIXES)
        # The other one is the bridge's.
        self.assertEqual([e.config_subentry_id for e in entities if e.config_subentry_id != cam.id],
                         [None])
        devices = {d.config_subentry_id: d for d in dr.async_entries_for_config_entry(
            dr.async_get(self.hass), cam.entry.entry_id)}
        self.assertEqual(devices.keys(), {cam.id, None})
        self.assertEqual((devices[cam.id].name, devices[cam.id].manufacturer), ("Salon", "Netvue"))
        self.assertEqual(devices[cam.id].via_device_id, devices[None].id)
        self.assertEqual(self.state(cam, "binary_sensor", "unavailable").state, "off")
        self.assertEqual(self.state(cam, "sensor", "diagnostic").state, "live")
        # Restarting a supervised session stops it first, to reconnect from scratch.
        await self.hass.services.async_call("button", "press", {
            "entity_id": self.entity_id(cam, "button", "restart")}, blocking=True)
        self.assertIn(("POST", f"/api/v1/cameras/{HOST}/stop"), self.bridge.requests)
        self.assertEqual(self.bridge.cameras[HOST]["state"], "reconnecting")
        entity = camera.get_camera_from_entity_id(self.hass, self.entity_id(cam, "camera"))
        self.assertEqual(await entity.stream_source(), f"rtsp://127.0.0.1:8554/{STREAM_NAME}")
        self.assertEqual(entity.stream_options["rtsp_transport"], "tcp")

    async def test_bridge_device_version_and_connectivity(self):
        cam = await self.create_entry()
        entry_id = cam.entry.entry_id
        devices = dr.async_get(self.hass)
        bridge = devices.async_get_device_by_identifier((DOMAIN, f"{entry_id}_bridge"), entry_id)
        self.assertEqual((bridge.name, bridge.sw_version, bridge.config_subentry_id),
                         ("Netvue Bridge", "dev", None))
        self.assertEqual(self.device_of(cam).via_device_id, bridge.id)
        entity_id = er.async_get(self.hass).async_get_entity_id(
            "binary_sensor", DOMAIN, f"{entry_id}_bridge_connectivity")
        entity = er.async_get(self.hass).async_get(entity_id)
        self.assertEqual((entity.device_id, entity.entity_category, entity.original_device_class),
                         (bridge.id, "diagnostic", "connectivity"))
        state = self.hass.states.get(entity_id)
        self.assertEqual((state.state, state.name), ("on", "Netvue Bridge Connectivity"))

        self.bridge.version = {"version": "0123abc", "revision": BRIDGE_REVISION}
        await self.refresh()
        self.assertEqual(devices.async_get(bridge.id).sw_version, "0123abc")
        await self.bridge.stop()
        await self.refresh()
        self.assertEqual(self.hass.states.get(entity_id).state, "off")
        # The last version known is kept.
        self.assertEqual(devices.async_get(bridge.id).sw_version, "0123abc")
        await self.bridge.start()
        await self.refresh()
        self.assertEqual(self.hass.states.get(entity_id).state, "on")

    def device_of(self, cam: Camera):
        return dr.async_get(self.hass).async_get_device_by_identifier(
            (DOMAIN, cam.id), cam.entry.entry_id)

    async def test_the_diagnosis_is_written_only_when_it_changes(self):
        cam = await self.create_entry()
        health = {"last_frame_at": "2026-12-09T10:00:00Z",
                  "reconnection_count": 1, "downtime_seconds": 2.5}
        self.bridge.cameras[HOST]["health"] = health
        await self.refresh()
        written = self.state(cam, "sensor", "diagnostic")
        self.assertEqual(written.attributes["reconnection_count"], 1)
        # A new frame and more downtime at the next poll: nothing to write.
        health.update(last_frame_at="2026-12-09T10:00:30Z", downtime_seconds=3.5)
        await self.refresh()
        self.assertEqual(self.state(cam, "sensor", "diagnostic").last_updated,
                         written.last_updated)
        health.update(reconnection_count=2)
        await self.refresh()
        self.assertEqual(
            self.state(cam, "sensor", "diagnostic").attributes["reconnection_count"], 2)

    async def test_camera_image_and_badge(self):
        cam = await self.create_entry()
        entity_id = self.entity_id(cam, "camera")
        source = _jpeg()
        with patch("custom_components.netvue_bridge.camera.async_get_stream_image",
                   new=AsyncMock(return_value=source)) as get_image:
            full = await camera.async_get_image(self.hass, entity_id)
            badge = await camera.async_get_image(self.hass, entity_id, width=80, height=80)
        self.assertEqual(full.content, source)
        with Image.open(BytesIO(badge.content)) as image:
            self.assertEqual(image.size, (80, 80))
        self.assertEqual(get_image.await_count, 2)

    async def test_thumbnails_come_from_the_sub_stream(self):
        cam = await self.create_entry()
        self.bridge.cameras[HOST]["sub_stream"] = {"state": "live"}
        await self.refresh()
        entity_id = self.entity_id(cam, "camera")
        with (
            # Home Assistant's FFmpeg, as set up for the integration.
            patch("homeassistant.components.ffmpeg.ImageFrame.get_image",
                  new=AsyncMock(return_value=_jpeg((640, 360)))) as sub_stream,
            patch("custom_components.netvue_bridge.camera.async_get_stream_image",
                  new=AsyncMock(return_value=_jpeg((1920, 1080)))) as main_stream,
        ):
            await camera.async_get_image(self.hass, entity_id, width=320, height=180)
            await camera.async_get_image(self.hass, entity_id)
        sub_stream.assert_awaited_once_with(
            f"-rtsp_transport tcp -i rtsp://127.0.0.1:8554/{STREAM_NAME}_sd",
            output_format="mjpeg", extra_cmd=None)
        main_stream.assert_awaited_once()

    async def test_a_thumbnail_falls_back_to_the_main_stream(self):
        cam = await self.create_entry()
        self.bridge.cameras[HOST]["sub_stream"] = {"state": "live"}
        await self.refresh()
        entity_id = self.entity_id(cam, "camera")
        with (
            # The sub-stream dropped since the last poll: FFmpeg gives no image.
            patch("homeassistant.components.ffmpeg.ImageFrame.get_image",
                  new=AsyncMock(return_value=b"")),
            patch("custom_components.netvue_bridge.camera.async_get_stream_image",
                  new=AsyncMock(return_value=_jpeg((1920, 1080)))) as main_stream,
        ):
            badge = await camera.async_get_image(self.hass, entity_id, width=80, height=80)
        main_stream.assert_awaited_once()
        with Image.open(BytesIO(badge.content)) as image:
            self.assertEqual(image.size, (80, 80))

    async def test_camera_image_unavailable_raises_instead_of_fake_image(self):
        cam = await self.create_entry()
        entity_id = self.entity_id(cam, "camera")
        with patch("custom_components.netvue_bridge.camera.async_get_stream_image",
                   new=AsyncMock(return_value=None)):
            with self.assertRaises(HomeAssistantError):
                await camera.async_get_image(self.hass, entity_id)
        self.rtsp_available = False
        await self.refresh()
        with self.assertRaises(HomeAssistantError):
            await camera.async_get_image(self.hass, entity_id)

    async def test_rtsp_loss_marks_camera_unavailable_and_recovers(self):
        cam = await self.create_entry()
        self.rtsp_available = False
        await self.refresh()
        self.assertEqual(self.state(cam, "camera").state, "unavailable")
        self.assertEqual(self.state(cam, "binary_sensor", "unavailable").state, "on")
        self.assertEqual((self.state(cam, "sensor", "diagnostic").state, self.state(cam, "sensor", "cause").state),
                         ("no_video", "stream_unavailable"))
        self.rtsp_available = True
        await self.refresh()
        self.assertNotEqual(self.state(cam, "camera").state, "unavailable")
        self.assertEqual((self.state(cam, "sensor", "diagnostic").state, self.state(cam, "sensor", "cause").state),
                         ("live", "none"))

    async def test_a_lost_sub_stream_reports_the_sd_stream_unavailable(self):
        self.bridge.sub_stream = False
        cam = await self.create_entry()
        registry = er.async_get(self.hass)
        # Without a sub-stream (NETVUE_SUB_STREAM=0, relay camera): no sensor for it,
        # and the one an earlier version created goes once the camera is live.
        self.assertIsNone(registry.async_get_entity_id("binary_sensor", DOMAIN, f"{cam.id}_detection"))
        camera = self.bridge.cameras["192.168.10.2"]
        camera["state"] = "stopped"
        await self.refresh()
        registry.async_get_or_create("binary_sensor", DOMAIN, f"{cam.id}_detection", config_entry=cam.entry,
                                     config_subentry_id=cam.id)
        await self.refresh()
        self.assertIsNotNone(registry.async_get_entity_id("binary_sensor", DOMAIN, f"{cam.id}_detection"))
        camera["state"] = "live"
        await self.refresh()
        self.assertIsNone(registry.async_get_entity_id("binary_sensor", DOMAIN, f"{cam.id}_detection"))
        # The sensor comes with the sub-stream, without a reload.
        for sub_stream, expected in (("live", "off"), ("unavailable", "on"),
                                     ("reconnecting", "off")):
            camera["sub_stream"] = {"state": sub_stream}
            await self.refresh()
            self.assertEqual(self.state(cam, "binary_sensor", "detection").state, expected, sub_stream)
        detection = self.entity_id(cam, "binary_sensor", "detection")
        # The main stream and its camera are unaffected.
        camera["sub_stream"] = {"state": "unavailable", "error": "Camera refused the session"}
        await self.refresh()
        self.assertEqual(self.state(cam, "binary_sensor", "unavailable").state, "off")
        # While the camera reconnects, so does its sub-stream: no alert yet.
        camera["state"] = "reconnecting"
        await self.refresh()
        self.assertEqual(self.hass.states.get(detection).state, "off")

    async def test_problem_sensors_are_those_of_the_camera_streams(self):
        cam = await self.create_entry()
        registry = er.async_get(self.hass)

        def names() -> dict[str, str]:
            return {entry.unique_id.removeprefix(f"{cam.id}_"): self.hass.states.get(entry.entity_id).name
                    for entry in er.async_entries_for_config_entry(registry, cam.entry.entry_id)
                    if entry.domain == "binary_sensor" and entry.config_subentry_id == cam.id}

        self.assertEqual(names(), {"unavailable": "Test HD stream unavailable",
                                   "detection": "Test SD stream unavailable"})
        main = self.entity_id(cam, "binary_sensor", "unavailable")
        # Left by 1.13: the Session sensor, dropped since.
        registry.async_get_or_create("sensor", DOMAIN, f"{cam.id}_session", config_entry=cam.entry,
                                     config_subentry_id=cam.id)
        # In SD one session serves both streams: one sensor, under its entity id.
        camera = self.bridge.cameras[HOST]
        camera["quality"] = "sd"
        del camera["sub_stream"]
        await self.refresh()
        self.assertEqual(names(), {"unavailable": "Test SD stream unavailable"})
        self.assertEqual(self.entity_id(cam, "binary_sensor", "unavailable"), main)
        self.assertIsNone(registry.async_get_entity_id("sensor", DOMAIN, f"{cam.id}_session"))
        # Back in HD: the sub-stream and its sensor come back.
        camera.update(quality="hd", sub_stream={"state": "live"})
        await self.refresh()
        self.assertEqual(names(), {"unavailable": "Test HD stream unavailable",
                                   "detection": "Test SD stream unavailable"})

    async def test_bridge_outage_is_logged_once_and_does_not_hide_a_live_stream(self):
        cam = await self.create_entry()
        await self.bridge.stop()
        with self.assertLogs("custom_components.netvue_bridge", "WARNING") as logs:
            await self.refresh()
            await self.refresh()
        self.assertEqual(len(logs.output), 1)
        self.assertIn("Netvue bridge unavailable", logs.output[0])
        self.assertEqual(cam.entry.state, ConfigEntryState.LOADED)
        self.assertEqual(self.state(cam, "button", "restart").state, "unavailable")
        self.assertEqual(self.state(cam, "sensor", "diagnostic").state, "unavailable")
        self.assertEqual(self.state(cam, "binary_sensor", "unavailable").state, "off")
        self.assertNotEqual(self.state(cam, "camera").state, "unavailable")
        await self.bridge.start()
        await self.refresh()
        self.assertEqual(self.state(cam, "sensor", "diagnostic").state, "live")

    async def test_failed_session_is_diagnosed_not_restarted_and_button_restarts_it(self):
        cam = await self.create_entry()
        self.bridge.cameras[HOST].update(
            state="unavailable", error="Camera authentication rejected [authentication]",
            cause="authentication_failed")
        await self.refresh()
        diagnostic = self.state(cam, "sensor", "diagnostic")
        self.assertEqual(diagnostic.state, "no_video")
        self.assertNotIn("cause", diagnostic.attributes)
        self.assertEqual(self.state(cam, "sensor", "cause").state, "authentication_failed")
        self.assertEqual(diagnostic.attributes["details"],
                         "Camera authentication rejected [authentication]")
        self.assertEqual(self.state(cam, "binary_sensor", "unavailable").state, "on")
        self.assertNotIn(("POST", f"/api/v1/cameras/{HOST}/start"), self.bridge.requests)
        button = self.entity_id(cam, "button", "restart")
        self.assertNotEqual(self.hass.states.get(button).state, "unavailable")

        self.bridge.status_override = 503
        with self.assertRaises(HomeAssistantError) as raised:
            await self.hass.services.async_call(
                "button", "press", {"entity_id": button}, blocking=True)
        self.assertEqual(raised.exception.translation_key, "restart_failed")
        self.assertIn("HTTP 503", raised.exception.translation_placeholders["error"])
        self.bridge.status_override = None
        await self.hass.services.async_call(
            "button", "press", {"entity_id": button}, blocking=True)
        await self.hass.async_block_till_done()
        self.assertEqual(self.state(cam, "sensor", "diagnostic").state, "reconnecting")
        # The refused press stopped at its stop; the other stopped, then started.
        self.assertEqual(self.bridge.requests.count(
            ("POST", f"/api/v1/cameras/{HOST}/start")), 1)
        posts = [request for request in self.bridge.requests if request[0] == "POST"]
        self.assertEqual(posts[-2:], [
            ("POST", f"/api/v1/cameras/{HOST}/stop"), ("POST", f"/api/v1/cameras/{HOST}/start")])

    async def test_restart_button_follows_session_state(self):
        cam = await self.create_entry()
        self.assertEqual(self.state(cam, "button", "restart").state, "unknown")
        self.bridge.cameras[HOST]["state"] = "asleep"
        await self.refresh()
        self.assertEqual(self.state(cam, "button", "restart").state, "unavailable")
        self.bridge.cameras[HOST]["state"] = "stopped"
        await self.refresh()
        self.assertEqual(self.state(cam, "sensor", "diagnostic").state, "stopped")
        self.assertEqual(self.state(cam, "binary_sensor", "unavailable").state, "off")
        self.assertEqual(self.state(cam, "button", "restart").state, "unknown")

    async def test_diagnostics_hide_secrets_and_addresses(self):
        cam = await self.create_entry(name="Salon")
        self.bridge.cameras[HOST]["metadata"] = {"serial_number": "test-serial",
                                                 "wifi_ssid": "test-ssid"}
        await self.refresh()
        diagnostics = await async_get_config_entry_diagnostics(self.hass, cam.entry)
        text = json.dumps(diagnostics)
        for secret in (HOST, "test-serial", "test-ssid"):
            self.assertNotIn(secret, text)
        self.assertEqual(diagnostics["bridge_version"], "dev")
        self.assertEqual(diagnostics["cameras"][cam.id]["title"], "Salon")
        self.assertEqual(diagnostics["cameras"][cam.id]["session"]["state"], "live")


class LifecycleTests(HassTestCase):
    async def test_harness_never_opens_ha_listeners(self):
        await self.create_entry()
        self.assertIsNone(self.hass.http._server)
        self.assertNotIn("zeroconf", self.hass.config.components)

    async def test_setup_retries_when_bridge_is_down_then_loads_on_reload(self):
        cam = await self.create_entry()
        await self.bridge.stop()
        await self.hass.config_entries.async_reload(cam.entry.entry_id)
        await self.hass.async_block_till_done()
        self.assertEqual(cam.entry.state, ConfigEntryState.SETUP_RETRY)
        diagnostics = await async_get_config_entry_diagnostics(self.hass, cam.entry)
        self.assertFalse(diagnostics["loaded"])
        self.assertEqual(diagnostics["cameras"], {cam.id: {"title": "Test", "host": "**REDACTED**"}})
        await self.bridge.start()
        await self.hass.config_entries.async_reload(cam.entry.entry_id)
        await self.hass.async_block_till_done()
        self.assertEqual(cam.entry.state, ConfigEntryState.LOADED)
        self.assertEqual(self.state(cam, "sensor", "diagnostic").state, "live")

    async def test_a_platform_that_fails_to_unload_fails_the_unload(self):
        cam = await self.create_entry()
        with patch.object(self.hass.config_entries, "async_unload_platforms",
                          AsyncMock(return_value=False)):
            self.assertFalse(await self.hass.config_entries.async_unload(cam.entry.entry_id))
        self.assertEqual(cam.entry.state, ConfigEntryState.FAILED_UNLOAD)

    async def test_reload_and_unload_keep_the_bridge_sessions(self):
        cam = await self.create_entry()
        before = self.entity_id(cam, "camera")
        self.bridge.requests.clear()
        await self.hass.config_entries.async_reload(cam.entry.entry_id)
        await self.hass.async_block_till_done()
        self.assertEqual(cam.entry.state, ConfigEntryState.LOADED)
        self.assertEqual(self.entity_id(cam, "camera"), before)
        # The camera's and the bridge connectivity.
        self.assertEqual(len(er.async_entries_for_config_entry(
            er.async_get(self.hass), cam.entry.entry_id)), 10)
        self.assertFalse([r for r in self.bridge.requests if "/cameras" in r[1]])
        self.assertTrue(await self.hass.config_entries.async_unload(cam.entry.entry_id))
        self.assertEqual(list(self.bridge.cameras), [HOST])

    async def test_removing_the_integration_leaves_the_bridge_its_cameras(self):
        cam = await self.create_entry()
        await self.create_entry(host=OTHER_HOST, name="Other")
        entry_id = cam.entry.entry_id
        await self.hass.config_entries.async_remove(entry_id)
        await self.hass.async_block_till_done()
        self.assertEqual(sorted(self.bridge.cameras), [HOST, OTHER_HOST])
        self.assertEqual(er.async_entries_for_config_entry(er.async_get(self.hass), entry_id), [])
        self.assertEqual(dr.async_entries_for_config_entry(dr.async_get(self.hass), entry_id), [])
        self.assertEqual(self.hass.states.async_entity_ids("camera"), [])

    async def test_bridge_restart_gets_the_cameras_back(self):
        await self.create_entry()
        await self.create_entry(host=OTHER_HOST)
        # The bridge restarts its cameras, from its cameras file; without the file
        # (NETVUE_CAMERAS_FILE unset), with a new identity, Home Assistant adds them
        # again.
        for cameras_file in (True, False):
            with self.subTest(cameras_file=cameras_file):
                self.bridge.restart()
                if not cameras_file:
                    self.bridge.cameras.clear()
                    self.bridge.instance_id = "bridge-restarted"
                with self.assertNoLogs("custom_components.netvue_bridge", "WARNING"):
                    await self.refresh()
                self.assertEqual(sorted(self.bridge.cameras), [HOST, OTHER_HOST])

    async def test_a_poll_between_a_camera_removal_and_the_reload(self):
        await self.create_entry()
        other = await self.create_entry(host=OTHER_HOST, name="Other")
        coordinator = self.bridge_entry.runtime_data
        # The reload the removal schedules has not run yet.
        with patch.object(self.hass.config_entries, "async_schedule_reload") as reload:
            self.hass.config_entries.async_remove_subentry(other.entry, other.id)
            await self.hass.async_block_till_done()
        reload.assert_called_once_with(other.entry.entry_id)
        await coordinator.async_refresh()
        self.assertTrue(coordinator.last_update_success)
        await self.hass.config_entries.async_reload(other.entry.entry_id)
        await self.hass.async_block_till_done()
        self.assertEqual(list(self.bridge.cameras), [HOST])

    async def test_a_camera_removed_from_the_bridge_while_home_assistant_was_stopped(self):
        cam = await self.create_entry(name="Garage")
        other = await self.create_entry(host=OTHER_HOST, name="Jardin")
        entry = cam.entry
        await self.hass.config_entries.async_unload(entry.entry_id)
        del self.bridge.cameras[OTHER_HOST]
        await self.hass.config_entries.async_setup(entry.entry_id)
        # And the reload the removal schedules.
        await self.hass.async_block_till_done(wait_background_tasks=True)
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(entry.state, ConfigEntryState.LOADED)
        self.assertEqual(list(entry.subentries), [cam.id])
        self.assertIsNone(er.async_get(self.hass).async_get_entity_id(
            "camera", DOMAIN, other.id))
        # The entities follow the polls.
        self.rtsp_available = False
        await self.refresh()
        self.assertEqual(self.state(cam, "binary_sensor", "unavailable").state, "on")

    async def test_an_outdated_bridge_raises_a_repair_until_it_is_updated(self):
        cam = await self.create_entry()
        issues = ir.async_get(self.hass)
        self.assertIsNone(issues.async_get_issue(DOMAIN, f"bridge_outdated_{cam.entry.entry_id}"))
        for version in ({}, {"version": "0.17.0", "revision": BRIDGE_REVISION - 1}):
            with self.subTest(version=version):
                self.bridge.version = version
                await self.refresh()
                issue = issues.async_get_issue(DOMAIN, f"bridge_outdated_{cam.entry.entry_id}")
                self.assertEqual((issue.translation_key, issue.config_entry_id, issue.severity,
                                  issue.translation_placeholders),
                                 ("bridge_outdated", cam.entry.entry_id, ir.IssueSeverity.WARNING,
                                  {"bridge": "Netvue Bridge"}))
                self.assertTrue(all((await _translated(
                    self.hass, "issues", "bridge_outdated.description")).values()))
        diagnostics = await async_get_config_entry_diagnostics(self.hass, cam.entry)
        self.assertEqual(diagnostics["bridge_version"], "0.17.0")
        # Unreachable: the bridge's version is unknown, the repair stays.
        await self.bridge.stop()
        await self.refresh()
        self.assertIsNotNone(issues.async_get_issue(DOMAIN, f"bridge_outdated_{cam.entry.entry_id}"))
        await self.bridge.start()
        # A newer bridge suits too.
        self.bridge.version = {"version": "0.18.0", "revision": BRIDGE_REVISION + 1}
        await self.refresh()
        self.assertIsNone(issues.async_get_issue(DOMAIN, f"bridge_outdated_{cam.entry.entry_id}"))

    async def test_bridge_answer_inconsistent_with_the_camera_is_reported(self):
        cam = await self.create_entry()
        self.bridge.cameras[HOST]["rtsp_url"] = "rtsp://127.0.0.1:8554/other_name"
        await self.refresh()
        # No state to give; why is in the diagnostics.
        self.assertEqual(self.state(cam, "sensor", "diagnostic").state, "unavailable")
        diagnostics = await async_get_config_entry_diagnostics(self.hass, cam.entry)
        self.assertIn("inconsistent", diagnostics["cameras"][cam.id]["bridge_error"])


class AddressChangeTests(HassTestCase):
    """A camera is known by its serial number, and followed when its address changes."""

    NEW_HOST = "192.168.10.9"
    UNREACHABLE = {"state": "unavailable", "cause": "connection_failed",
                   "health": {"last_frame_at": None, "reconnection_count": 3, "downtime_seconds": 40,
                              "last_error": "Connection error"}}

    def seen(self, host: str, serial: str) -> None:
        self.bridge.cameras[host]["metadata"] = {"serial_number": serial}

    def searches(self) -> int:
        return self.bridge.requests.count(("POST", "/api/v1/discovery"))

    async def test_a_serial_number_learnt_later_does_not_rename_the_stream(self):
        cam = await self.create_entry(name="Garage")
        self.seen(HOST, "SN-GARAGE")
        await self.refresh()
        data = cam.entry.subentries[cam.id].data
        self.assertEqual((data["serial_number"], data["stream_name"]), ("SN-GARAGE", STREAM_NAME))
        self.assertEqual(self.bridge.cameras[HOST]["stream_name"], STREAM_NAME)

    async def test_a_camera_that_got_a_new_address_is_followed_there(self):
        cam = await self.create_entry(name="Garage")
        self.seen(HOST, "SN-GARAGE")
        await self.refresh()
        self.assertEqual(cam.entry.subentries[cam.id].data["serial_number"], "SN-GARAGE")
        entity_id = self.entity_id(cam, "camera")
        # Its old address no longer answers; the LAN search finds it at another one.
        self.bridge.cameras[HOST].update(self.UNREACHABLE)
        self.bridge.discovered = [
            {"host": OTHER_HOST, "metadata": {"serial_number": "SN-OTHER"}},
            {"host": self.NEW_HOST, "metadata": {"serial_number": "SN-GARAGE"}},
        ]
        await self.refresh()
        subentry = cam.entry.subentries[cam.id]
        self.assertEqual((subentry.data["host"], subentry.data["serial_number"]),
                         (self.NEW_HOST, "SN-GARAGE"))
        # Moved in place: its stream stays.
        self.assertEqual(self.bridge.updated[-1], (HOST, {"host": self.NEW_HOST}))
        # Same stream (recorders keep reading it) and same entities.
        self.assertEqual(list(self.bridge.cameras), [self.NEW_HOST])
        self.assertEqual(self.bridge.cameras[self.NEW_HOST]["stream_name"], STREAM_NAME)
        self.assertEqual(subentry.data["stream_name"], STREAM_NAME)
        self.assertEqual(self.entity_id(cam, "camera"), entity_id)

    async def test_a_camera_not_found_is_searched_for_again_later(self):
        cam = await self.create_entry(name="Garage")
        self.seen(HOST, "SN-GARAGE")
        await self.refresh()
        self.bridge.requests.clear()
        self.bridge.cameras[HOST].update(self.UNREACHABLE)
        await self.refresh()
        await self.refresh()
        self.assertEqual(self.searches(), 1)
        self.assertEqual(cam.entry.subentries[cam.id].data["host"], HOST)
        # Found later at the address of a camera that stays: not taken.
        with patch("custom_components.netvue_bridge.coordinator.SEARCH_INTERVAL", 0):
            other = await self.create_entry(host=OTHER_HOST, name="Jardin")
            self.seen(OTHER_HOST, "SN-JARDIN")
            await self.refresh()
            self.bridge.requests.clear()
            self.bridge.discovered = [
                {"host": OTHER_HOST, "metadata": {"serial_number": "SN-GARAGE"}}]
            await self.refresh()
        self.assertEqual(self.searches(), 1)
        self.assertEqual(cam.entry.subentries[cam.id].data["host"], HOST)
        self.assertEqual(other.entry.subentries[other.id].data["host"], OTHER_HOST)

    async def test_a_failed_search_or_a_refused_move_leaves_the_camera_at_its_address(self):
        cam = await self.create_entry(name="Garage")
        self.seen(HOST, "SN-GARAGE")
        await self.refresh()
        self.bridge.cameras[HOST].update(self.UNREACHABLE)
        self.bridge.discovered = [{"host": self.NEW_HOST, "metadata": {"serial_number": "SN-GARAGE"}}]
        coordinator = cam.entry.runtime_data

        def unmoved() -> None:
            self.assertEqual(cam.entry.subentries[cam.id].data["host"], HOST)
            self.assertEqual(list(self.bridge.cameras), [HOST])
            # The cameras are still read: only following this one failed.
            self.assertTrue(coordinator.last_update_success)

        with patch("custom_components.netvue_bridge.coordinator.SEARCH_INTERVAL", 0):
            # The bridge cannot search the LAN: tried again at a later update.
            self.bridge.refuse = {("POST", "/api/v1/discovery"): (500, "search failed")}
            with self.assertLogs(coordinator_module.__name__, "DEBUG") as logs:
                await self.refresh()
            self.assertIn("LAN search for cameras that moved failed: "
                          "Bridge returned HTTP 500: search failed", "\n".join(logs.output))
            self.assertEqual(self.bridge.updated, [])
            unmoved()
            # Found, but the bridge refuses the move for another reason than a taken address.
            self.bridge.refuse = {("PATCH", f"/api/v1/cameras/{HOST}"): (500, "cameras file not writable")}
            with self.assertLogs(coordinator_module.__name__, "WARNING") as logs:
                await self.refresh()
            self.assertIn("Unable to move camera Garage: "
                          "Bridge returned HTTP 500: cameras file not writable", logs.output[0])
            unmoved()
            # Once the bridge takes it, the camera is followed.
            self.bridge.refuse = {}
            await self.refresh()
        self.assertEqual(cam.entry.subentries[cam.id].data["host"], self.NEW_HOST)

    async def test_reconfigure_shows_a_section_for_each_way_the_camera_is_known(self):
        manager = self.hass.config_entries.subentries

        async def form(cam):
            return await manager.async_init((cam.entry.entry_id, "camera"),
                                            context={"source": "reconfigure", "subentry_id": cam.id})

        # A relay camera has no address: only the online section, with its quality.
        cam = await self.create_entry(name="Chalet")
        record = self.bridge.cameras.pop(HOST)
        self.bridge.cameras["relay-AB12"] = {**record, "host": "relay-AB12", "connection": "relay",
                                             "relay_quality": "sd"}
        await self.refresh()
        result = await form(cam)
        fields = _fields(result)
        self.assertEqual([field["name"] for field in fields], ["name", "online"])
        result = await manager.async_configure(
            result["flow_id"], {"name": "Chalet", "online": {"relay_quality": "hd"}})
        self.assertEqual(result["reason"], "reconfigure_successful")
        self.assertEqual(self.bridge.updated[-1], ("relay-AB12", {
            "host": "relay-AB12", "quality": "hd", "relay_quality": "hd", "name": "Chalet"}))
        # The two sections of the camera's online part read alike but for one
        # sentence: when the bridge goes through the cloud, said only next to
        # the local network's section.
        for language, sentence in (("en", "does not answer on the local network"),
                                   ("fr", "ne répond pas sur le réseau local")):
            texts = await async_get_translations(self.hass, language, "config_subentries", [DOMAIN])
            prefix = f"component.{DOMAIN}.config_subentries.camera.step.camera.sections"
            self.assertNotIn(sentence, texts[f"{prefix}.online.data_description.relay_quality"])
            self.assertIn(sentence, texts[f"{prefix}.online_too.data_description.relay_quality"])
            self.assertEqual(texts[f"{prefix}.online.name"], texts[f"{prefix}.online_too.name"])

    async def test_reconfigure_learns_the_serial_number_again(self):
        cam = await self.create_entry(name="Garage")
        self.seen(HOST, "SN-OLD")
        await self.refresh()
        # Pointed at another camera, while the first one stays on the LAN.
        flow = await self.hass.config_entries.subentries.async_init(
            (cam.entry.entry_id, "camera"),
            context={"source": "reconfigure", "subentry_id": cam.id})
        await self.hass.config_entries.subentries.async_configure(
            flow["flow_id"], {"name": "Garage", "local": {"host": self.NEW_HOST, "quality": "hd"}})
        await self.hass.async_block_till_done()
        self.seen(self.NEW_HOST, "SN-NEW")
        self.bridge.discovered = [{"host": HOST, "metadata": {"serial_number": "SN-OLD"}}]
        await self.refresh()
        await self.refresh()
        subentry = cam.entry.subentries[cam.id]
        self.assertEqual((subentry.data["host"], subentry.data["serial_number"]),
                         (self.NEW_HOST, "SN-NEW"))

    async def test_a_stopped_session_is_not_searched_for(self):
        await self.create_entry(name="Garage")
        self.bridge.requests.clear()
        self.seen(HOST, "SN-GARAGE")
        await self.refresh()
        self.bridge.cameras[HOST].update(state="stopped", health=self.UNREACHABLE)
        await self.refresh()
        self.assertEqual(self.searches(), 0)

    async def test_a_known_camera_at_a_new_address_is_not_offered_again(self):
        await self.create_entry(name="Garage")
        self.seen(HOST, "SN-GARAGE")
        await self.refresh()
        self.bridge.discovered = [
            {"host": self.NEW_HOST, "metadata": {"serial_number": "SN-GARAGE"}},
            {"host": OTHER_HOST, "metadata": {"serial_number": "SN-JARDIN"}},
        ]
        result = await self.camera_flow()
        host = next(field for field in _fields(result) if field["name"] == "host")
        self.assertEqual(host["selector"]["select"]["options"], [OTHER_HOST])

    async def test_cameras_that_swapped_addresses_are_followed(self):
        garage = await self.create_entry(name="Garage")
        jardin = await self.create_entry(host=OTHER_HOST, name="Jardin")
        self.bridge.requests.clear()
        self.seen(HOST, "SN-GARAGE")
        self.seen(OTHER_HOST, "SN-JARDIN")
        await self.refresh()
        self.assertEqual(self.searches(), 0)
        # After a router restart each answers at the other's address.
        self.seen(HOST, "SN-JARDIN")
        self.seen(OTHER_HOST, "SN-GARAGE")
        self.bridge.discovered = [
            {"host": HOST, "metadata": {"serial_number": "SN-JARDIN"}},
            {"host": OTHER_HOST, "metadata": {"serial_number": "SN-GARAGE"}},
        ]
        await self.refresh()
        self.assertEqual(garage.entry.subentries[garage.id].data["host"], OTHER_HOST)
        self.assertEqual(jardin.entry.subentries[jardin.id].data["host"], HOST)
        # The device keeps the serial number of its own camera.
        device = dr.async_get(self.hass).async_get_device_by_identifier(
            (DOMAIN, garage.id), garage.entry.entry_id)
        self.assertEqual(device.serial_number, "SN-GARAGE")
        # Each stream is freed before the other address takes it.
        self.assertEqual({host: camera["stream_name"] for host, camera in self.bridge.cameras.items()},
                         {OTHER_HOST: STREAM_NAME, HOST: "netvue_192_168_10_3"})

    async def test_a_swap_failing_midway_loses_no_camera(self):
        garage = await self.create_entry(name="Garage")
        jardin = await self.create_entry(host=OTHER_HOST, name="Jardin")
        self.seen(HOST, "SN-GARAGE")
        self.seen(OTHER_HOST, "SN-JARDIN")
        await self.refresh()
        self.seen(HOST, "SN-JARDIN")
        self.seen(OTHER_HOST, "SN-GARAGE")
        self.bridge.discovered = [
            {"host": HOST, "metadata": {"serial_number": "SN-JARDIN"}},
            {"host": OTHER_HOST, "metadata": {"serial_number": "SN-GARAGE"}},
        ]
        # Both freed, then the bridge fails to take the second back.
        add = coordinator_module.async_add_camera
        calls = []

        async def add_once(*args, **kwargs):
            calls.append(args)
            if len(calls) > 1:
                raise BridgeError("timeout")
            return await add(*args, **kwargs)

        with (patch.object(coordinator_module, "async_add_camera", side_effect=add_once),
              self.assertLogs("custom_components.netvue_bridge", "ERROR")):
            await self.refresh()
        self.assertEqual(len(self.bridge.cameras), 1)
        # The next updates give it back to the bridge, at its new address.
        await self.refresh()
        await self.refresh()
        entry = garage.entry
        self.assertEqual(sorted(subentry.title for subentry in entry.subentries.values()),
                         ["Garage", "Jardin"])
        self.assertEqual({host: camera["stream_name"] for host, camera in self.bridge.cameras.items()},
                         {OTHER_HOST: STREAM_NAME, HOST: "netvue_192_168_10_3"})
        self.assertEqual(entry.subentries[jardin.id].data["host"], HOST)
        self.assertEqual(entry.data["bridge_id"], "bridge-1")

    async def swap_with_a_reload(self, change) -> dict[str, str]:
        """Garage and Jardin swap addresses while `change`, in the same poll, makes the
        entry reload; the address of each camera then."""
        garage = await self.create_entry(name="Garage")
        await self.create_entry(host=OTHER_HOST, name="Jardin")
        await self.create_entry(host=THIRD_HOST, name="Entree")
        for host, serial in ((HOST, "SN-GARAGE"), (OTHER_HOST, "SN-JARDIN"),
                             (THIRD_HOST, "SN-ENTREE")):
            self.seen(host, serial)
        await self.refresh()
        self.seen(HOST, "SN-JARDIN")
        self.seen(OTHER_HOST, "SN-GARAGE")
        self.bridge.discovered = [{"host": HOST, "metadata": {"serial_number": "SN-JARDIN"}},
                                  {"host": OTHER_HOST, "metadata": {"serial_number": "SN-GARAGE"}}]
        change()
        # The reload cancels the poll at its worst: while the bridge frees an address.
        unload = integration.async_unload_entry

        async def unload_while_freeing(hass, entry):
            for _ in range(50):
                if any(method == "DELETE" for method, _ in self.bridge.requests):
                    break
                await asyncio.sleep(0.01)
            return await unload(hass, entry)

        self.bridge.requests.clear()
        self.bridge.latency = 0.05
        entry = garage.entry
        with patch.object(integration, "async_unload_entry", unload_while_freeing):
            # The poll as Home Assistant runs it: a task of the entry, which unloading cancels.
            entry.async_create_background_task(
                self.hass, entry.runtime_data._handle_refresh_interval(), "poll")
            await self.hass.async_block_till_done(wait_background_tasks=True)
            await asyncio.sleep(0.1)  # what the bridge still answers
            await self.hass.async_block_till_done(wait_background_tasks=True)
        self.bridge.latency = 0
        await self.refresh()
        return {subentry.title: subentry.data["host"] for subentry in entry.subentries.values()}

    async def test_a_swap_is_not_cut_off_by_the_reload_a_move_causes(self):
        def move():
            self.bridge.cameras[THIRD_HOST].update(self.UNREACHABLE)
            self.bridge.discovered.append(
                {"host": self.NEW_HOST, "metadata": {"serial_number": "SN-ENTREE"}})

        self.assertEqual(await self.swap_with_a_reload(move),
                         {"Garage": OTHER_HOST, "Jardin": HOST, "Entree": self.NEW_HOST})
        self.assertEqual(len(self.bridge.cameras), 3)

    async def test_a_swap_waits_for_the_reload_a_bridge_change_causes(self):
        def rename():
            self.bridge.cameras[THIRD_HOST]["name"] = "Porte"

        self.assertEqual(await self.swap_with_a_reload(rename),
                         {"Garage": OTHER_HOST, "Jardin": HOST, "Porte": THIRD_HOST})
        self.assertEqual(len(self.bridge.cameras), 3)

    async def test_a_stream_moved_in_the_bridge_is_not_moved_back(self):
        """Given in the bridge's page to a replacement camera, a stream stays there,
        though its former camera is still on the LAN."""
        cam = await self.create_entry(name="Garage")
        self.seen(HOST, "SN-OLD")
        await self.refresh()
        record = self.bridge.cameras.pop(HOST)
        self.bridge.cameras[self.NEW_HOST] = {**record, "host": self.NEW_HOST,
                                              "metadata": {"serial_number": "SN-NEW"}}
        self.bridge.discovered = [{"host": HOST, "metadata": {"serial_number": "SN-OLD"}}]
        self.bridge.updated.clear()
        await self.refresh()
        await self.refresh()
        self.assertEqual(self.bridge.updated, [])
        data = cam.entry.subentries[cam.id].data
        self.assertEqual((data["host"], data["serial_number"]), (self.NEW_HOST, "SN-NEW"))


class _FakeGo2rtc(camera.CameraWebRTCProvider):
    """Stands in for HA's go2rtc provider: same selection and ICE configuration calls."""

    def __init__(self) -> None:
        self.ice_servers = None

    @property
    def domain(self) -> str:
        return "go2rtc"

    @callback
    def async_is_supported(self, stream_source: str) -> bool:
        return stream_source.partition(":")[0] == "rtsp"

    async def async_handle_async_webrtc_offer(self, camera_entity, offer_sdp, session_id,
                                              send_message) -> None:
        config = camera_entity.async_get_webrtc_client_configuration()
        self.ice_servers = [server.to_dict() for server in config.configuration.ice_servers]
        send_message(camera.WebRTCAnswer("go2rtc-answer"))

    async def async_on_webrtc_candidate(self, session_id, candidate) -> None:
        pass

    @callback
    def async_close_session(self, session_id: str) -> None:
        pass


class WebRTCTests(HassTestCase):
    def providers(self):
        return self.hass.data.get(DATA_WEBRTC_PROVIDERS, set())

    def ice_servers(self, cam):
        entity = camera.get_camera_from_entity_id(self.hass, self.entity_id(cam, "camera"))
        config = entity.async_get_webrtc_client_configuration().to_frontend_dict()
        return config["configuration"].get("iceServers", [])

    async def test_live_webrtc_is_left_to_ha_provider_with_ha_ice_servers(self):
        # Set up in Home Assistant, as by the Cloudflare TURN integration.
        self.assertTrue(await async_setup_component(self.hass, "web_rtc", {}))
        server = {"urls": "turns:turn.example.invalid:443", "username": "user",
                  "credential": "password"}
        self.addCleanup(async_register_ice_servers(
            self.hass, lambda: [RTCIceServer.from_dict(server)]))
        cam = await self.create_entry()
        entity = camera.get_camera_from_entity_id(self.hass, self.entity_id(cam, "camera"))
        # No Netvue provider and no native WebRTC: without go2rtc HA falls back to HLS.
        self.assertEqual(self.providers(), set())
        self.assertIsNone(entity.webrtc_provider)
        self.assertFalse(entity._supports_native_async_webrtc)
        self.assertEqual(entity.camera_capabilities.frontend_stream_types,
                         {camera.StreamType.HLS})
        # The bridge stream carries an RTSP backchannel that HA's go2rtc relays;
        # HA shows the microphone only over WebRTC with its Labs preview enabled.
        self.assertTrue(entity.camera_entity_capabilities.two_way_audio)
        self.assertFalse(entity.camera_capabilities.two_way_audio)
        self.assertIn(server, self.ice_servers(cam))

        go2rtc = _FakeGo2rtc()
        remove = camera.async_register_webrtc_provider(self.hass, go2rtc)
        await self.hass.async_block_till_done()
        self.assertIs(entity.webrtc_provider, go2rtc)
        self.assertEqual(entity.camera_capabilities.frontend_stream_types,
                         {camera.StreamType.HLS, camera.StreamType.WEB_RTC})
        messages = []
        await entity.async_handle_async_webrtc_offer("browser-offer", "live", messages.append)
        self.assertEqual(messages, [camera.WebRTCAnswer("go2rtc-answer")])
        self.assertIn(server, go2rtc.ice_servers)
        # The microphone rides go2rtc's connection: no signalling of our own.
        self.assertIn("camera/webrtc/offer", self.hass.data[websocket_api.DOMAIN])
        self.assertFalse([command for command in self.hass.data.get(websocket_api.DOMAIN, {})
                          if command.startswith("netvue_bridge/")])
        remove()
        await self.hass.async_block_till_done()


ACCOUNT_EMAIL = "owner@example.test"
ACCOUNT_PASSWORD = "netvue-test-password"


def _account(email: str = ACCOUNT_EMAIL, state: str = "connected") -> dict:
    """One of the bridge's Netvue accounts in its status."""
    return {"email": email, "state": state}


def _cloud(**fields) -> dict:
    """A camera's "cloud" field, as the bridge gives it for the owner's account."""
    return {"account": ACCOUNT_EMAIL, "access": "owner", "read_at": "2026-12-22T10:00:00Z",
            "settings": {"status_light": {"kind": "switch", "value": True, "writable": True},
                         "time_zone": {"kind": "text", "value": "Europe/Brussels",
                                       "writable": True}},
            "commands": ["reboot"], "asleep": False, "wifi_signal_dbm": -55,
            "firmware": {"installed": "4203411735", "latest": "4203411800", "upgrade_state": 0},
            **fields}


class AccountDeviceTests(HassTestCase):
    """Each Netvue account of a bridge is a service device under it."""

    GUEST = "guest@example.test"

    def account_entity(self, email: str, key: str) -> str | None:
        return er.async_get(self.hass).async_get_entity_id(
            "sensor", DOMAIN, f"{self.bridge_entry.entry_id}_account_{email.lower()}_{key}")

    def account_device(self, email: str):
        return dr.async_get(self.hass).async_get_device_by_identifier(
            (DOMAIN, f"{self.bridge_entry.entry_id}_account_{email.lower()}"), self.bridge_entry.entry_id)

    async def test_account_devices_under_their_bridge(self):
        self.bridge.accounts = [_account(), {**_account(self.GUEST, "authentication_failed"), "error": "refused"}]
        self.bridge.add(HOST, STREAM_NAME, cloud=_cloud())
        # Linked to the bridge by its device id: via_device is deprecated.
        with self.assertNoLogs("homeassistant.helpers.frame", level="WARNING"):
            cam = await self.create_entry(HOST, "Jardin")
        self.bridge.add(OTHER_HOST, "web_camera", name="Entrée", cloud=_cloud(account=self.GUEST, access="shared"))
        await self.refresh()
        await self.hass.async_block_till_done(wait_background_tasks=True)
        bridge = dr.async_get(self.hass).async_get_device_by_identifier(
            (DOMAIN, f"{cam.entry.entry_id}_bridge"), cam.entry.entry_id)
        for email in (ACCOUNT_EMAIL, self.GUEST):
            device = self.account_device(email)
            self.assertEqual((device.name, device.model, device.manufacturer, device.via_device_id, device.entry_type),
                             (email, "Netvue account", "Netvue", bridge.id, dr.DeviceEntryType.SERVICE))
        connection = self.hass.states.get(self.account_entity(ACCOUNT_EMAIL, "connection"))
        self.assertEqual(connection.state, "connected")
        refused = self.hass.states.get(self.account_entity(self.GUEST, "connection"))
        self.assertEqual((refused.state, refused.attributes.get("error")), ("authentication_failed", "refused"))
        cameras = self.hass.states.get(self.account_entity(ACCOUNT_EMAIL, "cameras"))
        self.assertEqual((cameras.state, cameras.attributes["owned"], cameras.attributes["shared"]),
                         ("Jardin", ["Jardin"], []))
        shared = self.hass.states.get(self.account_entity(self.GUEST, "cameras"))
        self.assertEqual((shared.state, shared.attributes["shared"]), ("Entrée", ["Entrée"]))
        for key in ("name", "state.connected", "state.authentication_failed", "state.unreachable"):
            self.assertTrue(all((await _translated(
                self.hass, "entity", f"sensor.account_connection.{key}")).values()), key)
        self.assertTrue(all((await _translated(self.hass, "entity", "sensor.account_cameras.name")).values()))

    async def test_account_added_on_the_bridge_appears(self):
        cam = await self.create_entry()
        self.assertIsNone(self.account_device(ACCOUNT_EMAIL))
        self.bridge.accounts = [_account()]
        with patch.object(self.hass.config_entries, "async_schedule_reload") as reload:
            await self.refresh()
        reload.assert_not_called()
        self.assertIsNotNone(self.account_device(ACCOUNT_EMAIL))
        self.assertEqual(self.hass.states.get(self.account_entity(ACCOUNT_EMAIL, "connection")).state, "connected")
        self.assertEqual(self.hass.states.get(self.account_entity(ACCOUNT_EMAIL, "cameras")).state, "unknown")
        self.assertEqual(cam.entry.state, ConfigEntryState.LOADED)

    async def test_account_gone_from_the_bridge_removes_its_device(self):
        self.bridge.accounts = [_account(), _account(self.GUEST)]
        await self.create_entry()
        self.bridge.accounts = [_account()]
        # Removed, not detached: a device belongs to one entry since HA 2026.12.
        with self.assertNoLogs("homeassistant.helpers.frame", level="WARNING"):
            await self.refresh()
        self.assertIsNone(self.account_device(self.GUEST))
        self.assertIsNone(self.account_entity(self.GUEST, "connection"))
        self.assertIsNotNone(self.account_device(ACCOUNT_EMAIL))
        # Back on the bridge, it comes back.
        self.bridge.accounts = [_account(), _account(self.GUEST)]
        await self.refresh()
        self.assertEqual(self.hass.states.get(self.account_entity(self.GUEST, "connection")).state, "connected")

    async def test_account_sensors_are_unavailable_while_the_bridge_is_unreachable(self):
        self.bridge.accounts = [_account()]
        self.bridge.add(HOST, STREAM_NAME, cloud=_cloud())
        await self.create_entry(HOST, "Jardin")
        await self.bridge.stop()
        with self.assertLogs("custom_components.netvue_bridge", "WARNING"):
            await self.refresh()
        # Not the last answer: nobody knows whether Netvue still accepts the account.
        for key in ("connection", "cameras"):
            self.assertEqual(self.hass.states.get(self.account_entity(ACCOUNT_EMAIL, key)).state, "unavailable", key)
        await self.bridge.start()
        await self.refresh()
        self.assertEqual(self.hass.states.get(self.account_entity(ACCOUNT_EMAIL, "connection")).state, "connected")

    async def test_account_in_an_unknown_state_keeps_its_device(self):
        # A state a newer bridge adds: the account is still there.
        self.bridge.accounts = [_account(), _account(self.GUEST)]
        await self.create_entry()
        self.bridge.accounts = [_account(), _account(self.GUEST, state="locked")]
        await self.refresh()
        self.assertIsNotNone(self.account_device(self.GUEST))
        self.assertEqual(self.hass.states.get(self.account_entity(self.GUEST, "connection")).state, "unknown")
        self.assertEqual(self.hass.states.get(self.account_entity(ACCOUNT_EMAIL, "connection")).state, "connected")

    async def test_delete_account_device_removes_it_from_the_bridge(self):
        # Characters a path would take for its own: the e-mail is escaped.
        email = "owner+cam/2%41?x#y@example.test"
        self.bridge.accounts = [_account(email)]
        cam = await self.create_entry()
        device = self.account_device(email)
        self.assertTrue(await integration.async_remove_config_entry_device(self.hass, cam.entry, device))
        # The fake records the path decoded, as the bridge reads it.
        self.assertIn(("DELETE", f"/api/v1/cloud/accounts/{email}"), self.bridge.requests)
        self.assertEqual(self.bridge.accounts, [])
        registry = dr.async_get(self.hass)
        bridge = registry.async_get_device_by_identifier((DOMAIN, f"{cam.entry.entry_id}_bridge"), cam.entry.entry_id)
        camera = registry.async_get_device_by_identifier((DOMAIN, cam.id), cam.entry.entry_id)
        # Home Assistant offers Delete on these too: refused, saying where to go.
        for other in (bridge, camera):
            with self.assertRaises(HomeAssistantError) as raised:
                await integration.async_remove_config_entry_device(self.hass, cam.entry, other)
            self.assertEqual(raised.exception.translation_key, "device_not_removable")
            self.assertIsNotNone(registry.async_get(other.id))
        self.assertTrue(all((await _translated(self.hass, "exceptions", "device_not_removable.message")).values()))
        # The bridge refuses: the device stays, and says why.
        self.bridge.accounts = [_account(email)]
        self.bridge.status_override, self.bridge.error = 500, "unable to remove the account"
        with self.assertRaises(HomeAssistantError) as raised:
            await integration.async_remove_config_entry_device(self.hass, cam.entry, device)
        self.bridge.status_override = self.bridge.error = None
        self.assertEqual(raised.exception.translation_key, "account_not_removed")
        self.assertTrue(all((await _translated(self.hass, "exceptions", "account_not_removed.message")).values()))


    async def test_delete_the_device_of_an_account_the_bridge_forgot(self):
        self.bridge.accounts = [_account(), _account(self.GUEST)]
        cam = await self.create_entry()
        # Removed in the bridge's web page since the last update.
        self.bridge.accounts = [_account(self.GUEST)]
        self.assertTrue(await integration.async_remove_config_entry_device(
            self.hass, cam.entry, self.account_device(ACCOUNT_EMAIL)))
        self.assertIn(("DELETE", f"/api/v1/cloud/accounts/{ACCOUNT_EMAIL}"), self.bridge.requests)
        # The bridge is read again at once: the device goes, the other account's stays.
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertIsNone(self.account_device(ACCOUNT_EMAIL))
        self.assertIsNotNone(self.account_device(self.GUEST))
        # Home Assistant also offers Delete while the entry is not loaded: accepted
        # the same way, with no bridge to read again.
        await self.hass.config_entries.async_unload(cam.entry.entry_id)
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.bridge.accounts = []
        self.bridge.requests.clear()
        self.assertTrue(await integration.async_remove_config_entry_device(
            self.hass, cam.entry, self.account_device(self.GUEST)))
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(self.bridge.requests, [("DELETE", f"/api/v1/cloud/accounts/{self.GUEST}")])


class AccountFlowTests(HassTestCase):
    """A Netvue account added from Home Assistant, and its refused password fixed."""

    async def add_account(self, values: dict, step: str = "login"):
        """Through the account menu's step: login, or signup to create one."""
        flow = self.hass.config_entries.subentries
        result = await flow.async_init((self.bridge_entry.entry_id, "account"), context={"source": "user"})
        self.assertEqual((result["type"], result["step_id"]), (FlowResultType.MENU, "user"))
        self.assertEqual(result["menu_options"], ["login", "signup", "forgot"])
        result = await flow.async_configure(result["flow_id"], {"next_step_id": step})
        self.assertEqual((result["type"], result["step_id"]), (FlowResultType.FORM, step))
        result = await self.advance(await flow.async_configure(result["flow_id"], values))
        await self.hass.async_block_till_done(wait_background_tasks=True)
        if result["type"] == FlowResultType.FORM:
            flow.async_abort(result["flow_id"])
        return result

    async def test_the_bridge_asking_netvue_is_shown_then_the_form_again_or_the_account(self):
        entry = await self.setup_bridge()
        flow = self.hass.config_entries.subentries
        for step, values, reason, bodies in (
                ("login", {"email": f" {ACCOUNT_EMAIL} ", "password": ACCOUNT_PASSWORD}, "account_added",
                 self.bridge.account_bodies),
                ("signup", {"email": " new@example.com ", "password": "Exemple2026", "confirm": "Exemple2026"},
                 "account_created", self.bridge.signup_bodies),
                ("forgot", {"email": f" {ACCOUNT_EMAIL} "}, "reset_email_sent", self.bridge.reset_bodies)):
            with self.subTest(step):
                email = values["email"].strip()
                result = await flow.async_init((entry.entry_id, "account"), context={"source": "user"})
                result = await flow.async_configure(result["flow_id"], {"next_step_id": step})
                # Netvue takes up to 30 s to answer: said meanwhile, then its refusal
                # in the form, the e-mail kept and the password never.
                self.bridge.cloud_refusal = (502, "netvue_unreachable")
                result = await flow.async_configure(result["flow_id"], values)
                self.assertEqual((result["type"], result["step_id"], result["progress_action"]),
                                 (FlowResultType.SHOW_PROGRESS, "netvue", step))
                for key in (f"progress.{step}", "step.netvue.title"):
                    self.assertTrue(all((await _translated(
                        self.hass, "config_subentries", f"account.{key}")).values()), key)
                result = await self.advance(result)
                self.assertEqual((result["type"], result["step_id"], result["errors"]),
                                 (FlowResultType.FORM, step, {"base": "netvue_unreachable"}))
                suggested = {field["name"]: field.get("description") for field in _fields(result)}
                self.assertEqual(suggested["email"], {"suggested_value": email})
                self.assertIsNone(suggested.get("password"))
                self.assertEqual(bodies, [])
                # Sent again from the same form: asked again, and taken.
                self.bridge.cloud_refusal = None
                result = await flow.async_configure(result["flow_id"], values)
                self.assertIs(result["type"], FlowResultType.SHOW_PROGRESS)
                result = await self.advance(result)
                self.assertEqual((result["type"], result["reason"]), (FlowResultType.ABORT, reason))
                self.assertEqual(result["description_placeholders"], {"email": email, "bridge": "Netvue Bridge"})
                self.assertEqual([body["email"] for body in bodies], [email])
                self.assertEqual(flow.async_progress(), [])

    async def test_a_flow_closed_while_the_bridge_asks_netvue_waits_for_nothing(self):
        entry = await self.setup_bridge()
        flow = self.hass.config_entries.subentries
        result = await flow.async_init((entry.entry_id, "account"), context={"source": "user"})
        result = await flow.async_configure(result["flow_id"], {"next_step_id": "login"})
        self.bridge.latency = 2
        result = await flow.async_configure(
            result["flow_id"], {"email": ACCOUNT_EMAIL, "password": ACCOUNT_PASSWORD})
        self.assertIs(result["type"], FlowResultType.SHOW_PROGRESS)
        flow.async_abort(result["flow_id"])  # the dialog closed
        # Home Assistant cancelled the request: nothing left running for the bridge's answer.
        async with asyncio.timeout(1):
            await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(flow.async_progress(), [])
        self.bridge.latency = 0

    async def test_add_account_through_subentry_flow(self):
        entry = await self.setup_bridge()
        result = await self.add_account({"email": f" {ACCOUNT_EMAIL} ", "password": ACCOUNT_PASSWORD})
        self.assertEqual((result["type"], result["reason"]), (FlowResultType.ABORT, "account_added"))
        self.assertEqual(result["description_placeholders"], {"email": ACCOUNT_EMAIL, "bridge": "Netvue Bridge"})
        self.assertEqual(self.bridge.account_bodies, [{"email": ACCOUNT_EMAIL, "password": ACCOUNT_PASSWORD}])
        # No subentry: the account lives on the bridge, and shows as its device.
        self.assertEqual([subentry.subentry_type for subentry in entry.subentries.values()], [])
        stored = json.dumps([dict(entry.data), dict(entry.options)])
        self.assertNotIn(ACCOUNT_PASSWORD, stored)
        self.assertIsNotNone(dr.async_get(self.hass).async_get_device_by_identifier(
            (DOMAIN, f"{entry.entry_id}_account_{ACCOUNT_EMAIL}"), entry.entry_id))
        # The same e-mail again, in another case: a new password for that account.
        result = await self.add_account({"email": ACCOUNT_EMAIL.upper(), "password": "new-password"})
        self.assertEqual((result["type"], result["reason"]), (FlowResultType.ABORT, "account_password_updated"))
        self.assertEqual(len(self.bridge.accounts), 1)
        for key in ("entry_type", "initiate_flow.user", "step.user.title", "step.user.description",
                    "step.user.menu_options.login", "step.user.menu_options.signup", "step.login.title",
                    "step.login.data.email", "step.login.data.password", "abort.account_added",
                    "abort.account_password_updated"):
            self.assertTrue(all((await _translated(self.hass, "config_subentries", f"account.{key}")).values()), key)

    async def test_forgot_password_has_netvue_send_its_email(self):
        await self.setup_bridge()
        result = await self.add_account({"email": ACCOUNT_EMAIL}, "forgot")
        self.assertEqual((result["type"], result["reason"]), (FlowResultType.ABORT, "reset_email_sent"))
        self.assertEqual(self.bridge.reset_bodies, [{"email": ACCOUNT_EMAIL}])
        # Nothing is added: the new password, chosen on Netvue's page, comes through the login form.
        self.assertEqual((self.bridge.accounts, self.bridge.account_bodies), ([], []))
        # A 404 without the bridge's reason is a bridge too old for the request.
        for refusal, error in (((404, "netvue_no_account"), "no_account"),
                               ((502, "netvue_unreachable"), "netvue_unreachable"),
                               ((404, "not found"), "reset_failed")):
            with self.subTest(error=error):
                self.bridge.cloud_refusal = refusal
                result = await self.add_account({"email": ACCOUNT_EMAIL}, "forgot")
                self.assertEqual(result["errors"], {"base": error})
        for key in ("step.user.menu_options.forgot", "step.forgot.title", "step.forgot.description",
                    "step.forgot.data.email", "progress.forgot", "error.no_account", "error.reset_failed",
                    "abort.reset_email_sent"):
            self.assertTrue(all((await _translated(self.hass, "config_subentries", f"account.{key}")).values()), key)

    async def test_add_account_refused(self):
        await self.setup_bridge()
        values = {"email": ACCOUNT_EMAIL, "password": ACCOUNT_PASSWORD}
        for refusal, error in (((422, "netvue_login_refused"), "login_refused"),
                               ((502, "netvue_unreachable"), "netvue_unreachable"),
                               ((500, "unable to save the account"), "cannot_connect")):
            with self.subTest(error=error):
                self.bridge.cloud_refusal = refusal
                result = await self.add_account(values)
                self.assertEqual(result["errors"], {"base": error})
                self.assertNotIn(ACCOUNT_PASSWORD, json.dumps(_fields(result)))
                self.assertTrue(all((await _translated(
                    self.hass, "config_subentries", f"account.error.{error}")).values()))
        self.assertEqual(self.bridge.accounts, [])

    async def test_create_account(self):
        entry = await self.setup_bridge()
        self.hass.config.language = "fr"
        new = {"email": " new@example.com ", "password": "Exemple2026", "confirm": "Exemple2026"}
        result = await self.add_account(new, "signup")
        self.assertEqual((result["type"], result["reason"]), (FlowResultType.ABORT, "account_created"))
        self.assertEqual(result["description_placeholders"], {"email": "new@example.com", "bridge": "Netvue Bridge"})
        # The language of Netvue's e-mails is Home Assistant's.
        self.assertEqual(self.bridge.signup_bodies,
                         [{"email": "new@example.com", "password": "Exemple2026", "locale": "fr"}])
        self.assertIsNotNone(dr.async_get(self.hass).async_get_device_by_identifier(
            (DOMAIN, f"{entry.entry_id}_account_new@example.com"), entry.entry_id))
        self.assertNotIn("Exemple2026", json.dumps([dict(entry.data), dict(entry.options)]))
        for key in ("step.signup.title", "step.signup.description", "step.signup.data.email",
                    "step.signup.data.password", "step.signup.data.confirm", "step.signup.data_description.password",
                    "abort.account_created"):
            self.assertTrue(all((await _translated(self.hass, "config_subentries", f"account.{key}")).values()), key)

    async def test_create_account_mismatch(self):
        await self.setup_bridge()
        result = await self.add_account(
            {"email": "new@example.com", "password": "Exemple2026", "confirm": "Exemple2025"}, "signup")
        self.assertEqual(result["errors"], {"base": "password_mismatch"})
        self.assertNotIn("Exemple202", json.dumps(_fields(result)))
        self.assertEqual(self.bridge.signup_bodies, [])
        self.assertTrue(all((await _translated(
            self.hass, "config_subentries", "account.error.password_mismatch")).values()))

    async def test_create_account_refused(self):
        await self.setup_bridge()
        new = {"email": "new@example.com", "password": "Exemple2026", "confirm": "Exemple2026"}
        for refusal, error in (((409, "netvue_account_exists"), "email_taken"),
                               ((400, "password_rule"), "password_rule"),
                               ((422, "netvue_signup_refused"), "signup_refused"),
                               ((422, "netvue_login_refused"), "login_refused"),
                               ((502, "netvue_unreachable"), "netvue_unreachable"),
                               ((400, "a data directory is required"), "cannot_connect")):
            with self.subTest(error=error):
                self.bridge.cloud_refusal = refusal
                result = await self.add_account(new, "signup")
                self.assertEqual(result["errors"], {"base": error})
                self.assertTrue(all((await _translated(
                    self.hass, "config_subentries", f"account.error.{error}")).values()))
        self.assertEqual(self.bridge.accounts, [])

    async def test_refused_account_repair_fixes_the_password(self):
        await async_setup_component(self.hass, "repairs", {})
        cam = await self.create_entry()
        issues = ir.async_get(self.hass)
        self.bridge.accounts = [_account(ACCOUNT_EMAIL.upper(), "authentication_failed")]
        await self.refresh()
        # Named after the account's device: the downloaded diagnostics list the
        # issue ids, unredacted.
        device = dr.async_get(self.hass).async_get_device_by_identifier(
            (DOMAIN, f"{cam.entry.entry_id}_account_{ACCOUNT_EMAIL}"), cam.entry.entry_id)
        issue_id = f"account_refused_{device.id}"
        issue = issues.async_get_issue(DOMAIN, issue_id)
        self.assertEqual((issue.translation_key, issue.is_fixable, issue.severity, issue.translation_placeholders,
                          issue.data),
                         ("account_refused", True, ir.IssueSeverity.ERROR,
                          {"email": ACCOUNT_EMAIL.upper(), "bridge": "Netvue Bridge"},
                          {"entry_id": cam.entry.entry_id, "email": ACCOUNT_EMAIL.upper()}))
        self.assertIsNone(issues.async_get_issue(DOMAIN, f"netvue_account_refused_{cam.entry.entry_id}"))
        manager = repairs.repairs_flow_manager(self.hass)
        result = await manager.async_init(DOMAIN, context={"issue_id": issue_id})
        self.assertEqual((result["type"], result["menu_options"]), (FlowResultType.MENU, ["password", "forgot"]))
        result = await manager.async_configure(result["flow_id"], {"next_step_id": "password"})
        self.assertEqual((result["type"], result["step_id"]), (FlowResultType.FORM, "password"))
        self.bridge.cloud_refusal = (422, "netvue_login_refused")
        result = await manager.async_configure(result["flow_id"], {"password": "still-wrong"})
        self.assertEqual(result["errors"], {"base": "login_refused"})
        self.bridge.cloud_refusal = None
        result = await manager.async_configure(result["flow_id"], {"password": ACCOUNT_PASSWORD})
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(result["type"], FlowResultType.CREATE_ENTRY)
        self.assertEqual(self.bridge.account_bodies, [{"email": ACCOUNT_EMAIL.upper(), "password": ACCOUNT_PASSWORD}])
        self.assertIsNone(issues.async_get_issue(DOMAIN, issue_id))
        for key in ("title", "fix_flow.step.init.description", "fix_flow.step.init.menu_options.password",
                    "fix_flow.step.password.title", "fix_flow.step.password.description",
                    "fix_flow.step.password.data.password", "fix_flow.error.login_refused"):
            self.assertTrue(all((await _translated(self.hass, "issues", f"account_refused.{key}")).values()), key)
        # Refused again, then removed from the bridge: the repair goes with it.
        self.bridge.accounts = [_account(ACCOUNT_EMAIL, "authentication_failed")]
        await self.refresh()
        self.assertIsNotNone(issues.async_get_issue(DOMAIN, issue_id))
        self.bridge.accounts = []
        await self.refresh()
        self.assertIsNone(issues.async_get_issue(DOMAIN, issue_id))


    async def test_refused_account_repair_with_a_forgotten_password(self):
        await async_setup_component(self.hass, "repairs", {})
        await self.create_entry()
        self.bridge.accounts = [_account(state="authentication_failed")]
        await self.refresh()
        [issue_id] = [issue_id for _, issue_id in ir.async_get(self.hass).issues]
        manager = repairs.repairs_flow_manager(self.hass)
        result = await manager.async_init(DOMAIN, context={"issue_id": issue_id})
        result = await manager.async_configure(result["flow_id"], {"next_step_id": "forgot"})
        # Nothing is asked of Netvue before the form is submitted.
        self.assertEqual((result["type"], result["step_id"], self.bridge.reset_bodies), (FlowResultType.FORM, "forgot", []))
        self.bridge.cloud_refusal = (502, "netvue_unreachable")
        result = await manager.async_configure(result["flow_id"], {})
        self.assertEqual((result["step_id"], result["errors"]), ("forgot", {"base": "netvue_unreachable"}))
        self.bridge.cloud_refusal = None
        result = await manager.async_configure(result["flow_id"], {})
        self.assertEqual((result["type"], result["step_id"]), (FlowResultType.FORM, "sent"))
        self.assertEqual(self.bridge.reset_bodies, [{"email": ACCOUNT_EMAIL}])
        # The password chosen on Netvue's page fixes the account.
        result = await manager.async_configure(result["flow_id"], {"password": ACCOUNT_PASSWORD})
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(result["type"], FlowResultType.CREATE_ENTRY)
        self.assertEqual(self.bridge.account_bodies, [{"email": ACCOUNT_EMAIL, "password": ACCOUNT_PASSWORD}])
        for key in ("step.init.menu_options.forgot", "step.forgot.title", "step.forgot.description",
                    "step.sent.title", "step.sent.description", "step.sent.data.password",
                    "error.no_account", "error.reset_failed"):
            self.assertTrue(all((await _translated(
                self.hass, "issues", f"account_refused.fix_flow.{key}")).values()), key)

    async def test_refused_account_repair_of_a_bridge_removed_meanwhile(self):
        await async_setup_component(self.hass, "repairs", {})
        cam = await self.create_entry()
        self.bridge.accounts = [_account(state="authentication_failed")]
        await self.refresh()
        [issue_id] = [issue_id for _, issue_id in ir.async_get(self.hass).issues]
        manager = repairs.repairs_flow_manager(self.hass)
        result = await manager.async_init(DOMAIN, context={"issue_id": issue_id})
        result = await manager.async_configure(result["flow_id"], {"next_step_id": "password"})
        self.assertEqual(result["step_id"], "password")
        # The dialog is open; the bridge is removed from Home Assistant elsewhere.
        await self.hass.config_entries.async_remove(cam.entry.entry_id)
        result = await manager.async_configure(result["flow_id"], {"password": ACCOUNT_PASSWORD})
        self.assertEqual((result["type"], result["reason"]), (FlowResultType.ABORT, "bridge_removed"))
        self.assertEqual(self.bridge.account_bodies, [])
        self.assertTrue(all((await _translated(
            self.hass, "issues", "account_refused.fix_flow.abort.bridge_removed")).values()))


class CloudTests(HassTestCase):
    """The bridge's Netvue account, set from Home Assistant, and what it reads."""

    async def test_firmware_update_entity_versions(self):
        self.bridge.add(HOST, STREAM_NAME, cloud=_cloud())
        cam = await self.create_entry()
        state = self.state(cam, "update", "firmware")
        self.assertEqual(state.state, "on")
        self.assertEqual((state.attributes["installed_version"], state.attributes["latest_version"]),
                         ("4203411735", "4203411800"))
        # Not offered by the bridge (commands without install_firmware): progress only.
        self.assertEqual(state.attributes["supported_features"], UpdateEntityFeature.PROGRESS)
        self.bridge.cameras[HOST]["cloud"]["firmware"]["installed"] = "4203411800"
        await self.refresh()
        self.assertEqual(self.state(cam, "update", "firmware").state, "off")
        # Without the cloud's data (account removed), the entity stays, unavailable.
        del self.bridge.cameras[HOST]["cloud"]
        await self.refresh()
        self.assertEqual(self.state(cam, "update", "firmware").state, "unavailable")
        self.assertEqual(self.bridge_entry.state, ConfigEntryState.LOADED)

    async def test_wifi_signal_sensor(self):
        self.bridge.add(HOST, STREAM_NAME, cloud=_cloud())
        cam = await self.create_entry()
        entity_id = self.entity_id(cam, "sensor", "wifi_signal")
        registry = er.async_get(self.hass)
        entity = registry.async_get(entity_id)
        self.assertEqual(entity.entity_category, EntityCategory.DIAGNOSTIC)
        # Off on a new installation, as Home Assistant asks of a signal strength.
        self.assertIs(entity.disabled_by, er.RegistryEntryDisabler.INTEGRATION)
        registry.async_update_entity(entity_id, disabled_by=None)
        await self.hass.config_entries.async_reload(cam.entry.entry_id)
        await self.hass.async_block_till_done(wait_background_tasks=True)
        state = self.hass.states.get(entity_id)
        self.assertEqual((state.state, state.attributes["unit_of_measurement"]), ("-55", "dBm"))
        self.assertEqual(state.attributes["device_class"], "signal_strength")
        # A cloud read without the signal makes it unavailable, not 0.
        del self.bridge.cameras[HOST]["cloud"]["wifi_signal_dbm"]
        await self.refresh()
        self.assertEqual(self.hass.states.get(entity_id).state, "unavailable")

    async def test_cloud_entities_appear_after_account_added_elsewhere(self):
        cam = await self.create_entry()
        registry = er.async_get(self.hass)
        self.assertIsNone(registry.async_get_entity_id("update", DOMAIN, f"{cam.id}_firmware"))
        # The account is added on the bridge's web page: the next read brings the
        # camera's cloud data, and the entry reloads to make its entities.
        self.bridge.cameras[HOST]["cloud"] = _cloud()
        await self.refresh()
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(self.state(cam, "update", "firmware").state, "on")
        self.assertIsNotNone(registry.async_get_entity_id("sensor", DOMAIN, f"{cam.id}_wifi_signal"))
        # A read that offers nothing new reloads nothing.
        with patch.object(self.hass.config_entries, "async_schedule_reload") as reload:
            await self.refresh()
            self.bridge.cameras[HOST]["cloud"]["settings"].pop("time_zone")
            await self.refresh()
            reload.assert_not_called()
            # A setting offered later (owner access gained) reloads the entry.
            self.bridge.cameras[HOST]["cloud"]["settings"]["speaker_volume"] = {
                "kind": "number", "value": 50, "min": 0, "max": 100, "writable": True}
            await self.refresh()
            reload.assert_called_once_with(cam.entry.entry_id)

    async def test_diagnostics_redact_cloud(self):
        self.bridge.add(HOST, STREAM_NAME, cloud=_cloud())
        self.bridge.accounts = [_account()]
        cam = await self.create_entry()
        diagnostics = await async_get_config_entry_diagnostics(self.hass, cam.entry)
        self.assertEqual(diagnostics["netvue_accounts"], ["connected"])
        self.assertNotIn(ACCOUNT_EMAIL, json.dumps(diagnostics))
        cloud = diagnostics["cameras"][cam.id]["session"]["cloud"]
        self.assertEqual(cloud["access"], "owner")
        self.assertEqual(cloud["firmware_installed"], "4203411735")
        # Which settings, not their values: a time zone tells where the camera is.
        self.assertEqual(cloud["settings"], ["status_light", "time_zone"])
        self.assertNotIn("Europe/Brussels", json.dumps(diagnostics))


DURATIONS = ["0", "60", "120", "180", "300", "600", "1800", "3600"]
SCHEDULE = [{"days": ["mon", "tue"], "start": "08:00", "end": "18:00"}]
SLEEP = {"days": ["sun"], "start": "22:00", "end": "07:00"}


def _settings(writable: bool = True) -> dict:
    """A camera's settings, one of each kind, as the bridge gives them."""
    settings = {
        "status_light": {"kind": "switch", "value": True},
        "speaker_volume": {"kind": "number", "value": 40, "min": 0, "max": 100},
        "codec": {"kind": "select", "value": "h264", "options": ["h264", "h265"]},
        "alert_pause": {"kind": "select", "value": "300", "options": DURATIONS},
        "name": {"kind": "text", "value": "Entrance"},
        "motion_zones": {"kind": "value", "value": [1, 2, 3]},
        "motion_schedule": {"kind": "value", "value": SCHEDULE},
        "sleep_schedule": {"kind": "value", "value": SLEEP},
        "floodlight_schedule": {"kind": "value", "value": None},
    }
    return {key: {**setting, "writable": writable} for key, setting in settings.items()}


class CloudCommandTests(HassTestCase):
    """Camera commands of the Netvue app, and sleep, through the bridge."""

    async def owner_camera(self, **cloud) -> Camera:
        self.bridge.accounts = [_account()]
        self.bridge.add(HOST, STREAM_NAME, cloud=_cloud(**cloud))
        return await self.create_entry()

    async def call(self, domain: str, service: str, data: dict, **kwargs):
        result = await self.hass.services.async_call(domain, service, data, blocking=True, **kwargs)
        await self.hass.async_block_till_done()
        return result

    async def test_asleep_not_a_problem(self):
        self.bridge.accounts = [_account()]
        asleep = {"last_frame_at": None, "reconnection_count": 0, "downtime_seconds": 0,
                  "last_error": None}
        self.bridge.add(HOST, STREAM_NAME, state="asleep", health=asleep,
                        sub_stream={"state": "unavailable"},
                        cloud=_cloud(settings={"sleep": {"kind": "switch", "value": True, "writable": True}},
                                     asleep=True))
        self.rtsp_available = False
        cam = await self.create_entry()
        self.assertEqual(self.state(cam, "binary_sensor", "unavailable").state, "off")
        self.assertEqual(self.state(cam, "binary_sensor", "detection").state, "off")
        self.assertEqual(self.state(cam, "sensor", "diagnostic").state, "asleep")
        self.assertTrue(all((await _translated(
            self.hass, "entity", "sensor.diagnostic.state.asleep")).values()))
        # Restarting the bridge session would not wake it.
        self.assertEqual(self.state(cam, "button", "restart").state, "unavailable")
        # Awake again: no problem while the bridge reconnects, then a missing
        # stream is a problem again.
        self.bridge.cameras[HOST].update(state="reconnecting", health=asleep)
        await self.refresh()
        self.assertEqual(self.state(cam, "binary_sensor", "unavailable").state, "off")
        self.bridge.cameras[HOST]["state"] = "live"
        await self.refresh()
        self.assertEqual(self.state(cam, "binary_sensor", "unavailable").state, "on")

    async def test_asleep_camera_shows_a_sleeping_image(self):
        self.bridge.accounts = [_account()]
        asleep = {"last_frame_at": None, "reconnection_count": 0, "downtime_seconds": 0,
                  "last_error": None}
        self.bridge.add(HOST, STREAM_NAME, state="asleep", health=asleep,
                        cloud=_cloud(settings={"sleep": {"kind": "switch", "value": True, "writable": True}},
                                     asleep=True))
        self.rtsp_available = False
        cam = await self.create_entry()
        entity_id = self.entity_id(cam, "camera")
        state = self.state(cam, "camera")
        # Shown asleep, not unavailable, and with no live view to try.
        self.assertEqual(state.state, "idle")
        self.assertFalse(state.attributes["supported_features"] & camera.CameraEntityFeature.STREAM)
        with patch("custom_components.netvue_bridge.camera.async_get_stream_image",
                   new=AsyncMock()) as stream_image:
            full = await camera.async_get_image(self.hass, entity_id)
            badge = await camera.async_get_image(self.hass, entity_id, width=80, height=80)
            # Its text follows Home Assistant's language.
            self.hass.config.language = "fr"
            french = await camera.async_get_image(self.hass, entity_id)
        stream_image.assert_not_awaited()
        self.assertNotEqual(french.content, full.content)
        with Image.open(BytesIO(full.content)) as image:
            self.assertEqual((image.format, image.size), ("JPEG", (640, 360)))
        with Image.open(BytesIO(badge.content)) as image:
            self.assertEqual(image.size, (80, 80))
        # Stopped, another image, and no problem either.
        self.bridge.cameras[HOST].update(state="stopped")
        await self.refresh()
        self.assertEqual(self.state(cam, "camera").state, "idle")
        self.assertEqual(self.state(cam, "binary_sensor", "unavailable").state, "off")
        stopped = await camera.async_get_image(self.hass, entity_id)
        self.assertNotIn(stopped.content, (full.content, french.content))
        with Image.open(BytesIO(stopped.content)) as image:
            self.assertEqual((image.format, image.size), ("JPEG", (640, 360)))
        # Awake, the live view comes back.
        self.bridge.cameras[HOST].update(state="live", health=asleep)
        self.rtsp_available = True
        await self.refresh()
        self.assertTrue(self.state(cam, "camera").attributes["supported_features"]
                        & camera.CameraEntityFeature.STREAM)

    async def test_sleep_switch(self):
        cam = await self.owner_camera(settings={"sleep": {"kind": "switch", "value": False, "writable": True}})
        entity_id = self.entity_id(cam, "switch", "sleep")
        # Switched in daily use, so not a configuration entity.
        self.assertIsNone(er.async_get(self.hass).async_get(entity_id).entity_category)
        await self.call("switch", "turn_on", {"entity_id": entity_id})
        self.assertEqual(self.bridge.setting_writes, [(HOST, "sleep", {"value": True})])
        self.assertEqual(self.hass.states.get(entity_id).state, "on")

    async def test_reboot_button_owner_only(self):
        cam = await self.owner_camera(commands=["format_sd", "reboot"])
        await self.call("button", "press", {"entity_id": self.entity_id(cam, "button", "reboot")})
        self.assertEqual(self.bridge.command_runs, [(HOST, "reboot", None)])
        # Formatting erases the card: enabled by the user only.
        entry = er.async_get(self.hass).async_get(self.entity_id(cam, "button", "format_sd"))
        self.assertIsNotNone(entry.disabled_by)
        for key in ("reboot", "format_sd"):
            self.assertTrue(all((await _translated(self.hass, "entity", f"button.{key}.name")).values()))
        # No longer offered: the button stays, unavailable.
        self.bridge.cameras[HOST]["cloud"]["commands"] = []
        await self.refresh()
        self.assertEqual(self.state(cam, "button", "reboot").state, "unavailable")

    async def test_reboot_button_absent_for_shared_account(self):
        cam = await self.owner_camera(access="shared", commands=[])
        self.assertIsNone(er.async_get(self.hass).async_get_entity_id(
            "button", DOMAIN, f"{cam.id}_reboot"))

    async def test_firmware_install_and_progress(self):
        cam = await self.owner_camera(commands=["install_firmware", "reboot"])
        state = self.state(cam, "update", "firmware")
        self.assertEqual(state.state, "on")
        self.assertTrue(state.attributes["supported_features"] & UpdateEntityFeature.INSTALL)
        self.assertFalse(state.attributes["in_progress"])
        await self.call("update", "install", {"entity_id": state.entity_id})
        self.assertEqual(self.bridge.command_runs, [(HOST, "install_firmware", None)])
        self.bridge.cameras[HOST]["cloud"]["firmware"]["upgrade_state"] = 3
        await self.refresh()
        self.assertTrue(self.state(cam, "update", "firmware").attributes["in_progress"])
        # Not offered (no newer version for the app): no install.
        self.bridge.cameras[HOST]["cloud"].update(commands=["reboot"])
        self.bridge.cameras[HOST]["cloud"]["firmware"]["upgrade_state"] = 0
        await self.refresh()
        state = self.state(cam, "update", "firmware")
        self.assertFalse(state.attributes["supported_features"] & UpdateEntityFeature.INSTALL)

    async def test_scan_wifi_response(self):
        cam = await self.owner_camera(commands=["change_wifi", "scan_wifi"])
        self.bridge.wifi_networks = [{"ssid": "home", "signal_dbm": -48, "secured": True}]
        camera_id = self.entity_id(cam, "camera")
        response = await self.call(DOMAIN, "scan_wifi", {"entity_id": camera_id}, return_response=True)
        self.assertEqual(response, {camera_id: {"networks": self.bridge.wifi_networks}})
        self.assertEqual(self.bridge.command_runs, [(HOST, "scan_wifi", None)])

    async def test_change_wifi_by_form(self):
        cam = await self.owner_camera(commands=["change_wifi", "scan_wifi"])
        self.bridge.wifi_networks = [{"ssid": "home", "signal_dbm": -48, "secured": True},
                                     {"ssid": "guests", "signal_dbm": -63, "secured": False}]
        # An action's data stays in Home Assistant's history: the password goes
        # through the camera's form, which nothing records.
        self.assertFalse(self.hass.services.has_service(DOMAIN, "change_wifi"))
        actions = []
        self.hass.bus.async_listen(EVENT_CALL_SERVICE, actions.append)
        manager = self.hass.config_entries.subentries
        result = await manager.async_init((cam.entry.entry_id, "camera"),
                                          context={"source": "reconfigure", "subentry_id": cam.id})
        self.assertEqual((result["type"], result["menu_options"]), (FlowResultType.MENU, ["camera", "wifi", "sharing"]))
        # The camera takes its time to list the networks: said meanwhile.
        result = await manager.async_configure(result["flow_id"], {"next_step_id": "wifi"})
        self.assertEqual((result["type"], result["step_id"], result["progress_action"]),
                         (FlowResultType.SHOW_PROGRESS, "wifi_scan", "wifi_scan"))
        for key in ("progress.wifi_scan", "step.wifi_scan.title"):
            self.assertTrue(all((await _translated(
                self.hass, "config_subentries", f"camera.{key}")).values()), key)
        result = await self.advance(result)
        self.assertEqual((result["type"], result["step_id"]), (FlowResultType.FORM, "wifi"))
        self.assertEqual(self.bridge.command_runs, [(HOST, "scan_wifi", None)])
        # A secured network needs a password of 6 characters at least.
        result = await manager.async_configure(result["flow_id"], {"ssid": "home", "password": "12345"})
        self.assertEqual(result["errors"], {"password": "wifi_password_short"})
        self.assertEqual(self.bridge.command_runs, [(HOST, "scan_wifi", None)])  # not scanned again
        result = await manager.async_configure(result["flow_id"], {"ssid": "home", "password": "wifi-secret-123"})
        self.assertEqual((result["type"], result["reason"]), (FlowResultType.ABORT, "wifi_sent"))
        self.assertEqual(self.bridge.command_runs[-1],
                         (HOST, "change_wifi", {"ssid": "home", "password": "wifi-secret-123"}))
        await self.hass.async_block_till_done()
        self.assertEqual(actions, [])
        # The form warns that a wrong network takes the camera off line.
        for key in ("step.reconfigure.menu_options.wifi", "step.wifi.description", "error.wifi_password_short",
                    "abort.wifi_sent", "abort.wifi_none"):
            texts = await _translated(self.hass, "config_subentries", f"camera.{key}")
            self.assertTrue(all(texts.values()), key)
        # Without the command, no Wi-Fi line.
        self.bridge.cameras[HOST]["cloud"]["commands"] = []
        await self.refresh()
        result = await manager.async_init((cam.entry.entry_id, "camera"),
                                          context={"source": "reconfigure", "subentry_id": cam.id})
        self.assertEqual(result["menu_options"], ["camera", "sharing"])

    async def test_change_wifi_without_networks(self):
        cam = await self.owner_camera(commands=["change_wifi", "scan_wifi"])
        manager = self.hass.config_entries.subentries
        result = await manager.async_init((cam.entry.entry_id, "camera"),
                                          context={"source": "reconfigure", "subentry_id": cam.id})
        result = await self.advance(await manager.async_configure(result["flow_id"], {"next_step_id": "wifi"}))
        self.assertEqual((result["type"], result["reason"]), (FlowResultType.ABORT, "wifi_none"))


    async def test_malformed_wifi_networks_are_a_failed_scan(self):
        cam = await self.owner_camera(commands=["change_wifi", "scan_wifi"])
        manager = self.hass.config_entries.subentries
        for networks in (None, "home", ["home"], [{"signal_dbm": -48, "secured": True}],
                         [{"ssid": "home"}], [{"ssid": 5, "secured": True}],
                         [{"ssid": "home", "secured": "yes"}]):
            with self.subTest(networks):
                self.bridge.wifi_networks = networks
                result = await manager.async_init((cam.entry.entry_id, "camera"),
                                                  context={"source": "reconfigure", "subentry_id": cam.id})
                result = await self.advance(
                    await manager.async_configure(result["flow_id"], {"next_step_id": "wifi"}))
                self.assertEqual((result["type"], result["reason"]),
                                 (FlowResultType.ABORT, "wifi_scan_failed"))
                self.assertIn("Bridge returned invalid Wi-Fi networks",
                              result["description_placeholders"]["error"])
                with self.assertRaises(HomeAssistantError):
                    await self.call(DOMAIN, "scan_wifi", {"entity_id": self.entity_id(cam, "camera")},
                                    return_response=True)

    async def test_change_wifi_refused_by_the_bridge(self):
        cam = await self.owner_camera(commands=["change_wifi", "scan_wifi"])
        self.bridge.wifi_networks = [{"ssid": "home", "signal_dbm": -48, "secured": True}]
        commands = f"/api/v1/cameras/{HOST}/cloud/commands"
        manager = self.hass.config_entries.subentries

        async def wifi():
            result = await manager.async_init((cam.entry.entry_id, "camera"),
                                              context={"source": "reconfigure", "subentry_id": cam.id})
            result = await manager.async_configure(result["flow_id"], {"next_step_id": "wifi"})
            self.assertIs(result["type"], FlowResultType.SHOW_PROGRESS)
            return await self.advance(result)

        # The camera does not answer the scan: nothing to choose from.
        self.bridge.refuse = {("POST", f"{commands}/scan_wifi"): (504, "camera_timeout")}
        result = await wifi()
        self.assertEqual((result["type"], result["reason"]), (FlowResultType.ABORT, "wifi_scan_failed"))
        self.assertIn("Bridge returned HTTP 504: camera_timeout", result["description_placeholders"]["error"])
        # Asked again, the camera answers: its networks.
        self.bridge.refuse = {}
        result = await wifi()
        self.assertEqual((result["type"], result["step_id"], result["errors"]), (FlowResultType.FORM, "wifi", {}))
        manager.async_abort(result["flow_id"])
        # The change is refused: said in the form, which stays open for another try.
        self.bridge.refuse = {("POST", f"{commands}/change_wifi"): (502, "netvue_unreachable")}
        result = await wifi()
        chosen = {"ssid": "home", "password": "wifi-secret-123"}
        result = await manager.async_configure(result["flow_id"], chosen)
        self.assertEqual((result["type"], result["step_id"], result["errors"]),
                         (FlowResultType.FORM, "wifi", {"base": "cannot_connect"}))
        self.assertIn("Bridge returned HTTP 502: netvue_unreachable", result["description_placeholders"]["error"])
        self.bridge.refuse = {}
        result = await manager.async_configure(result["flow_id"], chosen)
        self.assertEqual((result["type"], result["reason"]), (FlowResultType.ABORT, "wifi_sent"))
        self.assertEqual(self.bridge.command_runs[-1], (HOST, "change_wifi", chosen))
        for key in ("abort.wifi_scan_failed", "error.cannot_connect"):
            self.assertTrue(all((await _translated(
                self.hass, "config_subentries", f"camera.{key}")).values()), key)

    async def test_a_command_the_bridge_refuses_says_why(self):
        cam = await self.owner_camera(commands=["install_firmware", "reboot", "scan_wifi"])
        commands = f"/api/v1/cameras/{HOST}/cloud/commands"
        for command, call in (
                ("reboot", ("button", "press", {"entity_id": self.entity_id(cam, "button", "reboot")}, {})),
                ("install_firmware", ("update", "install",
                                      {"entity_id": self.entity_id(cam, "update", "firmware")}, {})),
                ("scan_wifi", (DOMAIN, "scan_wifi", {"entity_id": self.entity_id(cam, "camera")},
                               {"return_response": True}))):
            with self.subTest(command=command):
                self.bridge.refuse = {("POST", f"{commands}/{command}"): (502, "netvue_unreachable")}
                domain, service, data, kwargs = call
                with self.assertRaises(HomeAssistantError) as raised:
                    await self.call(domain, service, data, **kwargs)
                # Not a mistake of the user: the bridge or Netvue failed.
                self.assertNotIsInstance(raised.exception, ServiceValidationError)
                self.assertEqual((raised.exception.translation_domain, raised.exception.translation_key,
                                  raised.exception.translation_placeholders),
                                 (DOMAIN, "command_failed",
                                  {"error": "Bridge returned HTTP 502: netvue_unreachable"}))
                self.assertIn(("POST", f"{commands}/{command}"), self.bridge.requests)
        self.assertEqual(self.bridge.command_runs, [])
        self.assertTrue(all((await _translated(self.hass, "exceptions", "command_failed.message")).values()))

    async def test_a_command_the_account_does_not_offer_is_not_sent(self):
        cam = await self.owner_camera(commands=["reboot"])
        self.bridge.requests.clear()
        with self.assertRaises(ServiceValidationError) as raised:
            await self.call(DOMAIN, "scan_wifi", {"entity_id": self.entity_id(cam, "camera")},
                            return_response=True)
        self.assertEqual((raised.exception.translation_domain, raised.exception.translation_key,
                          raised.exception.translation_placeholders),
                         (DOMAIN, "command_not_offered", {"camera": "Test"}))
        self.assertEqual(self.bridge.requests, [])
        self.assertTrue(all((await _translated(self.hass, "exceptions", "command_not_offered.message")).values()))


class SharingTests(HassTestCase):
    """A camera's shares, managed from its menu through the account that owns it,
    and a share left from the account it is shared with."""

    async def camera(self, access: str = "owner") -> Camera:
        self.bridge.accounts = [_account()]
        self.bridge.add(HOST, STREAM_NAME, cloud=_cloud(access=access, commands=[]))
        return await self.create_entry(name="Garden")

    async def open_menu(self, cam: Camera, *steps: str):
        """The camera's menu, then each step chosen in turn."""
        manager = self.hass.config_entries.subentries
        result = await manager.async_init((cam.entry.entry_id, "camera"),
                                          context={"source": "reconfigure", "subentry_id": cam.id})
        for step in steps:
            result = await manager.async_configure(result["flow_id"], {"next_step_id": step})
        return result

    async def submit(self, result, values: dict | None = None):
        return await self.hass.config_entries.subentries.async_configure(result["flow_id"], values or {})

    async def test_owner_camera_menu_offers_sharing(self):
        cam = await self.camera()
        result = await self.open_menu(cam)
        self.assertEqual((result["type"], result["menu_options"]), (FlowResultType.MENU, ["camera", "sharing"]))
        for key in ("step.reconfigure.menu_options.sharing", "step.reconfigure.menu_options.leave"):
            self.assertTrue(all((await _translated(self.hass, "config_subentries", f"camera.{key}")).values()), key)
        # A refused account offers neither.
        self.bridge.accounts = [_account(state="authentication_failed")]
        await self.refresh()
        self.assertEqual((await self.open_menu(cam))["step_id"], "camera")

    async def test_shared_camera_menu_offers_leave(self):
        cam = await self.camera("shared")
        result = await self.open_menu(cam)
        self.assertEqual(result["menu_options"], ["camera", "leave"])

    async def test_sharing_menu_lists_shares(self):
        cam = await self.camera()
        self.bridge.shares[HOST] = [{"id": "7001", "user": "guest_b", "enabled": True},
                                    {"id": "7002", "user": "voisin", "enabled": False}]
        result = await self.open_menu(cam, "sharing")
        self.assertEqual((result["type"], result["step_id"]), (FlowResultType.MENU, "sharing"))
        options = result["menu_options"]
        self.assertEqual(list(options), ["share_0", "share_1", "share_add"])
        self.assertEqual(options["share_0"], "guest_b — active")
        self.assertEqual(options["share_1"], "voisin — paused")
        self.assertTrue(options["share_add"])
        self.assertEqual(result["description_placeholders"], {"camera": "Garden", "account": ACCOUNT_EMAIL})
        for key in ("title", "description"):
            self.assertTrue(all((await _translated(self.hass, "config_subentries", f"camera.step.sharing.{key}")).values()))
        self.assertTrue(all((await _translated(self.hass, "selector", "share_menu.options.paused")).values()))

    async def test_pause_and_resume_share(self):
        cam = await self.camera()
        self.bridge.shares[HOST] = [{"id": "7001", "user": "guest_b", "enabled": True}]
        result = await self.open_menu(cam, "sharing", "share_0")
        self.assertEqual((result["step_id"], result["menu_options"]), ("share_active", ["share_pause", "share_stop"]))
        result = await self.submit(result, {"next_step_id": "share_pause"})
        self.assertEqual((result["type"], result["reason"]), (FlowResultType.ABORT, "share_paused"))
        self.assertEqual(self.bridge.share_changes, [(HOST, "PUT", "7001", {"enabled": False})])
        result = await self.open_menu(cam, "sharing", "share_0")
        self.assertEqual((result["step_id"], result["menu_options"]), ("share_paused", ["share_resume", "share_stop"]))
        result = await self.submit(result, {"next_step_id": "share_resume"})
        self.assertEqual(result["reason"], "share_resumed")
        self.assertTrue(self.bridge.shares[HOST][0]["enabled"])
        for key in ("step.share_active.description", "step.share_paused.menu_options.share_resume",
                    "abort.share_paused", "abort.share_resumed"):
            self.assertTrue(all((await _translated(self.hass, "config_subentries", f"camera.{key}")).values()), key)

    async def test_stop_share_asks_first(self):
        cam = await self.camera()
        self.bridge.shares[HOST] = [{"id": "7001", "user": "guest_b", "enabled": True}]
        result = await self.open_menu(cam, "sharing", "share_0", "share_stop")
        self.assertEqual((result["type"], result["step_id"]), (FlowResultType.FORM, "share_stop"))
        self.assertEqual(self.bridge.share_changes, [])
        result = await self.submit(result)
        self.assertEqual((result["type"], result["reason"]), (FlowResultType.ABORT, "share_stopped"))
        self.assertEqual(self.bridge.share_changes, [(HOST, "DELETE", "7001", None)])
        self.assertEqual(self.bridge.shares[HOST], [])

    async def test_add_share(self):
        cam = await self.camera()
        result = await self.open_menu(cam, "sharing", "share_add")
        self.assertEqual((result["type"], result["step_id"]), (FlowResultType.FORM, "share_add"))
        # Spaces only: said under the field, and nothing is sent.
        result = await self.submit(result, {"user": "   "})
        self.assertEqual((result["type"], result["errors"]), (FlowResultType.FORM, {"user": "user_required"}))
        self.assertEqual(self.bridge.share_changes, [])
        for user, error in (("nobody@example.com", "no_such_user"), ("owner_a", "own_account"),
                            ("someone", "user_required")):
            with self.subTest(error=error):
                self.bridge.share_refusal = {"no_such_user": (422, "netvue_no_such_user"),
                                             "own_account": (422, "own_account"),
                                             "user_required": (400, "user_required")}[error]
                result = await self.submit(result, {"user": user})
                self.assertEqual((result["type"], result["errors"]), (FlowResultType.FORM, {"user": error}))
                self.assertTrue(all((await _translated(
                    self.hass, "config_subentries", f"camera.error.{error}")).values()))
        self.bridge.share_refusal = None
        result = await self.submit(result, {"user": " guest@example.com "})
        self.assertEqual((result["type"], result["reason"]), (FlowResultType.ABORT, "share_added"))
        self.assertEqual(result["description_placeholders"], {"camera": "Garden", "user": "guest@example.com"})
        self.assertEqual(self.bridge.share_changes[-1], (HOST, "POST", None, {"user": "guest@example.com"}))
        result = await self.open_menu(cam, "sharing", "share_add")
        self.bridge.share_refusal = (409, "already_shared")
        result = await self.submit(result, {"user": "guest@example.com"})
        self.assertEqual(result["errors"], {"user": "already_shared"})

    async def test_share_gone(self):
        cam = await self.camera()
        self.bridge.shares[HOST] = [{"id": "7001", "user": "guest_b", "enabled": True}]
        result = await self.open_menu(cam, "sharing")
        # Stopped elsewhere (the web page, the app) meanwhile.
        self.bridge.shares[HOST] = []
        result = await self.submit(result, {"next_step_id": "share_0"})
        self.assertEqual((result["type"], result["reason"]), (FlowResultType.ABORT, "share_gone"))
        # Or once its own screen is open: the bridge answers it is gone.
        self.bridge.shares[HOST] = [{"id": "7001", "user": "guest_b", "enabled": True}]
        result = await self.open_menu(cam, "sharing", "share_0")
        self.bridge.shares[HOST] = []
        result = await self.submit(result, {"next_step_id": "share_pause"})
        self.assertEqual((result["type"], result["reason"]), (FlowResultType.ABORT, "share_gone"))

    async def test_sharing_refused_by_the_bridge(self):
        cam = await self.camera()
        self.bridge.share_refusal = (403, "owner_only")
        result = await self.open_menu(cam, "sharing")
        self.assertEqual((result["type"], result["reason"]), (FlowResultType.ABORT, "owner_only"))
        self.bridge.share_refusal = (502, "netvue_unreachable")
        result = await self.open_menu(cam, "sharing")
        self.assertEqual((result["type"], result["reason"]), (FlowResultType.ABORT, "sharing_failed"))
        self.assertIn("netvue_unreachable", result["description_placeholders"]["error"])
        # No account of the bridge has the camera: said in the user's language.
        self.bridge.share_refusal = (404, "camera_not_served")
        result = await self.open_menu(cam, "sharing")
        self.assertEqual((result["type"], result["reason"]), (FlowResultType.ABORT, "camera_not_served"))
        self.assertEqual(result["description_placeholders"], {"camera": "Garden"})
        for reason in ("camera_not_served", "not_shared", "owner_only", "share_gone"):
            self.assertTrue(all((await _translated(
                self.hass, "config_subentries", f"camera.abort.{reason}")).values()), reason)

    async def test_a_failure_the_flow_does_not_know_ends_it_with_the_bridges_reason(self):
        cam = await self.camera()
        for label, steps, values in (("open", ("sharing",), {"next_step_id": "share_0"}),
                                     ("stop", ("sharing", "share_0", "share_stop"), {}),
                                     ("add", ("sharing", "share_add"), {"user": "guest@example.com"})):
            with self.subTest(label):
                self.bridge.shares[HOST] = [{"id": "7001", "user": "guest_b", "enabled": True}]
                self.bridge.share_refusal = None
                result = await self.open_menu(cam, *steps)
                # Netvue stops answering once the screen is open.
                self.bridge.share_refusal = (502, "netvue_unreachable")
                result = await self.submit(result, values)
                self.assertEqual((result["type"], result["reason"]), (FlowResultType.ABORT, "sharing_failed"))
                self.assertEqual(result["description_placeholders"],
                                 {"error": "Bridge returned HTTP 502: netvue_unreachable"})
        self.assertEqual(self.bridge.share_changes, [])
        self.assertTrue(all((await _translated(
            self.hass, "config_subentries", "camera.abort.sharing_failed")).values()))

    async def test_leave_refused_by_the_bridge(self):
        cam = await self.camera("shared")
        for refusal, reason in (((404, "camera_not_served"), "camera_not_served"), ((409, "not_shared"), "not_shared")):
            with self.subTest(reason=reason):
                self.bridge.share_refusal = refusal
                refused = await self.submit(await self.open_menu(cam, "leave"))
                self.assertEqual((refused["type"], refused["reason"]), (FlowResultType.ABORT, reason))
        self.assertEqual(self.bridge.share_changes, [])

    async def test_leave_share(self):
        cam = await self.camera("shared")
        result = await self.open_menu(cam, "leave")
        self.assertEqual((result["type"], result["step_id"]), (FlowResultType.FORM, "leave"))
        self.assertEqual(result["description_placeholders"], {"camera": "Garden", "account": ACCOUNT_EMAIL})
        self.assertEqual(self.bridge.share_changes, [])
        result = await self.submit(result)
        self.assertEqual((result["type"], result["reason"]), (FlowResultType.ABORT, "share_left"))
        self.assertEqual(self.bridge.share_changes, [(HOST, "LEAVE", None, None)])
        # The camera's Netvue part is gone; its live view stays.
        self.assertEqual((await self.open_menu(cam))["step_id"], "camera")
        for key in ("step.leave.title", "step.leave.description", "abort.share_left"):
            self.assertTrue(all((await _translated(self.hass, "config_subentries", f"camera.{key}")).values()), key)


class CloudSettingTests(HassTestCase):
    """Camera settings of the Netvue app, read and changed through the bridge."""

    async def owner_camera(self, settings: dict | None = None) -> Camera:
        self.bridge.accounts = [_account()]
        self.bridge.add(HOST, STREAM_NAME, cloud=_cloud(
            settings=_settings() if settings is None else settings))
        return await self.create_entry()

    async def call(self, domain: str, service: str, data: dict) -> None:
        await self.hass.services.async_call(domain, service, data, blocking=True)
        await self.hass.async_block_till_done()

    def netvue_entities(self, cam: Camera) -> set[tuple[str, str]]:
        """The camera's entities in the registry, by domain and key."""
        return {(entry.domain, entry.unique_id.removeprefix(f"{cam.id}_"))
                for entry in er.async_entries_for_config_entry(er.async_get(self.hass), cam.entry.entry_id)
                if entry.config_subentry_id == cam.id}

    async def reload(self, cam: Camera) -> None:
        await self.hass.config_entries.async_reload(cam.entry.entry_id)
        await self.hass.async_block_till_done(wait_background_tasks=True)

    async def test_netvue_entities_go_with_what_the_account_no_longer_offers(self):
        cam = await self.owner_camera()
        settings = {("switch", "status_light"), ("number", "speaker_volume"), ("select", "codec"),
                    ("select", "alert_pause"), ("text", "name")}
        cloud = settings | {("button", "reboot"), ("update", "firmware"), ("sensor", "wifi_signal"),
                            ("sensor", "cloud_settings")}
        before = self.netvue_entities(cam)
        self.assertLessEqual(cloud, before)
        camera = self.bridge.cameras[HOST]
        # The bridge restarted and has not read Netvue yet, or Netvue does not
        # answer: nothing says the entities are gone, and they keep their ids.
        kept = camera.pop("cloud")
        await self.reload(cam)
        self.assertEqual(self.netvue_entities(cam), before)
        # Shared now: the owner's settings and commands are no longer offered.
        camera["cloud"] = {**kept, "access": "shared", "settings": {}, "commands": []}
        await self.reload(cam)
        self.assertEqual(self.netvue_entities(cam), before - settings - {("button", "reboot")})
        # No Netvue account on the bridge any more: no Netvue entity is provided.
        del camera["cloud"]
        self.bridge.accounts = []
        await self.reload(cam)
        self.assertEqual(self.netvue_entities(cam), before - cloud)

    async def test_switch_writes_one_setting(self):
        cam = await self.owner_camera()
        entity_id = self.entity_id(cam, "switch", "status_light")
        self.assertEqual(er.async_get(self.hass).async_get(entity_id).entity_category,
                         EntityCategory.CONFIG)
        self.assertEqual(self.hass.states.get(entity_id).state, "on")
        await self.call("switch", "turn_off", {"entity_id": entity_id})
        self.assertEqual(self.bridge.setting_writes, [(HOST, "status_light", {"value": False})])
        self.assertEqual(self.hass.states.get(entity_id).state, "off")
        # The cloud refused or did not answer: the error says so, nothing changes.
        self.bridge.status_override, self.bridge.error = 502, "netvue_unreachable"
        with self.assertRaises(HomeAssistantError) as raised:
            await self.call("switch", "turn_on", {"entity_id": entity_id})
        self.assertEqual(raised.exception.translation_key, "setting_failed")
        self.assertIn("netvue_unreachable", raised.exception.translation_placeholders["error"])
        self.assertTrue(all((await _translated(
            self.hass, "exceptions", "setting_failed.message")).values()))

    async def test_filter_needs_a_category(self):
        settings = _settings()
        settings["alert_all_motion"] = {"kind": "switch", "value": True, "writable": True}
        cam = await self.owner_camera(settings)
        entity_id = self.entity_id(cam, "switch", "alert_all_motion")
        # The bridge refuses filtering with no category, as the Netvue app does:
        # the error says what to do, not that the value is wrong.
        self.bridge.status_override, self.bridge.error = 400, "category_needed"
        with self.assertRaises(ServiceValidationError) as raised:
            await self.call("switch", "turn_off", {"entity_id": entity_id})
        self.assertEqual(raised.exception.translation_key, "category_needed")
        self.assertTrue(all((await _translated(
            self.hass, "exceptions", "category_needed.message")).values()))

    async def test_number_bounds_from_bridge(self):
        settings = _settings()
        settings["speaker_volume"].update(min=10, max=90)
        cam = await self.owner_camera(settings)
        state = self.state(cam, "number", "speaker_volume")
        self.assertEqual(state.state, "40")
        self.assertEqual((state.attributes["min"], state.attributes["max"], state.attributes["step"]),
                         (10, 90, 1))
        await self.call("number", "set_value", {"entity_id": state.entity_id, "value": 55})
        # A whole number, as the bridge wants it, not 55.0.
        self.assertEqual(self.bridge.setting_writes, [(HOST, "speaker_volume", {"value": 55})])
        self.assertIs(type(self.bridge.setting_writes[0][2]["value"]), int)
        self.assertEqual(self.state(cam, "number", "speaker_volume").state, "55")
        # A second change right after shows at once, not after a delayed read.
        await self.call("number", "set_value", {"entity_id": state.entity_id, "value": 60})
        self.assertEqual(self.state(cam, "number", "speaker_volume").state, "60")

    async def test_the_chime_duration_is_a_duration_in_seconds(self):
        settings = _settings()
        settings["chime_duration"] = {"kind": "number", "value": 10, "min": 1, "max": 30, "writable": True}
        cam = await self.owner_camera(settings)
        duration = self.state(cam, "number", "chime_duration")
        self.assertEqual((duration.state, duration.attributes[ATTR_DEVICE_CLASS],
                          duration.attributes[ATTR_UNIT_OF_MEASUREMENT]),
                         ("10", NumberDeviceClass.DURATION, UnitOfTime.SECONDS))
        # The other numbers are levels, as in the Netvue app: neither a class nor a unit.
        volume = self.state(cam, "number", "speaker_volume")
        self.assertNotIn(ATTR_DEVICE_CLASS, volume.attributes)
        self.assertNotIn(ATTR_UNIT_OF_MEASUREMENT, volume.attributes)
        self.assertTrue(all((await _translated(self.hass, "entity", "number.chime_duration.name")).values()))

    async def test_select_codec_options(self):
        cam = await self.owner_camera()
        state = self.state(cam, "select", "codec")
        self.assertEqual((state.state, state.attributes["options"]), ("h264", ["h264", "h265"]))
        # H.265 is offered, and its label warns that the bridge's video stops.
        labels = await _translated(self.hass, "entity", "select.codec.state.h265")
        self.assertIn("H.265", labels["en"])
        self.assertNotEqual(labels["en"], "H.265")
        self.assertNotEqual(labels["fr"], labels["en"])
        await self.call("select", "select_option", {"entity_id": state.entity_id, "option": "h265"})
        self.assertEqual(self.bridge.setting_writes, [(HOST, "codec", {"value": "h265"})])
        # Durations are shown as durations, in both languages.
        state = self.state(cam, "select", "alert_pause")
        self.assertEqual(state.attributes["options"], DURATIONS)
        for option in DURATIONS:
            self.assertTrue(all((await _translated(
                self.hass, "entity", f"select.alert_pause.state.{option}")).values()), option)

    async def test_text_writes_the_name(self):
        cam = await self.owner_camera()
        state = self.state(cam, "text", "name")
        self.assertEqual(state.state, "Entrance")
        await self.call("text", "set_value", {"entity_id": state.entity_id, "value": "Garden"})
        self.assertEqual(self.bridge.setting_writes, [(HOST, "name", {"value": "Garden"})])

    async def test_setting_read_only_or_unavailable(self):
        sleep = {"kind": "switch", "value": False, "writable": True}
        cam = await self.owner_camera({
            "sleep": dict(sleep), "time_zone": {"kind": "text", "value": "Europe/Paris", "writable": False}})
        # A setting the bridge only shows gets no entity, rather than one never available.
        self.assertIsNone(er.async_get(self.hass).async_get_entity_id("text", DOMAIN, f"{cam.id}_time_zone"))
        self.bridge.cameras[HOST]["cloud"]["access"] = "shared"
        await self.refresh()
        self.assertEqual(self.state(cam, "switch", "sleep").state, "off")
        # Owner access lost: a setting no longer offered is unavailable, not off.
        del self.bridge.cameras[HOST]["cloud"]["settings"]["sleep"]
        await self.refresh()
        self.assertEqual(self.state(cam, "switch", "sleep").state, "unavailable")
        # The account no longer connects: nothing can be written.
        self.bridge.cameras[HOST]["cloud"]["settings"]["sleep"] = sleep
        self.bridge.accounts = [_account(state="unreachable")]
        await self.refresh()
        self.assertEqual(self.state(cam, "switch", "sleep").state, "unavailable")
        self.assertEqual(self.bridge.setting_writes, [])

    async def test_set_detection_zones_service(self):
        cam = await self.owner_camera()
        target = {"entity_id": self.entity_id(cam, "camera")}
        await self.call(DOMAIN, "set_detection_zones", {**target, "zones": [1, 12]})
        self.assertEqual(self.bridge.setting_writes, [(HOST, "motion_zones", {"value": [1, 12]})])
        for zones in ([], [0], [13], ["all"]):
            with self.subTest(zones=zones), self.assertRaises(probatio.Invalid):
                await self.call(DOMAIN, "set_detection_zones", {**target, "zones": zones})
        # A camera whose account does not offer the setting: said before any write.
        del self.bridge.cameras[HOST]["cloud"]["settings"]["motion_zones"]
        await self.refresh()
        with self.assertRaises(ServiceValidationError) as raised:
            await self.call(DOMAIN, "set_detection_zones", {**target, "zones": [1]})
        self.assertEqual(raised.exception.translation_key, "setting_not_offered")
        self.assertEqual(len(self.bridge.setting_writes), 1)
        for key in ("name", "description", "fields.zones.name", "fields.zones.description"):
            self.assertTrue(all((await _translated(
                self.hass, "services", f"set_detection_zones.{key}")).values()), key)

    async def test_actions_check_the_users_rights(self):
        cam = await self.owner_camera()
        target = {"entity_id": self.entity_id(cam, "camera"), "zones": [1]}
        # The first user is the owner, who may do anything.
        admin = await self.hass.auth.async_create_user("Admin", group_ids=[GROUP_ID_ADMIN])
        reader = await self.hass.auth.async_create_user("Reader", group_ids=[GROUP_ID_READ_ONLY])
        with self.assertRaises(Unauthorized):
            await self.hass.services.async_call(DOMAIN, "set_detection_zones", target, blocking=True,
                                                context=Context(user_id=reader.id))
        self.assertEqual(self.bridge.setting_writes, [])
        await self.hass.services.async_call(DOMAIN, "set_detection_zones", target, blocking=True,
                                            context=Context(user_id=admin.id))
        self.assertEqual(self.bridge.setting_writes, [(HOST, "motion_zones", {"value": [1]})])

    async def test_set_detection_schedule_service_max_five(self):
        cam = await self.owner_camera()
        target = {"entity_id": self.entity_id(cam, "camera")}
        slot = {"days": ["mon", "fri"], "start": "08:00:00", "end": "18:30"}
        await self.call(DOMAIN, "set_detection_schedule", {**target, "slots": [slot, slot]})
        sent = {"days": ["mon", "fri"], "start": "08:00", "end": "18:30"}
        self.assertEqual(self.bridge.setting_writes[-1],
                         (HOST, "motion_schedule", {"value": [sent, sent]}))
        with self.assertRaises(probatio.Invalid):
            await self.call(DOMAIN, "set_detection_schedule", {**target, "slots": [slot] * 6})
        for bad in ({**slot, "days": []}, {**slot, "days": ["monday"]}, {**slot, "start": "25:00"}):
            with self.subTest(slot=bad), self.assertRaises(probatio.Invalid):
                await self.call(DOMAIN, "set_detection_schedule", {**target, "slots": [bad]})
        # No slot: all day, every day.
        await self.call(DOMAIN, "set_detection_schedule", target)
        self.assertEqual(self.bridge.setting_writes[-1], (HOST, "motion_schedule", {"value": []}))
        self.assertEqual(len(self.bridge.setting_writes), 2)

    async def test_set_sleep_schedule_clear(self):
        cam = await self.owner_camera()
        target = {"entity_id": self.entity_id(cam, "camera")}
        await self.call(DOMAIN, "set_sleep_schedule",
                        {**target, "days": ["sat", "sun"], "start": "23:00", "end": "06:30"})
        self.assertEqual(self.bridge.setting_writes[-1], (HOST, "sleep_schedule", {
            "value": {"days": ["sat", "sun"], "start": "23:00", "end": "06:30"}}))
        await self.call(DOMAIN, "set_sleep_schedule", target)
        self.assertEqual(self.bridge.setting_writes[-1], (HOST, "sleep_schedule", {"value": None}))
        # Half a schedule is refused rather than guessed.
        with self.assertRaises(ServiceValidationError) as raised:
            await self.call(DOMAIN, "set_sleep_schedule", {**target, "days": ["sun"]})
        self.assertEqual(raised.exception.translation_key, "schedule_incomplete")
        # The floodlight's schedule is set the same way.
        await self.call(DOMAIN, "set_floodlight_schedule",
                        {**target, "days": ["mon"], "start": "20:00", "end": "23:00"})
        self.assertEqual(self.bridge.setting_writes[-1], (HOST, "floodlight_schedule", {
            "value": {"days": ["mon"], "start": "20:00", "end": "23:00"}}))
        self.assertEqual(len(self.bridge.setting_writes), 3)

    async def test_cloud_settings_sensor_attributes(self):
        cam = await self.owner_camera()
        entity_id = self.entity_id(cam, "sensor", "cloud_settings")
        self.assertEqual(er.async_get(self.hass).async_get(entity_id).entity_category,
                         EntityCategory.DIAGNOSTIC)
        state = self.hass.states.get(entity_id)
        self.assertEqual(state.state, "owner")
        self.assertEqual({key: state.attributes.get(key) for key in (
            "motion_zones", "motion_schedule", "sleep_schedule", "floodlight_schedule")}, {
            "motion_zones": [1, 2, 3], "motion_schedule": SCHEDULE, "sleep_schedule": SLEEP,
            "floodlight_schedule": None})
        # Settings with an entity of their own are not repeated here.
        self.assertNotIn("status_light", state.attributes)
        self.bridge.cameras[HOST]["cloud"]["access"] = "shared"
        await self.refresh()
        self.assertEqual(self.hass.states.get(entity_id).state, "shared")

    def test_translations_fr_en_complete(self):
        folder = Path(integration.__file__).parent
        strings = json.loads((folder / "strings.json").read_text())
        english = json.loads((folder / "translations/en.json").read_text())
        french = json.loads((folder / "translations/fr.json").read_text())

        def texts(tree: dict, path: str = "") -> dict[str, str]:
            found = {}
            for key, value in tree.items():
                if isinstance(value, dict):
                    found.update(texts(value, f"{path}{key}."))
                else:
                    found[path + key] = value
            return found

        self.assertEqual(strings, english)
        self.assertEqual(sorted(texts(french)), sorted(texts(english)))
        self.assertEqual([key for key, text in texts(french).items() if not text.strip()], [])


class SeveralBridgesTests(HassTestCase):
    """Two bridges in one Home Assistant (#153): each entry talks to its own bridge."""

    async def two_bridges(self) -> tuple[FakeBridge, object]:
        await self.setup_bridge()
        remote = await self.add_bridge()
        return remote, await self.setup_bridge(bridge=remote)

    async def remote_camera(self, remote: FakeBridge, entry, **fields) -> Camera:
        result = await self.camera_flow({"name": "Atelier", "host": OTHER_HOST}, entry=entry)
        self.assertEqual(result["type"], "create_entry", result)
        await self.hass.async_block_till_done(wait_background_tasks=True)
        remote.cameras[OTHER_HOST].update(fields)
        await entry.runtime_data.async_refresh()
        await self.hass.async_block_till_done(wait_background_tasks=True)
        return Camera(entry, next(iter(entry.subentries)))

    async def test_each_bridge_gets_its_own_cameras(self):
        remote, second = await self.two_bridges()
        await self.create_entry(HOST, "Jardin")
        await self.camera_flow({"name": "Atelier", "host": OTHER_HOST}, entry=second)
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual([body["host"] for body in self.bridge.added], [HOST])
        self.assertEqual([body["host"] for body in remote.added], [OTHER_HOST])
        self.assertEqual(list(self.bridge.cameras), [HOST])
        self.assertEqual(list(remote.cameras), [OTHER_HOST])

    async def test_camera_button_goes_to_its_bridge(self):
        remote, second = await self.two_bridges()
        cam = await self.remote_camera(remote, second)
        await self.hass.services.async_call("button", "press", {
            "entity_id": self.entity_id(cam, "button", "restart")}, blocking=True)
        self.assertIn(("POST", f"/api/v1/cameras/{OTHER_HOST}/stop"), remote.requests)
        self.assertNotIn(("POST", f"/api/v1/cameras/{OTHER_HOST}/stop"), self.bridge.requests)

    async def test_action_goes_to_its_bridge(self):
        remote, second = await self.two_bridges()
        remote.accounts = [_account()]
        cam = await self.remote_camera(remote, second, cloud=_cloud(commands=["change_wifi", "scan_wifi"]))
        await self.hass.services.async_call(DOMAIN, "scan_wifi", {
            "entity_id": self.entity_id(cam, "camera")}, blocking=True, return_response=True)
        self.assertEqual(remote.command_runs, [(OTHER_HOST, "scan_wifi", None)])
        self.assertEqual(self.bridge.command_runs, [])

    async def test_an_action_skips_the_cameras_it_cannot_change(self):
        remote, second = await self.two_bridges()
        local = await self.create_entry(HOST, "Jardin")
        self.bridge.accounts = [_account()]
        self.bridge.cameras[HOST]["cloud"] = _cloud(settings=_settings())
        await self.refresh()
        remote.accounts = [_account()]
        away = await self.remote_camera(remote, second, cloud=_cloud(settings=_settings()))
        ours, unloaded = self.entity_id(local, "camera"), self.entity_id(away, "camera")
        other = er.async_get(self.hass).async_get_or_create("camera", "other", "front").entity_id
        await self.hass.config_entries.async_unload(second.entry_id)
        await self.hass.async_block_till_done(wait_background_tasks=True)

        async def set_zones(*cameras: str) -> None:
            await self.hass.services.async_call(DOMAIN, "set_detection_zones", {
                "entity_id": list(cameras), "zones": [1]}, blocking=True)

        # An area or a label targets every camera in it: only Netvue Bridge's loaded ones act.
        await set_zones(ours, unloaded, other)
        self.assertEqual(self.bridge.setting_writes, [(HOST, "motion_zones", {"value": [1]})])
        for label, cameras in (("another integration", [other]), ("entry not loaded", [unloaded]),
                               ("neither", [other, unloaded])):
            with self.subTest(label), self.assertRaises(ServiceValidationError) as raised:
                await set_zones(*cameras)
            self.assertEqual((raised.exception.translation_domain, raised.exception.translation_key),
                             (DOMAIN, "no_camera"))
        self.assertEqual(len(self.bridge.setting_writes), 1)
        self.assertEqual(remote.setting_writes, [])
        self.assertTrue(all((await _translated(self.hass, "exceptions", "no_camera.message")).values()))

    async def test_same_bridge_twice_aborts(self):
        await self.setup_bridge()
        flow = self.hass.config_entries.flow
        result = await flow.async_init(DOMAIN, context={"source": "user"})
        result = await flow.async_configure(result["flow_id"], {})
        self.assertEqual((result["type"], result["reason"]), ("abort", "already_configured"))
        self.assertTrue(all((await _translated(
            self.hass, "config", "abort.already_configured")).values()))
        self.assertEqual(len(self.hass.config_entries.async_entries(DOMAIN)), 1)

    async def test_title_from_address(self):
        remote, second = await self.two_bridges()
        self.assertEqual(self.bridge_entry.title, "Netvue Bridge")
        self.assertEqual(second.title, "127.0.0.2")

    async def test_old_entry_gets_unique_id(self):
        entry = await self.setup_bridge()
        self.hass.config_entries.async_update_entry(entry, unique_id=None)
        await self.hass.config_entries.async_reload(entry.entry_id)
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertEqual(entry.unique_id, self.bridge.instance_id)

    async def test_bridge_device_info(self):
        remote, second = await self.two_bridges()
        registry = dr.async_get(self.hass)
        local = registry.async_get_device_by_identifier(
            (DOMAIN, f"{self.bridge_entry.entry_id}_bridge"), self.bridge_entry.entry_id)
        other = registry.async_get_device_by_identifier((DOMAIN, f"{second.entry_id}_bridge"), second.entry_id)
        self.assertEqual((local.name, local.model, local.sw_version), ("Netvue Bridge", "Netvue Bridge", "dev"))
        # Home Assistant knows no local address here: no link.
        self.assertIsNone(local.configuration_url)
        self.assertEqual((other.name, other.configuration_url), ("127.0.0.2", remote.url))

    async def test_bridge_link_on_the_loopback_is_home_assistants_host(self):
        # The user's browser, on a phone say, reaches Home Assistant's host, not its loopback.
        entry = await self.setup_bridge()
        port, api = urlsplit(self.bridge.url).port, self.hass.config.api
        for internal_url, local_ip, use_ssl, link in (
                ("http://192.168.1.5:8123", "127.0.0.1", False, f"http://192.168.1.5:{port}"),
                ("http://[fd00::5]:8123", "127.0.0.1", False, f"http://[fd00::5]:{port}"),
                (None, "192.168.1.6", False, f"http://192.168.1.6:{port}"),
                ("https://192.168.1.5:8123", "127.0.0.1", True, f"http://192.168.1.5:{port}"),
                ("http://localhost:8123", "127.0.0.1", False, None)):
            self.hass.config.internal_url = internal_url
            api.local_ip, api.use_ssl = local_ip, use_ssl
            await entry.runtime_data.async_refresh()
            device = dr.async_get(self.hass).async_get_device_by_identifier(
                (DOMAIN, f"{entry.entry_id}_bridge"), entry.entry_id)
            self.assertEqual(device.configuration_url, link, (internal_url, local_ip, use_ssl))

    async def test_reconfigure_to_another_entrys_bridge_aborts(self):
        remote, second = await self.two_bridges()
        flow = self.hass.config_entries.flow
        result = await flow.async_init(
            DOMAIN, context={"source": "reconfigure", "entry_id": self.bridge_entry.entry_id})
        result = await flow.async_configure(result["flow_id"], {
            "connection": {"url": remote.url, "api_token": remote.api_token}})
        self.assertEqual((result["type"], result["reason"]), ("abort", "already_configured"))
        self.assertNotIn("url", self.bridge_entry.data)

    async def test_bridge_of_another_entry_is_not_taken(self):
        remote, second = await self.two_bridges()
        await self.create_entry(HOST, "Jardin")
        await self.remote_camera(remote, second)
        before = {entry.entry_id: (entry.unique_id, set(entry.subentries))
                  for entry in self.hass.config_entries.async_entries(DOMAIN)}
        # The second entry's address now reaches the first entry's bridge (DHCP).
        remote.instance_id = self.bridge.instance_id
        remote.added.clear()
        coordinator = second.runtime_data
        with patch.object(integration, "async_setup_entry", wraps=integration.async_setup_entry) as setup, \
                self.assertLogs("custom_components.netvue_bridge", "ERROR") as logs:
            await coordinator.async_refresh()
            await self.hass.async_block_till_done(wait_background_tasks=True)
            # Its card says why, by itself: the entry stopped, once, with the message.
            self.assertIs(second.state, ConfigEntryState.SETUP_ERROR)
            self.assertEqual(
                (second.error_reason_translation_key, second.error_reason_translation_placeholders),
                ("bridge_in_other_entry", {"title": "Netvue Bridge"}))
            self.assertTrue(all((await _translated(
                self.hass, "exceptions", "bridge_in_other_entry.message")).values()))
            await self.hass.async_block_till_done(wait_background_tasks=True)
            self.assertEqual(setup.call_count, 1)
        self.assertIn("already in Home Assistant as Netvue Bridge", logs.output[0])
        self.assertFalse(coordinator.last_update_success)
        self.assertEqual(remote.added, [])
        self.assertIs(self.bridge_entry.state, ConfigEntryState.LOADED)
        # So does a load asked by hand.
        await self.hass.config_entries.async_reload(second.entry_id)
        await self.hass.async_block_till_done(wait_background_tasks=True)
        self.assertIs(second.state, ConfigEntryState.SETUP_ERROR)
        self.assertEqual({entry.entry_id: (entry.unique_id, set(entry.subentries))
                          for entry in self.hass.config_entries.async_entries(DOMAIN)}, before)

    async def test_outdated_bridge_issue_is_per_bridge(self):
        remote, second = await self.two_bridges()
        remote.version = {}
        await second.runtime_data.async_refresh()
        await self.refresh()
        issues = ir.async_get(self.hass)
        # Two bridges, two repairs: each names its own.
        self.assertEqual(issues.async_get_issue(
            DOMAIN, f"bridge_outdated_{second.entry_id}").translation_placeholders, {"bridge": "127.0.0.2"})
        self.assertIsNone(issues.async_get_issue(DOMAIN, f"bridge_outdated_{self.bridge_entry.entry_id}"))
