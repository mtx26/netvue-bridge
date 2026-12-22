"""Actions for the camera settings made of several values, the Netvue detection
zones and schedules, and for the camera's Wi-Fi (docs/home-assistant.md)."""

from collections.abc import Callable, Mapping
from typing import Any

import voluptuous as vol

from homeassistant.auth.permissions.const import POLICY_CONTROL
from homeassistant.components.camera import DOMAIN as CAMERA_DOMAIN
from homeassistant.config_entries import ConfigEntryState
from homeassistant.core import HomeAssistant, ServiceCall, ServiceResponse, SupportsResponse, callback
from homeassistant.exceptions import ServiceValidationError, Unauthorized, UnknownUser
from homeassistant.helpers import config_validation as cv, entity_registry as er, service

from .const import DOMAIN
from .coordinator import NetvueCoordinator

WEEKDAYS = ["sun", "mon", "tue", "wed", "thu", "fri", "sat"]
# The Netvue app's detection grid: 4 columns by 3 rows, cell 1 at the top left,
# numbered row by row (docs/netvue-cloud.md).
ZONE_CELLS = 12
# The periods the app offers in a detection schedule.
MAX_SLOTS = 5


def _clock(value: Any) -> str:
    """HH:MM, as the bridge wants it; Home Assistant's time selector adds seconds."""
    time = cv.time(value)
    return f"{time.hour:02d}:{time.minute:02d}"


_DAYS = vol.All(cv.ensure_list, vol.Length(min=1), [vol.In(WEEKDAYS)])
_SLOT = vol.Schema({vol.Required("days"): _DAYS, vol.Required("start"): _clock,
                    vol.Required("end"): _clock})

ZONES_SCHEMA = cv.make_entity_service_schema({vol.Required("zones"): vol.All(
    cv.ensure_list, vol.Length(min=1),
    [vol.All(vol.Coerce(int), vol.Range(min=1, max=ZONE_CELLS))])})
SCHEDULE_SCHEMA = cv.make_entity_service_schema({vol.Optional("slots", default=list): vol.All(
    cv.ensure_list, vol.Length(max=MAX_SLOTS), [_SLOT])})
SLOT_SCHEMA = cv.make_entity_service_schema({vol.Optional("days"): _DAYS,
                                             vol.Optional("start"): _clock,
                                             vol.Optional("end"): _clock})


WIFI_SCHEMA = cv.make_entity_service_schema({})
CHANGE_WIFI_SCHEMA = cv.make_entity_service_schema({
    vol.Required("ssid"): vol.All(cv.string, vol.Length(min=1, max=32)),
    vol.Optional("password", default=""): cv.string})


def _one_slot(data: Mapping[str, Any]) -> dict | None:
    """One period, or None to remove the schedule; half of one is not guessed."""
    slot = {field: data[field] for field in ("days", "start", "end") if field in data}
    if slot and len(slot) < 3:
        raise ServiceValidationError(translation_domain=DOMAIN, translation_key="schedule_incomplete")
    return slot or None


# Action: its schema, the setting it writes and the value it writes.
SERVICES: dict[str, tuple[vol.Schema, str, Callable[[Mapping[str, Any]], Any]]] = {
    "set_detection_zones": (ZONES_SCHEMA, "motion_zones", lambda data: data["zones"]),
    # No period: all day, every day, as in the app.
    "set_detection_schedule": (SCHEDULE_SCHEMA, "motion_schedule", lambda data: data["slots"]),
    "set_sleep_schedule": (SLOT_SCHEMA, "sleep_schedule", _one_slot),
    "set_floodlight_schedule": (SLOT_SCHEMA, "floodlight_schedule", _one_slot),
}


async def _async_cameras(call: ServiceCall) -> list[tuple[str, NetvueCoordinator, str]]:
    """The integration's cameras the action targets, available or not: one asleep
    has no stream, and Home Assistant's entity actions skip it. As they do, the
    user must be allowed to control each one, checked before any is written."""
    hass, registry = call.hass, er.async_get(call.hass)
    user = None
    if call.context.user_id and (user := await hass.auth.async_get_user(call.context.user_id)) is None:
        raise UnknownUser(context=call.context)
    cameras = []
    for entity_id in sorted(await service.async_extract_entity_ids(call)):
        entity = registry.async_get(entity_id)
        if entity is None or entity.platform != DOMAIN or entity.domain != CAMERA_DOMAIN:
            continue
        if user is not None and not user.permissions.check_entity(entity_id, POLICY_CONTROL):
            raise Unauthorized(context=call.context, entity_id=entity_id, permission=POLICY_CONTROL)
        entry = hass.config_entries.async_get_entry(entity.config_entry_id)
        if entry is not None and entry.state is ConfigEntryState.LOADED:
            cameras.append((entity_id, entry.runtime_data, entity.config_subentry_id))
    if not cameras:
        raise ServiceValidationError(translation_domain=DOMAIN, translation_key="no_camera")
    return cameras


def _handler(key: str, value_of: Callable[[Mapping[str, Any]], Any]):
    async def async_handle(call: ServiceCall) -> None:
        value = value_of(call.data)
        for _, coordinator, subentry_id in await _async_cameras(call):
            await coordinator.async_set_cloud_setting(subentry_id, key, value)
    return async_handle


async def _async_scan_wifi(call: ServiceCall) -> ServiceResponse:
    """The networks each camera sees, by camera entity."""
    return {entity_id: await coordinator.async_run_cloud_command(subentry_id, "scan_wifi")
            for entity_id, coordinator, subentry_id in await _async_cameras(call)}


async def _async_change_wifi(call: ServiceCall) -> None:
    """The password goes to the bridge, then the camera, and is kept by neither."""
    network = {"ssid": call.data["ssid"], "password": call.data["password"]}
    for _, coordinator, subentry_id in await _async_cameras(call):
        await coordinator.async_run_cloud_command(subentry_id, "change_wifi", network)


@callback
def async_setup_services(hass: HomeAssistant) -> None:
    for name, (schema, key, value_of) in SERVICES.items():
        hass.services.async_register(DOMAIN, name, _handler(key, value_of), schema=schema)
    hass.services.async_register(DOMAIN, "scan_wifi", _async_scan_wifi, schema=WIFI_SCHEMA,
                                 supports_response=SupportsResponse.ONLY)
    hass.services.async_register(DOMAIN, "change_wifi", _async_change_wifi, schema=CHANGE_WIFI_SCHEMA)
