"""Fix a Netvue password that Netvue refused: the bridge takes the new one."""

from typing import Any

import voluptuous as vol

from homeassistant.components.repairs import RepairsFlow
from homeassistant.const import CONF_PASSWORD
from homeassistant.core import HomeAssistant
from homeassistant.data_entry_flow import FlowResult

from .bridge_api import BridgeError, async_put_account, async_reset_password, bridge_address
from .const import ACCOUNT_ERRORS, RESET_ERRORS
from .schemas import PASSWORD


class AccountRepairFlow(RepairsFlow):
    """The new password of a refused account of one bridge, known or chosen
    anew on Netvue's page after the e-mail the bridge asks Netvue for."""

    def __init__(self, entry_id: str, email: str) -> None:
        self._entry_id = entry_id
        self._email = email

    async def async_step_init(self, user_input: dict[str, Any] | None = None) -> FlowResult:
        if (entry := self.hass.config_entries.async_get_entry(self._entry_id)) is None:
            return self.async_abort(reason="bridge_removed")
        return self.async_show_menu(
            step_id="init", menu_options=["password", "forgot"],
            description_placeholders={"email": self._email, "bridge": entry.title})

    async def async_step_password(self, user_input: dict[str, Any] | None = None) -> FlowResult:
        return await self._async_password("password", user_input)

    async def async_step_sent(self, user_input: dict[str, Any] | None = None) -> FlowResult:
        """The same form, once Netvue has sent its e-mail."""
        return await self._async_password("sent", user_input)

    async def async_step_forgot(self, user_input: dict[str, Any] | None = None) -> FlowResult:
        if (entry := self.hass.config_entries.async_get_entry(self._entry_id)) is None:
            return self.async_abort(reason="bridge_removed")
        errors: dict[str, str] = {}
        if user_input is not None:
            try:
                await async_reset_password(self.hass, bridge_address(entry.data), self._email)
            except BridgeError as exc:
                errors["base"] = RESET_ERRORS.get(exc.reason or "", "reset_failed")
            else:
                return await self.async_step_sent()
        return self.async_show_form(
            step_id="forgot", errors=errors, data_schema=vol.Schema({}),
            description_placeholders={"email": self._email, "bridge": entry.title})

    async def _async_password(self, step_id: str, user_input: dict[str, Any] | None) -> FlowResult:
        # Home Assistant removes the issue with its entry, not a dialog already open.
        if (entry := self.hass.config_entries.async_get_entry(self._entry_id)) is None:
            return self.async_abort(reason="bridge_removed")
        errors: dict[str, str] = {}
        if user_input is not None:
            try:
                await async_put_account(self.hass, bridge_address(entry.data), self._email,
                                        str(user_input.get(CONF_PASSWORD, "")))
            except BridgeError as exc:
                errors["base"] = ACCOUNT_ERRORS.get(exc.status, "cannot_connect")
            else:
                if (coordinator := getattr(entry, "runtime_data", None)) is not None:
                    await coordinator.async_refresh()
                return self.async_create_entry(data={})
        return self.async_show_form(
            step_id=step_id, errors=errors,
            description_placeholders={"email": self._email, "bridge": entry.title},
            data_schema=vol.Schema({vol.Required(CONF_PASSWORD): PASSWORD}))


async def async_create_fix_flow(
    hass: HomeAssistant, issue_id: str, data: dict[str, str | int | float | None] | None
) -> RepairsFlow:
    return AccountRepairFlow(str((data or {})["entry_id"]), str((data or {})["email"]))
