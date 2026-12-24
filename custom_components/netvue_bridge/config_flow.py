"""Config flow for the Netvue Bridge integration: the bridge entry."""

from collections.abc import Iterable, Mapping
from typing import Any
from urllib.parse import urlsplit

import voluptuous as vol

from homeassistant.config_entries import (
    ConfigEntry, ConfigEntryState, ConfigFlow, ConfigFlowResult, ConfigSubentryFlow,
)
from homeassistant.core import HomeAssistant, callback
from homeassistant.data_entry_flow import section
from homeassistant.helpers import issue_registry as ir
from homeassistant.helpers.service_info.hassio import HassioServiceInfo
from homeassistant.helpers.service_info.zeroconf import ZeroconfServiceInfo
from homeassistant.helpers.selector import ConfigEntrySelector, ConfigEntrySelectorConfig

from . import bridge_api
from .account_flow import AccountSubentryFlow
from .bridge_api import BridgeError, async_get_status, validate_bridge_url
from .camera_flow import CameraSubentryFlow
from .const import (
    BRIDGE_TITLE, CONF_API_TOKEN, CONF_FRIGATE_ENTRY, CONF_URL, DOMAIN, FRIGATE_DOMAIN,
    ISSUE_FRIGATE_CHOICE, LOOPBACK_HOSTS, SUBENTRY_ACCOUNT, SUBENTRY_CAMERA,
)
from .frigate import async_forget_frigate, frigate_entries
from .schemas import PASSWORD

# Advanced: a bridge on another host or container, folded away by default.
CONNECTION = "connection"
# The Frigate instance the cameras go to; empty, none.
FRIGATE = "frigate"
_SCHEMA = vol.Schema({
    vol.Optional(CONNECTION): section(vol.Schema({
        vol.Optional(CONF_URL): str,
        vol.Optional(CONF_API_TOKEN): PASSWORD,
    }), {"collapsed": True}),
    vol.Optional(FRIGATE): section(vol.Schema({
        vol.Optional(CONF_FRIGATE_ENTRY): ConfigEntrySelector(
            ConfigEntrySelectorConfig(integration=FRIGATE_DOMAIN)),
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
    taken: Iterable[str | None] = (),
) -> tuple[dict[str, str], str | None, str | None]:
    """The entry data to save (the connection and the Frigate instance), the error key
    and the bridge's instance id, `taken` when another entry has it."""
    try:
        connection = _connection(user_input, stored)
    except ValueError:
        return {}, "invalid_connection", None
    address = bridge_api.bridge_address(connection)
    try:
        status = await async_get_status(hass, address)
    except BridgeError as exc:
        return connection, "invalid_auth" if exc.status == 401 else "cannot_connect", None
    if status.instance_id is not None and status.instance_id in taken:
        return connection, "already_configured", status.instance_id
    return {**connection, CONF_FRIGATE_ENTRY: str(
        (user_input.get(FRIGATE) or {}).get(CONF_FRIGATE_ENTRY) or "")}, None, status.instance_id


def bridge_title(url: str | None) -> str:
    """The entry's title, which the user may rename: Netvue Bridge for this host's
    bridge, else the host name of its URL."""
    host = urlsplit(url).hostname if url else None
    return BRIDGE_TITLE if host is None or host in LOOPBACK_HOSTS else host


def _suggested(url: str | None, frigate: str | None) -> dict[str, dict]:
    """The form's values: never the token, which stays out of the page."""
    return {CONNECTION: {CONF_URL: url}, FRIGATE: {CONF_FRIGATE_ENTRY: frigate or None}}


def _typed(user_input: dict[str, Any]) -> dict[str, dict]:
    """The values typed in, shown again with an error."""
    return _suggested((user_input.get(CONNECTION) or {}).get(CONF_URL),
                      (user_input.get(FRIGATE) or {}).get(CONF_FRIGATE_ENTRY))


class NetvueConfigFlow(ConfigFlow, domain=DOMAIN):
    VERSION = 2
    MINOR_VERSION = 2
    # Entry data of the bridge that announced itself: the Home Assistant OS app's,
    # or one on the LAN, whose token is still to ask.
    _discovered: dict[str, str] = {}

    @classmethod
    @callback
    def async_get_supported_subentry_types(
        cls, config_entry: ConfigEntry
    ) -> dict[str, type[ConfigSubentryFlow]]:
        return {SUBENTRY_CAMERA: CameraSubentryFlow, SUBENTRY_ACCOUNT: AccountSubentryFlow}

    async def async_step_user(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        entries = self._async_current_entries(include_ignore=False)
        errors = {}
        if user_input is not None:
            data, error, instance_id = await _async_check_input(
                self.hass, user_input, taken={entry.unique_id for entry in entries})
            if error == "already_configured":
                return self.async_abort(reason=error)
            if not error:
                # One entry per bridge, whatever URL reaches it. Its offer
                # waiting under Discovered ends with this entry.
                await self.async_set_unique_id(instance_id, raise_on_progress=False)
                self._abort_if_unique_id_configured()
                return self.async_create_entry(title=bridge_title(data.get(CONF_URL)), data=data)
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

    async def async_step_hassio(self, discovery_info: HassioServiceInfo) -> ConfigFlowResult:
        """The Home Assistant OS app announced its bridge (the Supervisor's
        discovery): offered once it answers, on this host only. A bridge already
        added is not offered again; reached at that same address, it takes the
        token the app now has, and it is never moved to another address."""
        config = discovery_info.config
        if config.get("host") not in LOOPBACK_HOSTS:
            return self.async_abort(reason="cannot_connect")
        url = f"http://{config.get('host')}:{config.get('port')}"
        data, error, instance_id = await _async_check_input(self.hass, {CONNECTION: {
            # This host's bridge is stored without its URL, as when added by hand.
            CONF_URL: "" if url == bridge_api.API_URL else url,
            CONF_API_TOKEN: str(config.get("api_token") or "")}})
        if error or instance_id is None:
            return self.async_abort(reason="cannot_connect")
        await self.async_set_unique_id(instance_id)
        known = self.hass.config_entries.async_entry_for_domain_unique_id(DOMAIN, instance_id)
        same_address = known is not None and (
            bridge_api.bridge_address(known.data).url == bridge_api.bridge_address(data).url)
        updates = {CONF_API_TOKEN: data[CONF_API_TOKEN]} if same_address and CONF_API_TOKEN in data else None
        if updates and known.state is ConfigEntryState.SETUP_ERROR:
            # Failed to load, as on a refused token: it has no update listener.
            return self.async_update_reload_and_abort(
                known, data_updates=updates, reason="already_configured",
                reload_even_if_entry_is_unchanged=False)
        # The entry's own update listener reloads it.
        self._abort_if_unique_id_configured(updates=updates, reload_on_update=False)
        # The Frigate instance is chosen at setup, as for an entry from before the choice.
        self._discovered = {key: value for key, value in data.items() if key != CONF_FRIGATE_ENTRY}
        self.context["title_placeholders"] = {"name": discovery_info.name}
        return await self.async_step_hassio_confirm()

    async def async_step_hassio_confirm(
        self, user_input: dict[str, Any] | None = None
    ) -> ConfigFlowResult:
        if user_input is not None:
            return self.async_create_entry(title=BRIDGE_TITLE, data=self._discovered)
        return self.async_show_form(step_id="hassio_confirm",
                                    description_placeholders=self.context["title_placeholders"])

    async def async_step_zeroconf(self, discovery_info: ZeroconfServiceInfo) -> ConfigFlowResult:
        """A bridge announced itself on the LAN (mDNS, NETVUE_MDNS): offered, its
        token still to type. A bridge already added, or one at the address of an
        entry, is not offered again, and keeps its address: anything on the LAN can announce a bridge's identity,
        and following it would send the stored token there."""
        instance_id = discovery_info.properties.get("instance_id")
        if not isinstance(instance_id, str) or not instance_id or discovery_info.port is None:
            return self.async_abort(reason="cannot_connect")
        await self.async_set_unique_id(instance_id)
        self._abort_if_unique_id_configured()
        host = discovery_info.host
        self._discovered = {CONF_URL: f"http://{f'[{host}]' if ':' in host else host}:{discovery_info.port}"}
        if any(bridge_api.bridge_address(entry.data).url == self._discovered[CONF_URL]
               for entry in self._async_current_entries(include_ignore=False)):
            # The bridge of that entry lost its data, and its identity with it:
            # the entry takes the new one at its next read (the coordinator).
            return self.async_abort(reason="already_configured")
        self.context["title_placeholders"] = {"name": f"{BRIDGE_TITLE} ({host})"}
        return await self.async_step_zeroconf_confirm()

    async def async_step_zeroconf_confirm(
        self, user_input: dict[str, Any] | None = None
    ) -> ConfigFlowResult:
        errors = {}
        if user_input is not None:
            data, error, instance_id = await _async_check_input(self.hass, {CONNECTION: {
                **self._discovered, CONF_API_TOKEN: user_input.get(CONF_API_TOKEN, "")}})
            if not error and instance_id != self.unique_id:
                # Another bridge answers at that address.
                error = "another_bridge"
            if not error:
                return self.async_create_entry(
                    title=bridge_title(data[CONF_URL]),
                    data={key: value for key, value in data.items() if key != CONF_FRIGATE_ENTRY})
            errors["base"] = error
        return self.async_show_form(
            step_id="zeroconf_confirm", errors=errors,
            data_schema=vol.Schema({vol.Required(CONF_API_TOKEN): PASSWORD}),
            description_placeholders={"url": self._discovered[CONF_URL]})

    async def async_step_reconfigure(
        self, user_input: dict[str, Any] | None = None
    ) -> ConfigFlowResult:
        entry = self._get_reconfigure_entry()
        errors = {}
        suggested = _suggested(entry.data.get(CONF_URL, ""), entry.data.get(CONF_FRIGATE_ENTRY))
        if user_input is not None:
            suggested = _typed(user_input)
            data, error, _ = await _async_check_input(
                self.hass, user_input, entry.data,
                taken={other.unique_id for other in self._async_current_entries(include_ignore=False)
                       if other.entry_id != entry.entry_id})
            if error == "already_configured":
                return self.async_abort(reason=error)
            if not error:
                # The Frigate instance is chosen, even if none.
                ir.async_delete_issue(self.hass, DOMAIN, f"{ISSUE_FRIGATE_CHOICE}_{entry.entry_id}")
                if data[CONF_FRIGATE_ENTRY] not in ("", entry.data.get(CONF_FRIGATE_ENTRY)):
                    async_forget_frigate(self.hass, entry)
                if bridge_api.bridge_address(data).url != bridge_api.bridge_address(entry.data).url:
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
            data, error, instance_id = await _async_check_input(self.hass, {CONNECTION: {
                CONF_URL: entry.data.get(CONF_URL, ""),
                CONF_API_TOKEN: user_input.get(CONF_API_TOKEN, "")}}, entry.data)
            if not error and entry.unique_id is not None and instance_id not in (None, entry.unique_id):
                # Another bridge answers at that address: the token is not for it.
                error = "another_bridge"
            if not error:
                updated = {key: value for key, value in entry.data.items()
                           if key != CONF_API_TOKEN}
                if CONF_API_TOKEN in data:
                    updated[CONF_API_TOKEN] = data[CONF_API_TOKEN]
                return self._async_save(entry, updated)
            errors["base"] = error
        return self.async_show_form(
            step_id="reauth_confirm", errors=errors,
            data_schema=vol.Schema({vol.Required(CONF_API_TOKEN): PASSWORD}),
        )

    def _async_save(self, entry: ConfigEntry, data: Mapping[str, Any]) -> ConfigFlowResult:
        """Save the entry data. A loaded entry reloads through its update listener
        when the connection changes; one that failed to load (refused token,
        unreachable bridge) is loaded again."""
        if entry.state is ConfigEntryState.LOADED:
            return self.async_update_and_abort(entry, data=data)
        return self.async_update_reload_and_abort(entry, data=data)
