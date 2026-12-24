"""Bridge entry and its cameras, added as config subentries."""

import asyncio
import re
from base64 import b64encode
from collections.abc import Coroutine, Iterable, Mapping
from typing import Any
from urllib.parse import urlsplit

import voluptuous as vol

from homeassistant.components.file_upload import process_uploaded_file
from homeassistant.config_entries import (
    ConfigEntry, ConfigEntryState, ConfigFlow, ConfigFlowResult, ConfigSubentryFlow,
    SubentryFlowResult,
)
from homeassistant.const import CONF_EMAIL, CONF_NAME, CONF_PASSWORD, STATE_UNAVAILABLE, STATE_UNKNOWN
from homeassistant.core import HomeAssistant, callback
from homeassistant.data_entry_flow import section
from homeassistant.exceptions import HomeAssistantError
from homeassistant.helpers import entity_registry as er, issue_registry as ir
from homeassistant.helpers.service_info.hassio import HassioServiceInfo
from homeassistant.helpers.service_info.zeroconf import ZeroconfServiceInfo
from homeassistant.helpers.selector import (
    BooleanSelector, ConfigEntrySelector, ConfigEntrySelectorConfig, FileSelector, FileSelectorConfig,
    SelectOptionDict, SelectSelector, SelectSelectorConfig, SelectSelectorMode, TextSelector,
    TextSelectorConfig, TextSelectorType,
)
from homeassistant.helpers.translation import async_get_translations

from . import bridge_api
from .bridge_api import (
    BridgeError, async_add_camera, async_get_status, async_search_cameras,
    async_update_camera, validate_bridge_url,
)
from .const import (
    BRIDGE_TITLE, CONF_API_TOKEN, CONF_FRIGATE, CONF_FRIGATE_ENTRY, CONF_HOST, CONF_QUALITY,
    CONF_SERIAL, CONF_STREAM_NAME, CONF_URL, DOMAIN, QUALITY_HD, QUALITY_SD, SUBENTRY_ACCOUNT, SUBENTRY_CAMERA,
)
from .coordinator import bridge_settings, camera_name
from .frigate import FRIGATE_DOMAIN, ISSUE_FRIGATE_CHOICE, async_forget_frigate, frigate_entries
from .rtsp import is_relay_host, stream_name_for_host, stream_name_for_serial, validate_host


PASSWORD = TextSelector(TextSelectorConfig(type=TextSelectorType.PASSWORD))
# Error keys of an account the bridge did not take, by its status.
ACCOUNT_ERRORS = {422: "login_refused", 502: "netvue_unreachable"}
# A sign-up's refusals, by the bridge's reason: a 400 may also be the bridge's
# missing data volume.
SIGNUP_ERRORS = {"password_rule": "password_rule", "netvue_account_exists": "email_taken",
                 "netvue_signup_refused": "signup_refused",
                 "netvue_login_refused": "login_refused", "netvue_unreachable": "netvue_unreachable"}
CONFIRM = "confirm"
# A share's refusals shown under the user field, by the bridge's reason.
SHARE_ERRORS = {"netvue_no_such_user": "no_such_user", "already_shared": "already_shared",
                "own_account": "own_account", "user_required": "user_required"}
# A sharing refusal that ends the flow with its own text, by the bridge's reason.
SHARE_ABORTS = {"owner_only": "owner_only", "unknown_share": "share_gone",
                "camera_not_served": "camera_not_served", "not_shared": "not_shared"}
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
    return BRIDGE_TITLE if host is None or host in bridge_api.LOOPBACK_HOSTS else host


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
        if config.get("host") not in bridge_api.LOOPBACK_HOSTS:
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


_QUALITY = SelectSelector(SelectSelectorConfig(
    options=[QUALITY_HD, QUALITY_SD], translation_key=CONF_QUALITY,
    mode=SelectSelectorMode.LIST))
# A camera's settings by how the bridge knows it: on the local network, and
# through a Netvue account, where the relay carries one quality.
LOCAL = "local"
# ONLINE alone for a camera only an account lists; ONLINE_TOO next to LOCAL,
# where the form also says when the bridge goes through the cloud.
ONLINE = "online"
ONLINE_TOO = "online_too"
# Not a key of the subentry: the bridge keeps it.
RELAY_QUALITY = "relay_quality"
_RELAY_QUALITY = SelectSelector(SelectSelectorConfig(
    options=[QUALITY_HD, QUALITY_SD], translation_key=RELAY_QUALITY,
    mode=SelectSelectorMode.LIST))
# A new camera: its label's serial number, from a photo or typed (the bridge's
# rule: letters and digits; a Vigil's label has 16 digits), how it joins the
# network, and its Wi-Fi, which only the QR code the camera reads holds. The
# frontend has no QR scanner for forms; iOS sends a photo as JPEG for this filter.
LABEL_PHOTO = "label_photo"
SERIAL = "serial"
# The Netvue account that receives a new camera, among several.
ACCOUNT = "account"
_SERIAL = re.compile(r"[0-9A-Za-z]{1,32}")
_LABEL_PHOTO = FileSelector(FileSelectorConfig(accept="image/jpeg,image/png"))
LINK = "link"
WIFI_SSID = "wifi_ssid"
WIFI_PASSWORD = "wifi_password"
_LINK = SelectSelector(SelectSelectorConfig(
    options=["wifi", "wired"], translation_key=LINK, mode=SelectSelectorMode.LIST))
# The languages the camera speaks; any other is sent empty, as the Netvue app does.
_QR_LANGUAGES = {"en", "zh", "de", "es", "fr", "it", "ja", "pt", "ru"}


def _wifi_names(hass: HomeAssistant, status: bridge_api.BridgeStatus) -> list[str]:
    """The networks to suggest: the bridge's cameras' first, then the phones' of the
    Home Assistant app (Android's Wi-Fi connection sensor, iOS's SSID sensor, under
    their usual entity IDs), without duplicates."""
    names = []
    for camera in status.cameras.values():
        metadata = camera.get("metadata")
        names.append(metadata.get("wifi_ssid") if isinstance(metadata, dict) else None)
    registry = er.async_get(hass)
    names += [state.state for state in hass.states.async_all("sensor")
              if state.entity_id.endswith(("_wifi_connection", "_ssid"))
              and (entity := registry.async_get(state.entity_id)) and entity.platform == "mobile_app"
              and state.state not in (STATE_UNKNOWN, STATE_UNAVAILABLE, "<not connected>", "Not Connected")]
    return list(dict.fromkeys(name for name in names if isinstance(name, str) and name))


def _read_upload(hass: HomeAssistant, file_id: str) -> bytes:
    """A file the form uploaded, removed once read (in the executor)."""
    with process_uploaded_file(hass, file_id) as path:
        return path.read_bytes()


class AccountSubentryFlow(ConfigSubentryFlow):
    """Give the bridge a Netvue account, a new password for one it has, or a
    new account it creates. The bridge keeps it and Home Assistant shows it as
    a device of the bridge: no subentry is made, and only the e-mail is known
    here."""

    # The form sent (login or signup), its e-mail, and the bridge asking Netvue:
    # the reason the flow ends on, or the refusal the form shows.
    _form: str = ""
    _email: str = ""
    _task: asyncio.Task[str] | None = None

    async def async_step_user(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        return self.async_show_menu(step_id="user", menu_options=["login", "signup"],
                                    description_placeholders={"bridge": self._get_entry().title})

    async def _async_login(self, email: str, password: str) -> str:
        address = bridge_api.bridge_address(self._get_entry().data)
        known = {account.email.lower() for account in (await async_get_status(self.hass, address)).accounts}
        await bridge_api.async_put_account(self.hass, address, email, password)
        return "account_password_updated" if email.lower() in known else "account_added"

    async def _async_sign_up(self, email: str, password: str) -> str:
        # Netvue's e-mails in Home Assistant's language.
        await bridge_api.async_sign_up(self.hass, bridge_api.bridge_address(self._get_entry().data),
                                       email, password, self.hass.config.language[:2].lower())
        return "account_created"

    async def _async_ask(self, form: str, request: Coroutine[Any, Any, str]) -> SubentryFlowResult:
        """Send the form to the bridge, which asks Netvue."""
        # Not started at once: a request that failed before its first wait would
        # send the form back to itself.
        self._form, self._task = form, self.hass.async_create_task(request, eager_start=False)
        return await self.async_step_netvue()

    def _take_refusal(self) -> BridgeError | None:
        """The bridge's refusal the form is shown again with, once."""
        task, self._task = self._task, None
        try:
            if task is not None:
                task.result()
        except BridgeError as exc:
            return exc
        return None

    async def async_step_netvue(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        """The bridge asks Netvue, 30 s at most; then the account, or the form again.
        A step of its own: Home Assistant tells the frontend that the progress ended
        only when the next step is another one."""
        if not self._task.done():
            return self.async_show_progress(
                step_id="netvue", progress_action=self._form, progress_task=self._task)
        return self.async_show_progress_done(
            next_step_id="done" if self._task.exception() is None else self._form)

    async def async_step_done(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        entry = self._get_entry()
        if (coordinator := getattr(entry, "runtime_data", None)) is not None:
            await coordinator.async_refresh()
        return self.async_abort(reason=self._task.result(),
                                description_placeholders={"email": self._email, "bridge": entry.title})

    async def async_step_login(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        errors: dict[str, str] = {}
        if user_input is not None:
            self._email = str(user_input.get(CONF_EMAIL, "")).strip()
            return await self._async_ask("login", self._async_login(
                self._email, str(user_input.get(CONF_PASSWORD, ""))))
        if (refusal := self._take_refusal()) is not None:
            errors["base"] = ACCOUNT_ERRORS.get(refusal.status, "cannot_connect")
        return self.async_show_form(
            step_id="login", errors=errors,
            data_schema=self.add_suggested_values_to_schema(vol.Schema({
                vol.Required(CONF_EMAIL): str,
                vol.Required(CONF_PASSWORD): PASSWORD,
            }), {CONF_EMAIL: self._email or None}))

    async def async_step_signup(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        errors: dict[str, str] = {}
        if user_input is not None:
            self._email = str(user_input.get(CONF_EMAIL, "")).strip()
            password = str(user_input.get(CONF_PASSWORD, ""))
            if password == user_input.get(CONFIRM):
                return await self._async_ask("signup", self._async_sign_up(self._email, password))
            errors["base"] = "password_mismatch"
        elif (refusal := self._take_refusal()) is not None:
            errors["base"] = SIGNUP_ERRORS.get(refusal.reason or "", "cannot_connect")
        return self.async_show_form(
            step_id="signup", errors=errors,
            data_schema=self.add_suggested_values_to_schema(vol.Schema({
                vol.Required(CONF_EMAIL): str,
                vol.Required(CONF_PASSWORD): PASSWORD,
                vol.Required(CONFIRM): PASSWORD,
            }), {CONF_EMAIL: self._email or None}))


class CameraSubentryFlow(ConfigSubentryFlow):
    """Add a camera found by the bridge's LAN discovery or typed in, or change one."""

    _found: list[str | SelectOptionDict] | None = None
    # Serial number of each camera the LAN search found, by address.
    _serials: dict[str, str | None] = {}
    # The Wi-Fi networks the camera sees, as the bridge lists them.
    _networks: list[dict[str, Any]] = []
    # A new camera: the bridge's status when the setup began, its serial number,
    # what was typed (never the Wi-Fi password), its QR code as Markdown, the
    # address the search found. For every progress step: what the bridge is
    # doing, and the error or abort the next step shows.
    _status: bridge_api.BridgeStatus | None = None
    _account: str = ""
    _serial: str = ""
    _setup: dict[str, Any] = {}
    _qr: str = ""
    _task: asyncio.Task | None = None
    _host: str = ""
    _error: tuple[dict[str, str], dict[str, str]] | None = None
    _abort: tuple[str, dict[str, str]] = ("setup_failed", {})
    # The shares the sharing menu listed, and the one opened.
    _shares: list[bridge_api.Share] = []
    _share: bridge_api.Share | None = None

    @property
    def _address(self) -> bridge_api.BridgeAddress:
        """The bridge of the entry this camera belongs to."""
        return bridge_api.bridge_address(self._get_entry().data)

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

    async def _async_add(self, name: str, host: str, quality: str, frigate: bool,
                         placeholders: dict[str, str]) -> tuple[dict[str, Any], str | None]:
        """Give the bridge the camera: the subentry's data and the error key."""
        data = {CONF_HOST: host, CONF_STREAM_NAME: self._stream_name(host),
                CONF_QUALITY: quality, CONF_FRIGATE: frigate}
        if serial := self._serials.get(host):
            data[CONF_SERIAL] = serial
        # The bridge holds the camera, and Home Assistant follows it.
        return data, await self._async_send(async_add_camera(
            self.hass, self._address, host, data[CONF_STREAM_NAME], quality, bridge_settings(name)),
            placeholders)

    async def async_step_user(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        return self.async_show_menu(step_id="user", menu_options=["installed", "new"])

    async def async_step_installed(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        """A camera already on the network, which the bridge searches for."""
        if self._found is None:
            return await self.async_step_discover()
        errors, placeholders = self._take_error()
        if user_input is not None:
            name, host, error = self._check(user_input)
            if not error:
                data, error = await self._async_add(
                    name, host, user_input[CONF_QUALITY], user_input.get(CONF_FRIGATE, True),
                    placeholders)
            if not error:
                return self.async_create_entry(
                    title=name, unique_id=data[CONF_STREAM_NAME], data=data)
            errors["base"] = error
        return self.async_show_form(
            step_id="installed", errors=errors,
            data_schema=self.add_suggested_values_to_schema(vol.Schema({
                vol.Required(CONF_NAME): str,
                vol.Required(CONF_HOST): SelectSelector(SelectSelectorConfig(
                    options=self._found, custom_value=True,
                    mode=SelectSelectorMode.DROPDOWN)),
                vol.Required(CONF_QUALITY, default=QUALITY_HD): _QUALITY,
                **self._frigate_schema(True),
            }), user_input or {CONF_HOST: self._found[0] if len(self._found) == 1
                                         and isinstance(self._found[0], str) else None}),
            description_placeholders=placeholders,
        )

    async def async_step_discover(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        """The bridge searches the network for cameras, 30 s at most."""
        if self._task is None:
            self._task = self.hass.async_create_task(async_search_cameras(self.hass, self._address))
        if not self._task.done():
            return self.async_show_progress(step_id="discover", progress_action="discover", progress_task=self._task)
        task, self._task = self._task, None
        cameras = self._get_entry().subentries.values()
        configured = {subentry.data[CONF_HOST] for subentry in cameras}
        # A configured camera found at a new address is followed, not added again.
        known = {subentry.data.get(CONF_SERIAL) for subentry in cameras} - {None}
        found: dict[str, str | None] = {}
        relay: dict[str, tuple[str, str]] = {}
        error = None
        try:
            found, relay = task.result()
        except BridgeError:
            error = "discovery_failed"
        self._serials = {**found, **{host: serial for host, (_, serial) in relay.items()}}
        self._found = [host for host, serial in found.items()
                       if host not in configured and serial not in known]
        # Then the accounts' cameras that did not answer on the network,
        # by name: the bridge reads them through the Netvue cloud. A select
        # takes labels for all its options or for none.
        if offered := [SelectOptionDict(value=host, label=f"{name or serial} · Netvue cloud")
                       for host, (name, serial) in relay.items()
                       if host not in configured and serial not in known]:
            self._found = [SelectOptionDict(value=host, label=host) for host in self._found] + offered
        if error or not self._found:
            self._error = ({"base": error or "no_cameras"}, {})
        return self.async_show_progress_done(next_step_id="installed")

    def _take_error(self) -> tuple[dict[str, str], dict[str, str]]:
        """The error a progress step left for the form it went back to."""
        errors, placeholders = self._error or ({}, {})
        self._error = None
        return dict(errors), dict(placeholders)

    async def async_step_new(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        """A new or reset camera: its label's serial number, its network, then the
        bridge finds it on the LAN and binds it to its Netvue account
        (docs/home-assistant.md)."""
        if self._status is None:
            try:
                self._status = await async_get_status(self.hass, self._address)
            except BridgeError as exc:
                return self.async_abort(reason="setup_failed", description_placeholders={"error": str(exc)})
        usable = [account.email for account in self._status.accounts if account.state != "authentication_failed"]
        if not usable:
            return self.async_abort(reason="cloud_login_failed" if self._status.accounts else "cloud_account_needed")
        errors: dict[str, str] = {}
        placeholders: dict[str, str] = {}
        if user_input is not None:
            self._account = user_input.get(ACCOUNT) if user_input.get(ACCOUNT) in usable else usable[0]
            serial = re.sub(r"\s+", "", str(user_input.get(SERIAL) or ""))
            if file_id := user_input.get(LABEL_PHOTO):
                try:
                    photo = await self.hass.async_add_executor_job(_read_upload, self.hass, file_id)
                    self._serial = await bridge_api.async_setup_label(self.hass, self._address, photo)
                except ValueError:
                    errors[LABEL_PHOTO] = "label_unreadable"
                except BridgeError as exc:
                    if exc.reason in ("label_unreadable", "not_a_label", "unsupported_image", "photo_too_large"):
                        errors[LABEL_PHOTO] = exc.reason
                    else:
                        placeholders["error"], errors["base"] = str(exc), "cannot_connect"
            if (not file_id or LABEL_PHOTO in errors) and serial:
                # The serial typed as well stands in for a photo the bridge cannot read.
                if _SERIAL.fullmatch(serial):
                    errors.pop(LABEL_PHOTO, None)
                    self._serial = serial
                else:
                    errors[SERIAL] = "serial_invalid"
            elif not file_id:
                errors["base"] = "label_needed"
            if not errors:
                return await self.async_step_network()
        return self.async_show_form(
            step_id="new", errors=errors, last_step=False, description_placeholders=placeholders,
            data_schema=self.add_suggested_values_to_schema(vol.Schema({
                vol.Optional(LABEL_PHOTO): _LABEL_PHOTO,
                vol.Optional(SERIAL): str,
                # The first added by default, as the bridge would choose.
                **({vol.Required(ACCOUNT, default=usable[0]): SelectSelector(SelectSelectorConfig(
                    options=usable, mode=SelectSelectorMode.DROPDOWN))} if len(usable) > 1 else {}),
            }), {SERIAL: (user_input or {}).get(SERIAL)}),
        )

    async def async_step_network(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        """The new camera's name and network, which its QR code gives it."""
        errors, placeholders = self._take_error()
        names = _wifi_names(self.hass, self._status)
        suggested = {WIFI_SSID: names[0] if names else None, **self._setup}
        if user_input is not None:
            suggested = {key: value for key, value in user_input.items() if key != WIFI_PASSWORD}
            name = str(user_input.get(CONF_NAME, "")).strip()
            wired = user_input[LINK] == "wired"
            ssid, password = str(user_input.get(WIFI_SSID) or ""), str(user_input.get(WIFI_PASSWORD) or "")
            if not name:
                errors[CONF_NAME] = "invalid_name"
            if not wired and not 1 <= len(ssid.encode()) <= 32:
                errors[WIFI_SSID] = "wifi_ssid_invalid"
            if not wired and len(password.encode()) > 63:
                errors[WIFI_PASSWORD] = "wifi_password_long"
            elif not wired and " " in password:
                errors[WIFI_PASSWORD] = "wifi_password_space"  # as the Netvue app
            if not errors:
                self._setup = {**suggested, CONF_NAME: name}
                if wired:
                    return await self.async_step_search()
                language = self.hass.config.language[:2]
                try:
                    image = await bridge_api.async_wifi_qr(
                        self.hass, self._address, ssid, password,
                        language if language in _QR_LANGUAGES else "")
                except BridgeError as exc:
                    placeholders["error"], errors["base"] = str(exc), "cannot_connect"
                else:
                    self._qr = f"![QR](data:image/png;base64,{b64encode(image).decode()})"
                    return await self.async_step_code()
        return self.async_show_form(
            step_id="network", errors=errors, last_step=False,
            description_placeholders={"serial": self._serial, **placeholders},
            data_schema=self.add_suggested_values_to_schema(vol.Schema({
                vol.Required(CONF_NAME): str,
                vol.Required(LINK, default="wifi"): _LINK,
                vol.Optional(WIFI_SSID): SelectSelector(SelectSelectorConfig(
                    options=names, custom_value=True, mode=SelectSelectorMode.DROPDOWN)),
                vol.Optional(WIFI_PASSWORD): PASSWORD,
                vol.Required(CONF_QUALITY, default=QUALITY_HD): _QUALITY,
                **self._frigate_schema(True),
            }), suggested),
        )

    async def async_step_code(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        """The QR code the camera reads; Next once it said "ding-dong"."""
        if user_input is not None:
            return await self.async_step_search()
        errors, placeholders = self._take_error()
        return self.async_show_form(step_id="code", data_schema=vol.Schema({}), errors=errors,
                                    last_step=False, description_placeholders={**placeholders, "qr": self._qr})

    async def async_step_search(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        """The bridge searches for the camera with the label's serial, 2 minutes at most."""
        if self._task is None:
            self._task = self.hass.async_create_task(
                bridge_api.async_setup_search(self.hass, self._address, self._serial))
        if not self._task.done():
            return self.async_show_progress(step_id="search", progress_action="search", progress_task=self._task)
        task, self._task = self._task, None
        wired = self._setup[LINK] == "wired"
        try:
            self._host = task.result()
        except BridgeError as exc:
            if exc.reason == "cloud_account_needed":
                self._abort = ("cloud_account_needed", {})
                return self.async_show_progress_done(next_step_id="failed")
            if exc.reason == "not_found":
                # Back to the network, which the camera may not have joined.
                self._error = ({"base": "none_found_wired" if wired else "none_found"}, {})
                return self.async_show_progress_done(next_step_id="network")
            self._error = ({"base": "cannot_connect"}, {"error": str(exc)})
            return self.async_show_progress_done(next_step_id="network" if wired else "code")
        return self.async_show_progress_done(next_step_id="bind")

    async def async_step_bind(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        """The bridge gives the camera to its Netvue account, in Home Assistant's
        time zone."""
        if self._task is None:
            self._task = self.hass.async_create_task(bridge_api.async_setup_bind(
                self.hass, self._address, self._serial, bridge_settings(self._setup[CONF_NAME])["name"],
                str(self.hass.config.time_zone), self._account))
        if not self._task.done():
            return self.async_show_progress(step_id="bind", progress_action="bind", progress_task=self._task)
        task, self._task = self._task, None
        try:
            self._serials = {self._host: task.result()}
        except BridgeError as exc:
            self._abort = (exc.reason, {}) if exc.reason in (
                "cloud_account_needed", "owned_elsewhere", "binding_refused") \
                else ("setup_failed", {"error": str(exc)})
            return self.async_show_progress_done(next_step_id="failed")
        return self.async_show_progress_done(next_step_id="add")

    async def async_step_add(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        """The bound camera, added as an installed one is."""
        placeholders: dict[str, str] = {}
        name, host, error = self._check({CONF_NAME: self._setup[CONF_NAME], CONF_HOST: self._host})
        if not error:
            data, error = await self._async_add(
                name, host, self._setup[CONF_QUALITY], self._setup.get(CONF_FRIGATE, True), placeholders)
        if error == "already_configured":
            return self.async_abort(reason="bound_already_configured")
        if error:
            return self.async_abort(reason="setup_failed",
                                    description_placeholders={"error": error, **placeholders})
        return self.async_create_entry(title=name, unique_id=data[CONF_STREAM_NAME], data=data)

    async def async_step_failed(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        reason, placeholders = self._abort
        return self.async_abort(reason=reason, description_placeholders=placeholders)

    async def async_step_reconfigure(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        """The camera; with the account the camera goes through, its Wi-Fi network
        when it may change it, and its shares (the owner) or leaving the share."""
        coordinator = getattr(self._get_entry(), "runtime_data", None)
        subentry_id = self._get_reconfigure_subentry().subentry_id
        cloud = coordinator.served_cloud(subentry_id) if coordinator is not None else None
        options = ["camera"]
        if cloud is not None and coordinator.cloud_command_offered(subentry_id, "change_wifi"):
            options.append("wifi")
        if cloud is not None and cloud.access in ("owner", "shared"):
            options.append("sharing" if cloud.access == "owner" else "leave")
        if len(options) == 1:
            return await self.async_step_camera()
        return self.async_show_menu(step_id="reconfigure", menu_options=options)

    async def async_step_camera(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        """The camera's name, then a section for each way the bridge knows it: its
        address and quality on the local network, its quality through the Netvue
        cloud when an account lists it."""
        subentry = self._get_reconfigure_subentry()
        coordinator = getattr(self._get_entry(), "runtime_data", None)
        data = (coordinator.data or {}).get(subentry.subentry_id) if coordinator is not None else None
        session = data.session if data is not None else None
        relay = is_relay_host(subentry.data[CONF_HOST])
        # Without the bridge's own value, the form would write HD over it.
        online = session is not None and (
            relay or coordinator.served_cloud(subentry.subentry_id) is not None)
        errors, placeholders = {}, {}
        if user_input is not None:
            local = user_input.get(LOCAL) or {}
            host = local.get(CONF_HOST, subentry.data[CONF_HOST])
            quality = local.get(CONF_QUALITY, subentry.data.get(CONF_QUALITY, QUALITY_HD))
            name, host, error = self._check({CONF_NAME: user_input.get(CONF_NAME), CONF_HOST: host},
                                            subentry.subentry_id)
            if not error:
                # The bridge changes the camera in place: the stream, which Frigate
                # reads, stays. The serial number is learnt again: the camera at the
                # address may be another one.
                data = {key: value for key, value in subentry.data.items() if key != CONF_SERIAL}
                data.update({CONF_HOST: host, CONF_QUALITY: quality,
                             CONF_FRIGATE: user_input.get(
                                 CONF_FRIGATE, subentry.data.get(CONF_FRIGATE, True))})
                changes = {CONF_HOST: host, CONF_QUALITY: quality, **bridge_settings(name)}
                online_input = user_input.get(ONLINE) or user_input.get(ONLINE_TOO) or {}
                if RELAY_QUALITY in online_input:
                    changes[RELAY_QUALITY] = online_input[RELAY_QUALITY]
                error = await self._async_send(async_update_camera(
                    self.hass, self._address, subentry.data[CONF_HOST], data[CONF_STREAM_NAME],
                    changes), placeholders)
            if not error:
                return self.async_update_and_abort(
                    self._get_entry(), subentry, title=name, data=data)
            errors["base"] = error
        schema: dict = {vol.Required(CONF_NAME): str}
        suggested: dict[str, Any] = {
            # Renamed on its device page, the camera keeps that name.
            CONF_NAME: camera_name(self.hass, self._get_entry(), subentry.subentry_id, subentry.title)}
        if not relay:
            schema[vol.Required(LOCAL)] = section(vol.Schema({
                vol.Required(CONF_HOST): str,
                vol.Required(CONF_QUALITY, default=subentry.data.get(CONF_QUALITY, QUALITY_HD)): _QUALITY,
            }), {"collapsed": False})
            suggested[LOCAL] = {CONF_HOST: subentry.data[CONF_HOST]}
        if online:
            schema[vol.Required(ONLINE if relay else ONLINE_TOO)] = section(vol.Schema({
                vol.Required(RELAY_QUALITY,
                             default=session.relay_quality):
                    _RELAY_QUALITY,
            }), {"collapsed": False})
        schema.update(self._frigate_schema(subentry.data.get(CONF_FRIGATE, True)))
        return self.async_show_form(
            step_id="camera", errors=errors,
            data_schema=self.add_suggested_values_to_schema(vol.Schema(schema), user_input or suggested),
            description_placeholders=placeholders,
        )

    async def async_step_wifi(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        """Move the camera to a network it sees. A form, not an action: Home
        Assistant keeps no flow input, and the bridge keeps no password."""
        if not self._networks:
            return await self.async_step_wifi_scan()
        coordinator = self._get_entry().runtime_data
        subentry_id = self._get_reconfigure_subentry().subentry_id
        errors, placeholders = {}, {}
        if user_input is not None:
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
                vol.Optional(CONF_PASSWORD, default=""): PASSWORD,
            }), {"ssid": user_input["ssid"]} if user_input else {}),
        )

    async def async_step_wifi_scan(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        """The camera lists the networks it sees, 30 s at most."""
        if self._task is None:
            self._task = self.hass.async_create_task(self._get_entry().runtime_data.async_run_cloud_command(
                self._get_reconfigure_subentry().subentry_id, "scan_wifi"))
        if not self._task.done():
            return self.async_show_progress(step_id="wifi_scan", progress_action="wifi_scan", progress_task=self._task)
        task, self._task = self._task, None
        try:
            self._networks = task.result()["networks"]
        except HomeAssistantError as exc:
            self._abort = ("wifi_scan_failed", {"error": str(exc)})
        else:
            if self._networks:
                return self.async_show_progress_done(next_step_id="wifi")
            self._abort = ("wifi_none", {})
        return self.async_show_progress_done(next_step_id="failed")

    def _placeholders(self, **more: str) -> dict[str, str]:
        subentry = self._get_reconfigure_subentry()
        return {"camera": camera_name(self.hass, self._get_entry(), subentry.subentry_id, subentry.title), **more}

    def _camera_host(self) -> str:
        return self._get_reconfigure_subentry().data[CONF_HOST]

    def _account_placeholder(self) -> str:
        cloud = self._get_entry().runtime_data.served_cloud(self._get_reconfigure_subentry().subentry_id)
        return (cloud.account if cloud else None) or ""

    def _share_failed(self, exc: BridgeError) -> SubentryFlowResult:
        if (reason := SHARE_ABORTS.get(exc.reason or "")) is not None:
            return self.async_abort(reason=reason, description_placeholders=self._placeholders())
        return self.async_abort(reason="sharing_failed", description_placeholders={"error": str(exc)})

    async def async_step_sharing(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        """One line per share, which opens its own menu, then a line to add one."""
        try:
            self._shares = await bridge_api.async_get_shares(self.hass, self._address, self._camera_host())
        except BridgeError as exc:
            return self._share_failed(exc)
        # A menu of literal labels: the lines name the invitees.
        labels = await async_get_translations(self.hass, self.hass.config.language, "selector", {DOMAIN})
        label = {key: labels.get(f"component.{DOMAIN}.selector.share_menu.options.{key}", key)
                 for key in ("active", "paused", "add")}
        options = {f"share_{index}": f"{share.user} — {label['active' if share.enabled else 'paused']}"
                   for index, share in enumerate(self._shares)}
        options["share_add"] = label["add"]
        return self.async_show_menu(step_id="sharing", menu_options=options,
                                    description_placeholders=self._placeholders(account=self._account_placeholder()))

    def __getattr__(self, name: str):
        # The sharing menu's step ids share_0, share_1… open the share they name.
        if match := re.fullmatch(r"async_step_share_(\d+)", name):
            return lambda user_input=None: self._async_open_share(int(match[1]))
        raise AttributeError(name)

    async def _async_open_share(self, index: int) -> SubentryFlowResult:
        """The share as the bridge lists it now: it may have been stopped meanwhile."""
        listed = self._shares[index] if index < len(self._shares) else None
        try:
            shares = await bridge_api.async_get_shares(self.hass, self._address, self._camera_host())
        except BridgeError as exc:
            return self._share_failed(exc)
        self._share = next((share for share in shares if listed and share.id == listed.id), None)
        if self._share is None:
            return self.async_abort(reason="share_gone")
        return await self.async_step_share_item()

    async def async_step_share_item(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        share = self._share
        return self.async_show_menu(
            step_id="share_active" if share.enabled else "share_paused",
            menu_options=["share_pause" if share.enabled else "share_resume", "share_stop"],
            description_placeholders=self._placeholders(user=share.user))

    # Home Assistant needs a method for each step id it shows.
    async_step_share_active = async_step_share_paused = async_step_share_item

    async def _async_set_share(self, enabled: bool) -> SubentryFlowResult:
        try:
            await bridge_api.async_set_share(self.hass, self._address, self._camera_host(), self._share.id, enabled)
        except BridgeError as exc:
            return self._share_failed(exc)
        return self.async_abort(reason="share_resumed" if enabled else "share_paused",
                                description_placeholders=self._placeholders(user=self._share.user))

    async def async_step_share_pause(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        return await self._async_set_share(False)

    async def async_step_share_resume(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        return await self._async_set_share(True)

    async def async_step_share_stop(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        """Asked first: the invitee loses the camera, and only a new share gives it back."""
        if user_input is not None:
            try:
                await bridge_api.async_stop_share(self.hass, self._address, self._camera_host(), self._share.id)
            except BridgeError as exc:
                return self._share_failed(exc)
            return self.async_abort(reason="share_stopped",
                                    description_placeholders=self._placeholders(user=self._share.user))
        return self.async_show_form(step_id="share_stop", data_schema=vol.Schema({}),
                                    description_placeholders=self._placeholders(user=self._share.user))

    async def async_step_share_add(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        errors: dict[str, str] = {}
        if user_input is not None:
            user = str(user_input.get("user", "")).strip()
            try:
                if not user:
                    raise BridgeError("No user", reason="user_required")
                await bridge_api.async_add_share(self.hass, self._address, self._camera_host(), user)
            except BridgeError as exc:
                if (error := SHARE_ERRORS.get(exc.reason or "")) is None:
                    return self._share_failed(exc)
                errors["user"] = error
            else:
                return self.async_abort(reason="share_added", description_placeholders=self._placeholders(user=user))
        return self.async_show_form(
            step_id="share_add", errors=errors, description_placeholders=self._placeholders(),
            data_schema=self.add_suggested_values_to_schema(vol.Schema({vol.Required("user"): str}), user_input or {}))

    async def async_step_leave(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        """Asked first: only the owner can share the camera again."""
        placeholders = self._placeholders(account=self._account_placeholder())
        if user_input is not None:
            try:
                await bridge_api.async_leave_share(self.hass, self._address, self._camera_host())
            except BridgeError as exc:
                return self._share_failed(exc)
            await self._get_entry().runtime_data.async_refresh()
            return self.async_abort(reason="share_left", description_placeholders=placeholders)
        return self.async_show_form(step_id="leave", data_schema=vol.Schema({}),
                                    description_placeholders=placeholders)
