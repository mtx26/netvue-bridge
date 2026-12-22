"""Bridge entry and its cameras, added as config subentries."""

from collections.abc import Mapping
from typing import Any

import voluptuous as vol

from homeassistant.config_entries import (
    ConfigEntry, ConfigEntryState, ConfigFlow, ConfigFlowResult, ConfigSubentryFlow,
    SubentryFlowResult,
)
from homeassistant.const import CONF_EMAIL, CONF_NAME, CONF_PASSWORD
from homeassistant.core import HomeAssistant, callback
from homeassistant.data_entry_flow import section
from homeassistant.exceptions import HomeAssistantError
from homeassistant.helpers import issue_registry as ir
from homeassistant.helpers.selector import (
    BooleanSelector, ConfigEntrySelector, ConfigEntrySelectorConfig, SelectOptionDict, SelectSelector,
    SelectSelectorConfig, SelectSelectorMode, TextSelector, TextSelectorConfig, TextSelectorType,
)

from . import bridge_api, migration
from .bridge_api import (
    BridgeError, async_add_camera, async_discover_cameras, async_get_status,
    async_update_camera, validate_bridge_url,
)
from .const import (
    BRIDGE_TITLE, CONF_API_TOKEN, CONF_FRIGATE, CONF_FRIGATE_ENTRY, CONF_HOST, CONF_QUALITY,
    CONF_SERIAL, CONF_STREAM_NAME, CONF_URL, DOMAIN, QUALITY_HD, QUALITY_SD, SUBENTRY_CAMERA,
)
from .coordinator import bridge_settings, camera_name
from .frigate import FRIGATE_DOMAIN, ISSUE_FRIGATE_CHOICE, frigate_entries
from .rtsp import stream_name_for_host, stream_name_for_serial, validate_host


_PASSWORD = TextSelector(TextSelectorConfig(type=TextSelectorType.PASSWORD))
# Advanced: a bridge on another host or container, folded away by default.
CONNECTION = "connection"
# The Frigate instance the cameras go to; empty, none.
FRIGATE = "frigate"
# The bridge's Netvue account: sent to the bridge, which keeps it; never stored here.
NETVUE_ACCOUNT = "netvue_account"
REMOVE_ACCOUNT = "remove_account"
_SCHEMA = vol.Schema({
    vol.Optional(CONNECTION): section(vol.Schema({
        vol.Optional(CONF_URL): str,
        vol.Optional(CONF_API_TOKEN): _PASSWORD,
    }), {"collapsed": True}),
    vol.Optional(FRIGATE): section(vol.Schema({
        vol.Optional(CONF_FRIGATE_ENTRY): ConfigEntrySelector(
            ConfigEntrySelectorConfig(integration=FRIGATE_DOMAIN)),
    }), {"collapsed": True}),
    vol.Optional(NETVUE_ACCOUNT): section(vol.Schema({
        vol.Optional(CONF_EMAIL): str,
        vol.Optional(CONF_PASSWORD): _PASSWORD,
        vol.Optional(REMOVE_ACCOUNT, default=False): BooleanSelector(),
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


async def _async_check_input(
    hass: HomeAssistant, user_input: dict[str, Any], stored: Mapping[str, Any] | None = None,
) -> tuple[dict[str, str], str | None]:
    """The entry data to save (the connection and the Frigate instance) and the error key."""
    try:
        connection = _connection(user_input, stored)
    except ValueError:
        return {}, "invalid_connection"
    address = bridge_api.bridge_address(hass, connection)
    try:
        await async_get_status(hass, address)
    except BridgeError as exc:
        return connection, "invalid_auth" if exc.status == 401 else "cannot_connect"
    if error := await _async_send_account(hass, address, user_input.get(NETVUE_ACCOUNT) or {}):
        return connection, error
    return {**connection, CONF_FRIGATE_ENTRY: str(
        (user_input.get(FRIGATE) or {}).get(CONF_FRIGATE_ENTRY) or "")}, None


async def _async_send_account(
    hass: HomeAssistant, address: bridge_api.BridgeAddress, account: Mapping[str, Any],
) -> str | None:
    """Give the bridge the Netvue account typed in, or remove its own; the error key."""
    email, password = str(account.get(CONF_EMAIL, "")).strip(), str(account.get(CONF_PASSWORD, ""))
    try:
        if account.get(REMOVE_ACCOUNT):
            await bridge_api.async_remove_cloud_account(hass, address)
        elif email or password:
            if not (email and password):
                return "netvue_account_incomplete"
            await bridge_api.async_set_cloud_account(hass, email, password, address)
    except BridgeError as exc:
        return {None: "cannot_connect", 422: "netvue_login_refused",
                502: "netvue_unreachable"}.get(exc.status, "netvue_account_failed")
    return None


def _suggested(url: str | None, frigate: str | None) -> dict[str, dict]:
    """The form's values: never the token, which stays out of the page."""
    return {CONNECTION: {CONF_URL: url}, FRIGATE: {CONF_FRIGATE_ENTRY: frigate or None}}


def _typed(user_input: dict[str, Any]) -> dict[str, dict]:
    """The values typed in, shown again with an error."""
    return _suggested((user_input.get(CONNECTION) or {}).get(CONF_URL),
                      (user_input.get(FRIGATE) or {}).get(CONF_FRIGATE_ENTRY))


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
            data, error = await _async_check_input(self.hass, user_input)
            if not error:
                return self.async_create_entry(title=BRIDGE_TITLE, data=data)
            errors["base"] = error
        if user_input is None:
            # The only Frigate instance, if there is one.
            frigate = frigate_entries(self.hass)
            suggested = _suggested(None, frigate[0].entry_id if len(frigate) == 1 else None)
        else:
            suggested = _typed(user_input)
        return self.async_show_form(
            step_id="user", errors=errors,
            data_schema=self.add_suggested_values_to_schema(_SCHEMA, suggested),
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
        suggested = _suggested(entry.data.get(CONF_URL, ""), entry.data.get(CONF_FRIGATE_ENTRY))
        if user_input is not None:
            suggested = _typed(user_input)
            data, error = await _async_check_input(self.hass, user_input, entry.data)
            if not error:
                # The Frigate instance is chosen, even if none.
                ir.async_delete_issue(self.hass, DOMAIN, ISSUE_FRIGATE_CHOICE)
                if bridge_api.bridge_address(self.hass, data).url != bridge_api.bridge_address(
                        self.hass, entry.data).url:
                    # Another bridge: it gets the cameras (see NetvueCoordinator); the
                    # previous one keeps its own.
                    return self._async_save(entry, data)
                # The same bridge: still followed (CONF_BRIDGE_ID).
                return self._async_save(entry, {**entry.data, **data})
            errors["base"] = error
        return self.async_show_form(
            step_id="reconfigure", errors=errors,
            data_schema=self.add_suggested_values_to_schema(_SCHEMA, suggested),
        )

    async def async_step_reauth(self, entry_data: Mapping[str, Any]) -> ConfigFlowResult:
        return await self.async_step_reauth_confirm()

    async def async_step_reauth_confirm(
        self, user_input: dict[str, Any] | None = None
    ) -> ConfigFlowResult:
        """The bridge refused the token: ask for its new one, for the same bridge."""
        entry = self._get_reauth_entry()
        errors = {}
        if user_input is not None:
            data, error = await _async_check_input(self.hass, {CONNECTION: {
                CONF_URL: entry.data.get(CONF_URL, ""),
                CONF_API_TOKEN: user_input.get(CONF_API_TOKEN, "")}}, entry.data)
            if not error:
                updated = {key: value for key, value in entry.data.items()
                           if key != CONF_API_TOKEN}
                if CONF_API_TOKEN in data:
                    updated[CONF_API_TOKEN] = data[CONF_API_TOKEN]
                return self._async_save(entry, updated)
            errors["base"] = error
        return self.async_show_form(
            step_id="reauth_confirm", errors=errors,
            data_schema=vol.Schema({vol.Required(CONF_API_TOKEN): _PASSWORD}),
        )

    def _async_save(self, entry: ConfigEntry, data: Mapping[str, Any]) -> ConfigFlowResult:
        """Save the entry data. A loaded entry reloads through its update listener
        when the connection changes; one that failed to load (refused token,
        unreachable bridge) is loaded again."""
        if entry.state is ConfigEntryState.LOADED:
            return self.async_update_and_abort(entry, data=data)
        return self.async_update_reload_and_abort(entry, data=data)


_QUALITY = SelectSelector(SelectSelectorConfig(
    options=[QUALITY_HD, QUALITY_SD], translation_key=CONF_QUALITY,
    mode=SelectSelectorMode.LIST))


class CameraSubentryFlow(ConfigSubentryFlow):
    """Add a camera found by the bridge's LAN discovery or typed in, or change one."""

    _found: list[str] | None = None
    # Serial number of each camera the LAN search found, by address.
    _serials: dict[str, str | None] = {}
    # The Wi-Fi networks the camera sees, as the bridge lists them.
    _networks: list[dict[str, Any]] = []

    def _frigate_schema(self, default: bool) -> dict:
        """The "Add to Frigate" choice, only with a Frigate instance chosen."""
        if not self._get_entry().data.get(CONF_FRIGATE_ENTRY):
            return {}
        return {vol.Optional(CONF_FRIGATE, default=default): BooleanSelector()}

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

    async def _async_send(self, send, placeholders: dict[str, str]) -> str | None:
        """Error key of a change the bridge refused, its reason in `placeholders`;
        None once the bridge has it."""
        try:
            await send
        except BridgeError as exc:
            if exc.status == 409:
                return "already_configured"
            placeholders["error"] = str(exc)
            return "cannot_connect"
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
        errors, placeholders = {}, {}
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
                    bridge_settings(name)), placeholders)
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
                **self._frigate_schema(True),
            }), user_input or {CONF_HOST: self._found[0] if len(self._found) == 1 else None}),
            description_placeholders=placeholders,
        )

    async def async_step_reconfigure(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        """The camera, or its Wi-Fi network when the bridge's account may change it."""
        coordinator = getattr(self._get_entry(), "runtime_data", None)
        if coordinator is not None and coordinator.cloud_command_offered(
                self._get_reconfigure_subentry().subentry_id, "change_wifi"):
            return self.async_show_menu(step_id="reconfigure", menu_options=["camera", "wifi"])
        return await self.async_step_camera()

    async def async_step_camera(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        subentry = self._get_reconfigure_subentry()
        errors, placeholders = {}, {}
        if user_input is not None:
            name, host, error = self._check(user_input, subentry.subentry_id)
            if not error:
                # The bridge changes the camera in place: the stream, which Frigate
                # reads, stays. The serial number is learnt again: the camera at the
                # address may be another one.
                data = {key: value for key, value in subentry.data.items() if key != CONF_SERIAL}
                data.update({CONF_HOST: host, CONF_QUALITY: user_input[CONF_QUALITY],
                             CONF_FRIGATE: user_input.get(
                                 CONF_FRIGATE, subentry.data.get(CONF_FRIGATE, True))})
                error = await self._async_send(async_update_camera(
                    self.hass, subentry.data[CONF_HOST], data[CONF_STREAM_NAME],
                    {CONF_HOST: host, CONF_QUALITY: data[CONF_QUALITY], **bridge_settings(name)}),
                    placeholders)
            if not error:
                return self.async_update_and_abort(
                    self._get_entry(), subentry, title=name, data=data)
            errors["base"] = error
        return self.async_show_form(
            step_id="camera", errors=errors,
            data_schema=self.add_suggested_values_to_schema(vol.Schema({
                vol.Required(CONF_NAME): str,
                vol.Required(CONF_HOST): str,
                vol.Required(CONF_QUALITY, default=subentry.data.get(CONF_QUALITY, QUALITY_HD)):
                    _QUALITY,
                **self._frigate_schema(subentry.data.get(CONF_FRIGATE, True)),
            }), user_input or {
                # Renamed on its device page, the camera keeps that name.
                CONF_NAME: camera_name(self.hass, self._get_entry(), subentry.subentry_id,
                                       subentry.title),
                CONF_HOST: subentry.data[CONF_HOST]}),
            description_placeholders=placeholders,
        )

    async def async_step_wifi(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        """Move the camera to a network it sees. A form, not an action: Home
        Assistant keeps no flow input, and the bridge keeps no password."""
        coordinator = self._get_entry().runtime_data
        subentry_id = self._get_reconfigure_subentry().subentry_id
        errors, placeholders = {}, {}
        if user_input is None:
            try:
                result = await coordinator.async_run_cloud_command(subentry_id, "scan_wifi")
            except HomeAssistantError as exc:
                return self.async_abort(reason="wifi_scan_failed", description_placeholders={"error": str(exc)})
            self._networks = (result or {}).get("networks") or []
            if not self._networks:
                return self.async_abort(reason="wifi_none")
        else:
            ssid, password = user_input["ssid"], user_input.get(CONF_PASSWORD, "")
            secured = next((network["secured"] for network in self._networks
                            if network["ssid"] == ssid), True)
            if secured and len(password) < 6:
                errors[CONF_PASSWORD] = "wifi_password_short"
            else:
                try:
                    await coordinator.async_run_cloud_command(
                        subentry_id, "change_wifi", {"ssid": ssid, "password": password})
                except HomeAssistantError as exc:
                    placeholders["error"], errors["base"] = str(exc), "cannot_connect"
                else:
                    return self.async_abort(reason="wifi_sent", description_placeholders={"ssid": ssid})
        options = [SelectOptionDict(value=network["ssid"], label=" · ".join(
            [network["ssid"], *([f"{network['signal_dbm']} dBm"] if network.get("signal_dbm") is not None else []),
             *(["🔒"] if network["secured"] else [])])) for network in self._networks]
        return self.async_show_form(
            step_id="wifi", errors=errors, description_placeholders=placeholders,
            data_schema=self.add_suggested_values_to_schema(vol.Schema({
                vol.Required("ssid"): SelectSelector(SelectSelectorConfig(
                    options=options, mode=SelectSelectorMode.LIST)),
                vol.Optional(CONF_PASSWORD, default=""): _PASSWORD,
            }), {"ssid": user_input["ssid"]} if user_input else {}),
        )
