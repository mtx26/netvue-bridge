"""Subentry flow for the Netvue accounts of a bridge."""

import asyncio
from collections.abc import Coroutine
from typing import Any

import voluptuous as vol

from homeassistant.config_entries import ConfigSubentryFlow, SubentryFlowResult
from homeassistant.const import CONF_EMAIL, CONF_PASSWORD

from . import bridge_api
from .bridge_api import BridgeError, async_get_status
from .const import ACCOUNT_ERRORS, RESET_ERRORS
from .schemas import PASSWORD

# A sign-up's refusals, by the bridge's reason: a 400 may also be the bridge's
# missing data volume.
SIGNUP_ERRORS = {"password_rule": "password_rule", "netvue_account_exists": "email_taken",
                 "netvue_signup_refused": "signup_refused",
                 "netvue_login_refused": "login_refused", "netvue_unreachable": "netvue_unreachable"}
CONFIRM = "confirm"


class AccountSubentryFlow(ConfigSubentryFlow):
    """Give the bridge a Netvue account, a new password for one it has, or a
    new account it creates. The bridge keeps it and Home Assistant shows it as
    a device of the bridge: no subentry is made, and only the e-mail is known
    here."""

    # The form sent (login, signup or forgot), its e-mail, and the bridge asking Netvue:
    # the reason the flow ends on, or the refusal the form shows.
    _form: str = ""
    _email: str = ""
    _task: asyncio.Task[str] | None = None

    async def async_step_user(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        return self.async_show_menu(step_id="user", menu_options=["login", "signup", "forgot"],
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

    async def _async_reset(self, email: str) -> str:
        await bridge_api.async_reset_password(
            self.hass, bridge_api.bridge_address(self._get_entry().data), email)
        return "reset_email_sent"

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

    async def async_step_forgot(
        self, user_input: dict[str, Any] | None = None
    ) -> SubentryFlowResult:
        """Netvue e-mails the link to its own page, where the new password is
        chosen; it then comes back through the login form."""
        errors: dict[str, str] = {}
        if user_input is not None:
            self._email = str(user_input.get(CONF_EMAIL, "")).strip()
            return await self._async_ask("forgot", self._async_reset(self._email))
        if (refusal := self._take_refusal()) is not None:
            errors["base"] = RESET_ERRORS.get(refusal.reason or "", "reset_failed")
        return self.async_show_form(
            step_id="forgot", errors=errors,
            data_schema=self.add_suggested_values_to_schema(
                vol.Schema({vol.Required(CONF_EMAIL): str}), {CONF_EMAIL: self._email or None}))
