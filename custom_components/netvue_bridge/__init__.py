"""Netvue Bridge: Home Assistant side of the local Netvue bridge.

One config entry stands for the bridge; each camera of the bridge is one of its config subentries.
"""

import logging

from homeassistant.config_entries import ConfigEntry
from homeassistant.const import Platform
from homeassistant.core import HomeAssistant
from homeassistant.exceptions import (
    ConfigEntryAuthFailed, ConfigEntryNotReady, HomeAssistantError,
)
from homeassistant.helpers import config_validation as cv
from homeassistant.helpers.device_registry import DeviceEntry
from homeassistant.helpers.typing import ConfigType

from .bridge_api import BridgeError, async_get_status, async_remove_account, bridge_address
from .const import CONF_STREAM_NAME, DOMAIN
from .coordinator import NetvueCoordinator, entry_settings, record_removed_cameras
from .frigate import (
    async_add_to_frigate, async_choose_frigate, async_listen_frigate_start, async_listen_renames,
)
from .migration import (
    MigrationConflict, async_finish as async_finish_migration, without_alerts, without_turn,
)
from .services import async_setup_services

_LOGGER = logging.getLogger(__name__)

CONFIG_SCHEMA = cv.config_entry_only_config_schema(DOMAIN)
PLATFORMS = [Platform.CAMERA, Platform.BINARY_SENSOR, Platform.SENSOR, Platform.BUTTON,
             Platform.UPDATE, Platform.SWITCH, Platform.NUMBER, Platform.SELECT, Platform.TEXT]


async def async_setup(hass: HomeAssistant, config: ConfigType) -> bool:
    # Registered once, without an entry: an action on a camera not loaded says so.
    async_setup_services(hass)
    return True


async def async_setup_entry(hass: HomeAssistant, entry: ConfigEntry) -> None:
    # Options of the phone alerts, removed in 0.23, go at the first setup.
    if (options := without_alerts(entry.options)) != entry.options:
        hass.config_entries.async_update_entry(entry, options=options)
    # So does the TURN key, removed in 0.24.
    if (data := without_turn(entry.data)) != entry.data:
        hass.config_entries.async_update_entry(entry, data=data)
    # And the Frigate instance, chosen since 0.25.
    async_choose_frigate(hass, entry)
    # Before the entities load: they take over those of Netvue Local.
    try:
        await async_finish_migration(hass, entry)
    except (HomeAssistantError, ValueError) as exc:
        _LOGGER.warning("Netvue Local migration not finished: %s", exc)
        conflict = isinstance(exc, MigrationConflict)
        raise ConfigEntryNotReady(
            translation_domain=DOMAIN,
            translation_key="migration_conflict" if conflict else "migration_incomplete",
            translation_placeholders={"error": str(exc) if conflict else type(exc).__name__},
        ) from exc
    # Also while the bridge does not answer: a camera removed meanwhile stays removed.
    record_removed_cameras(hass, entry)
    try:
        await async_get_status(hass, bridge_address(entry.data))
    except BridgeError as exc:
        if exc.status == 401:
            raise ConfigEntryAuthFailed(
                translation_domain=DOMAIN, translation_key="token_refused") from exc
        raise ConfigEntryNotReady(
            translation_domain=DOMAIN, translation_key="bridge_unavailable",
            translation_placeholders={"error": str(exc)},
        ) from exc
    # Before 0.24 a camera was known by its address, which the bridge may now
    # change: by its stream, which never changes.
    for subentry in entry.subentries.values():
        hass.config_entries.async_update_subentry(
            entry, subentry, unique_id=subentry.data[CONF_STREAM_NAME])
    coordinator = entry.runtime_data = NetvueCoordinator(hass, entry)
    # Registered first: a camera added during setup still reloads the entry.
    entry.async_on_unload(entry.add_update_listener(_async_entry_updated))
    await coordinator.async_config_entry_first_refresh()
    # A camera the bridge lost meanwhile lost its subentry in that refresh: no
    # entities for it. Reassigned, as `cameras` belongs to the settings the entry
    # loaded with, whose difference reloads it (see _async_entry_updated).
    coordinator.cameras = {camera_id: camera for camera_id, camera in coordinator.cameras.items()
                           if camera_id in entry.subentries}
    await hass.config_entries.async_forward_entry_setups(entry, PLATFORMS)
    entry.async_create_background_task(
        hass, async_listen_frigate_start(hass, entry), f"{DOMAIN}_frigate_start")
    entry.async_on_unload(async_listen_renames(hass, entry))
    cameras = [entry.subentries[subentry_id] for subentry_id in coordinator.cameras]
    # In the background: Home Assistant does not wait for a slow Frigate to start.
    entry.async_create_background_task(
        hass, async_add_to_frigate(hass, entry, cameras), f"{DOMAIN}_frigate")


async def _async_entry_updated(hass: HomeAssistant, entry: ConfigEntry) -> None:
    # Adding, changing or removing a camera, or changing the connection, reloads the
    # entry; a camera removed in Home Assistant leaves the bridge from that reload on.
    if entry_settings(entry) != entry.runtime_data.settings:
        hass.config_entries.async_schedule_reload(entry.entry_id)


async def async_remove_config_entry_device(
    hass: HomeAssistant, entry: ConfigEntry, device: DeviceEntry
) -> bool:
    """Only the device of a Netvue account can be deleted: the bridge then forgets
    the account. A camera goes with its subentry, the bridge with the entry: Home
    Assistant offers Delete on their devices too, so the refusal says where to go."""
    prefix = f"{entry.entry_id}_account_"
    email = next((key.removeprefix(prefix) for domain, key in device.identifiers
                  if domain == DOMAIN and key.startswith(prefix)), None)
    if email is None:
        raise HomeAssistantError(translation_domain=DOMAIN, translation_key="device_not_removable")
    try:
        await async_remove_account(hass, bridge_address(entry.data), email)
    except BridgeError as exc:
        # Already gone from the bridge: nothing left to forget.
        if exc.status != 404:
            raise HomeAssistantError(
                translation_domain=DOMAIN, translation_key="account_not_removed",
                translation_placeholders={"email": device.name or email, "error": str(exc)},
            ) from exc
    if (coordinator := getattr(entry, "runtime_data", None)) is not None:
        await coordinator.async_request_refresh()
    return True


async def async_unload_entry(hass: HomeAssistant, entry: ConfigEntry) -> None:
    # The bridge keeps its cameras, also when the entry is removed: it holds them.
    await hass.config_entries.async_unload_platforms_or_raise(entry, PLATFORMS)
