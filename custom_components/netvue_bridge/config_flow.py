"""Bridge entry (TURN) and its cameras, added as config subentries."""

from collections.abc import Mapping
from contextlib import suppress
from typing import Any

import voluptuous as vol

from homeassistant.config_entries import (
    ConfigEntry, ConfigFlow, ConfigFlowResult, ConfigSubentryFlow,
    SubentryFlowResult,
)
from homeassistant.const import CONF_NAME
from homeassistant.core import HomeAssistant, callback
from homeassistant.data_entry_flow import section
from homeassistant.helpers.selector import (
    BooleanSelector, SelectSelector, SelectSelectorConfig, SelectSelectorMode, TextSelector,
    TextSelectorConfig, TextSelectorType,
)

from . import bridge_api, migration
from .bridge_api import (
    BridgeAddress, BridgeError, async_add_camera, async_discover_cameras, async_get_status,
    async_set_turn, async_update_camera, validate_bridge_url,
)
from .const import (
    BRIDGE_TITLE, CONF_API_TOKEN, CONF_FRIGATE, CONF_HOST, CONF_QUALITY,
    CONF_SERIAL,
    CONF_STREAM_NAME, CONF_TURN_API_TOKEN, CONF_TURN_KEY_ID, CONF_URL, DOMAIN, QUALITY_HD,
    QUALITY_SD, SUBENTRY_CAMERA,
)
from .coordinator import bridge_settings
from .frigate import bridge_links
from .rtsp import stream_name_for_host, stream_name_for_serial, validate_host
from .turn import async_get_turn_credentials


TURN_GUIDE_URL = "https://github.com/mtx26/netvue-bridge/wiki/acces-distant"
_PASSWORD = TextSelector(TextSelectorConfig(type=TextSelectorType.PASSWORD))
# Advanced: a bridge on another host or container, folded away by default.
CONNECTION = "connection"
_TURN_SCHEMA = vol.Schema({
    vol.Optional(CONF_TURN_KEY_ID): str,
    vol.Optional(CONF_TURN_API_TOKEN): _PASSWORD,
    vol.Optional(CONNECTION): section(vol.Schema({
        vol.Optional(CONF_URL): str,
        vol.Optional(CONF_API_TOKEN): _PASSWORD,
    }), {"collapsed": True}),
})


def _connection(user_input: dict[str, Any], stored: Mapping[str, Any] | None = None
                ) -> dict[str, str]:
    """Entry data of the bridge connection: URL and token, absent for this host's
    bridge. An empty token keeps the stored one, for the same URL only: a token
    never goes to another bridge. Raises ValueError on a bad URL or token."""
    stored = stored or {}
    connection = user_input.get(CONNECTION) or {}
    data = {}
    if url := str(connection.get(CONF_URL, "")).strip():
        data[CONF_URL] = validate_bridge_url(url)
    token = str(connection.get(CONF_API_TOKEN, "")).strip()
    if not token.isprintable():
        raise ValueError("Invalid API token")
    if not token and data.get(CONF_URL) == stored.get(CONF_URL):
        token = stored.get(CONF_API_TOKEN, "")
    if token:
        data[CONF_API_TOKEN] = token
    return data


async def _async_check_bridge(
    hass: HomeAssistant, address: BridgeAddress, key_id: str, api_token: str,
    previous: tuple[str, str] = ("", ""),
) -> str | None:
    """Error key, after sending TURN to the bridge and testing it with Cloudflare.

    On error the bridge gets the previous TURN settings back.
    """
    if bool(key_id) != bool(api_token):
        return "turn_incomplete"
    try:
        await async_get_status(hass, address)
    except BridgeError as exc:
        return "invalid_auth" if exc.status == 401 else "cannot_connect"
    error = None
    try:
        await async_set_turn(hass, key_id, api_token, address)
        if key_id:
            turn = await async_get_turn_credentials(hass, address)
            if turn is None or not turn.usable():
                error = "turn_unavailable"
    except BridgeError as exc:
        error = "turn_invalid" if exc.status == 400 else "cannot_connect"
    if error:
        with suppress(BridgeError):
            await async_set_turn(hass, *previous, address)
    return error


async def _async_check_input(
    hass: HomeAssistant, user_input: dict[str, Any], data: dict[str, str],
    stored: Mapping[str, Any] | None = None, previous: tuple[str, str] = ("", ""),
) -> tuple[dict[str, str], str | None]:
    """The entry data to save (TURN in data, plus the connection) and the error key."""
    try:
        connection = _connection(user_input, stored)
    except ValueError:
        return data, "invalid_connection"
    address = bridge_api.bridge_address(hass, connection)
    if connection.get(CONF_URL) != (stored or {}).get(CONF_URL):
        # The previous TURN settings belong to the previous bridge.
        previous = ("", "")
    error = await _async_check_bridge(
        hass, address, data[CONF_TURN_KEY_ID], data[CONF_TURN_API_TOKEN], previous)
    return {**data, **connection}, error


class NetvueConfigFlow(ConfigFlow, domain=DOMAIN):
    # The versions of Netvue Local entries, which migrate as they are (see
    # migration.py): 2.2 since 0.18, with the camera stream names stored.
    VERSION = 2
    MINOR_VERSION = 2

    @classmethod
    @callback
    def async_get_supported_subentry_types(
        cls, config_entry: ConfigEntry
    ) -> dict[str, type[ConfigSubentryFlow]]:
        return {SUBENTRY_CAMERA: CameraSubentryFlow}

    async def async_step_user(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        if migration.old_entry(self.hass) is not None:
            return await self.async_step_migrate()
        errors = {}
        if user_input is not None:
            data, error = await _async_check_input(self.hass, user_input, {
                CONF_TURN_KEY_ID: user_input.get(CONF_TURN_KEY_ID, "").strip(),
                CONF_TURN_API_TOKEN: user_input.get(CONF_TURN_API_TOKEN, "").strip()})
            if not error:
                return self.async_create_entry(title=BRIDGE_TITLE, data=data)
            errors["base"] = error
        return self.async_show_form(
            step_id="user", errors=errors,
            data_schema=self.add_suggested_values_to_schema(_TURN_SCHEMA, {
                CONF_TURN_KEY_ID: (user_input or {}).get(CONF_TURN_KEY_ID),
                CONNECTION: {CONF_URL: ((user_input or {}).get(CONNECTION) or {}).get(CONF_URL)},
            }),
            description_placeholders={"turn_guide": TURN_GUIDE_URL},
        )

    async def async_step_migrate(
        self, user_input: dict[str, Any] | None = None
    ) -> ConfigFlowResult:
        """Take over the Netvue Local entry, its cameras, devices and entities."""
        if (old := migration.old_entry(self.hass)) is None:
            return self.async_abort(reason="migration_done")
        # Version 1: one entry per camera, merged by Netvue Local from 0.6.
        if old.version != 2:
            return self.async_abort(reason="migration_too_old")
        if user_input is None:
            return self.async_show_form(
                step_id="migrate", description_placeholders={"cameras": str(len(old.subentries))})
        return self.async_create_entry(
            title=BRIDGE_TITLE, **await migration.async_prepare(self.hass, old))

    async def async_step_reconfigure(
        self, user_input: dict[str, Any] | None = None
    ) -> ConfigFlowResult:
        entry = self._get_reconfigure_entry()
        errors = {}
        key_id = entry.data.get(CONF_TURN_KEY_ID, "")
        url = entry.data.get(CONF_URL, "")
        if user_input is not None:
            key_id = user_input.get(CONF_TURN_KEY_ID, "").strip()
            url = (user_input.get(CONNECTION) or {}).get(CONF_URL, "")
            # An empty token keeps the stored one, for the same bridge only, as the
            # API token; an empty key turns TURN off.
            try:
                same_bridge = _connection(user_input).get(CONF_URL) == entry.data.get(CONF_URL)
            except ValueError:
                same_bridge = False  # reported by _async_check_input
            api_token = key_id and (user_input.get(CONF_TURN_API_TOKEN, "").strip()
                                    or same_bridge and entry.data.get(CONF_TURN_API_TOKEN, ""))
            previous = (entry.data.get(CONF_TURN_KEY_ID, ""), entry.data.get(CONF_TURN_API_TOKEN, ""))
            data, error = await _async_check_input(
                self.hass, user_input, {CONF_TURN_KEY_ID: key_id, CONF_TURN_API_TOKEN: api_token},
                entry.data, previous)
            if not error:
                if bridge_api.bridge_address(self.hass, data).url != bridge_api.bridge_address(
                        self.hass, entry.data).url:
                    # Another bridge: it gets the cameras (see NetvueCoordinator); the
                    # previous one keeps its own.
                    return self.async_update_reload_and_abort(entry, data=data)
                # The same bridge: still followed (CONF_BRIDGE_ID).
                return self.async_update_and_abort(entry, data={**entry.data, **data})
            errors["base"] = error
        return self.async_show_form(
            step_id="reconfigure", errors=errors,
            data_schema=self.add_suggested_values_to_schema(
                _TURN_SCHEMA, {CONF_TURN_KEY_ID: key_id, CONNECTION: {CONF_URL: url}}),
            description_placeholders={
                "token": "✓" if entry.data.get(CONF_TURN_API_TOKEN) else "—",
                "api_token": "✓" if entry.data.get(CONF_API_TOKEN) else "—"},
        )


_QUALITY = SelectSelector(SelectSelectorConfig(
    options=[QUALITY_HD, QUALITY_SD], translation_key=CONF_QUALITY,
    mode=SelectSelectorMode.LIST))


class CameraSubentryFlow(ConfigSubentryFlow):
    """Add a camera found by the bridge's LAN discovery or typed in, or change one."""

    _found: list[str] | None = None
    # Serial number of each camera the LAN search found, by address.
    _serials: dict[str, str | None] = {}

    def _check(self, user_input: dict[str, Any], subentry_id: str | None = None):
        """Return (name, host, error key)."""
        name = str(user_input.get(CONF_NAME, "")).strip()
        try:
            host = validate_host(str(user_input.get(CONF_HOST, "")).strip())
        except ValueError:
            return name, None, "invalid_host"
        if not name:
            return name, host, "invalid_name"
        serial = self._serials.get(host)
        if any(subentry.data[CONF_HOST] == host
               or (serial is not None and subentry.data.get(CONF_SERIAL) == serial)
               for other_id, subentry in self._get_entry().subentries.items()
               if other_id != subentry_id):
            return name, host, "already_configured"
        return name, host, None

    async def _async_send(self, send) -> str | None:
        """Error key of a change the bridge refused, None once it has it."""
        try:
            await send
        except BridgeError as exc:
            return "already_configured" if exc.status == 409 else "cannot_connect"
        return None

    def _stream_name(self, host: str) -> str:
        """Named after the serial number, else after the address until it is known."""
        used = {camera.data.get(CONF_STREAM_NAME)
                for camera in self._get_entry().subentries.values()}
        serial = self._serials.get(host)
        name = base = (serial and stream_name_for_serial(serial)) or stream_name_for_host(host)
        suffix = 1
        while name in used:
            suffix += 1
            name = f"{base}_{suffix}"
        return name

    async def async_step_user(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        errors = {}
        if user_input is not None:
            name, host, error = self._check(user_input)
            if not error:
                data = {CONF_HOST: host, CONF_STREAM_NAME: self._stream_name(host),
                        CONF_QUALITY: user_input[CONF_QUALITY],
                        CONF_FRIGATE: user_input.get(CONF_FRIGATE, True)}
                if serial := self._serials.get(host):
                    data[CONF_SERIAL] = serial
                # The bridge holds the camera, and Home Assistant follows it.
                error = await self._async_send(async_add_camera(
                    self.hass, host, data[CONF_STREAM_NAME], data[CONF_QUALITY],
                    bridge_settings(name, data, bridge_links(self._get_entry()))))
            if not error:
                return self.async_create_entry(
                    title=name, unique_id=data[CONF_STREAM_NAME], data=data)
            errors["base"] = error
        if self._found is None:
            cameras = self._get_entry().subentries.values()
            configured = {subentry.data[CONF_HOST] for subentry in cameras}
            # A configured camera found at a new address is followed, not added again.
            known = {subentry.data.get(CONF_SERIAL) for subentry in cameras} - {None}
            try:
                found = self._serials = await async_discover_cameras(self.hass)
            except BridgeError:
                found, errors["base"] = {}, "discovery_failed"
            self._found = [host for host, serial in found.items()
                           if host not in configured and serial not in known]
            if not self._found and not errors:
                errors["base"] = "no_cameras"
        return self.async_show_form(
            step_id="user", errors=errors,
            data_schema=self.add_suggested_values_to_schema(vol.Schema({
                vol.Required(CONF_NAME): str,
                vol.Required(CONF_HOST): SelectSelector(SelectSelectorConfig(
                    options=self._found, custom_value=True,
                    mode=SelectSelectorMode.DROPDOWN)),
                vol.Required(CONF_QUALITY, default=QUALITY_HD): _QUALITY,
                vol.Optional(CONF_FRIGATE, default=True): BooleanSelector(),
            }), user_input or {CONF_HOST: self._found[0] if len(self._found) == 1 else None}),
        )

    async def async_step_reconfigure(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        subentry = self._get_reconfigure_subentry()
        errors = {}
        if user_input is not None:
            name, host, error = self._check(user_input, subentry.subentry_id)
            if not error:
                # The bridge changes the camera in place: the stream and its Frigate
                # link stay. The serial number is learnt again: the camera at the
                # address may be another one.
                data = {key: value for key, value in subentry.data.items() if key != CONF_SERIAL}
                data.update({CONF_HOST: host, CONF_QUALITY: user_input[CONF_QUALITY],
                             CONF_FRIGATE: user_input.get(CONF_FRIGATE, True)})
                error = await self._async_send(async_update_camera(
                    self.hass, subentry.data[CONF_HOST], data[CONF_STREAM_NAME],
                    {CONF_HOST: host, CONF_QUALITY: data[CONF_QUALITY],
                     **bridge_settings(name, data, bridge_links(self._get_entry()))}))
            if not error:
                return self.async_update_and_abort(
                    self._get_entry(), subentry, title=name, data=data)
            errors["base"] = error
        return self.async_show_form(
            step_id="reconfigure", errors=errors,
            data_schema=self.add_suggested_values_to_schema(vol.Schema({
                vol.Required(CONF_NAME): str,
                vol.Required(CONF_HOST): str,
                vol.Required(CONF_QUALITY, default=subentry.data.get(CONF_QUALITY, QUALITY_HD)):
                    _QUALITY,
                vol.Optional(CONF_FRIGATE, default=subentry.data.get(CONF_FRIGATE, True)):
                    BooleanSelector(),
            }), user_input or {CONF_NAME: subentry.title, CONF_HOST: subentry.data[CONF_HOST]}),
        )
