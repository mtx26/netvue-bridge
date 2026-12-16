"""One-way migration of a Netvue Local entry (domain netvue_local) to Netvue Bridge.

Home Assistant does not move an entry between domains, and an integration
without an entry is not loaded: the user starts the migration by adding Netvue
Bridge, whose flow finds the old entry. Then:

1. a backup of the old entry (but TURN) and of its devices and entities is
   saved (`.storage/netvue_bridge.migration`), and the old entry is unloaded;
2. the flow creates the new entry with the same data (but TURN, see
   without_turn), options (but the phone alerts', see without_alerts) and cameras,
   under the same subentry ids: the camera unique ids do not change;
3. each setup of the new entry, before its entities load, moves what is still
   on the old entry: entities (same entity ids, names and settings), devices
   (same device ids), then removes the old entry. Every step can run again:
   an interrupted migration resumes at the next setup, and only netvue_bridge
   remains at the end. Only the entry the backup names is moved. Restarted
   with the old folder before the migration ended, the old code recreates on
   its entry the entities and devices already moved: these duplicates go.
   Nothing moves when an id is taken by another entry.

The old entry is emptied of its cameras before its removal: an old
netvue_local folder left by HACS would otherwise stop their bridge sessions.
"""

from __future__ import annotations

from collections.abc import Mapping
import logging
from typing import Any

from homeassistant.config_entries import ConfigEntry, ConfigEntryState
from homeassistant.core import HomeAssistant, callback
from homeassistant.exceptions import HomeAssistantError
from homeassistant.helpers import (
    device_registry as dr, entity_registry as er, issue_registry as ir,
)
from homeassistant.helpers.storage import Store

from .const import CONF_HOST, CONF_STREAM_NAME, DOMAIN
from .rtsp import stream_name_for_host

_LOGGER = logging.getLogger(__name__)

OLD_DOMAIN = "netvue_local"
ISSUE_OLD_ENTRY_LEFT = "old_entry_left"
_STORE = f"{DOMAIN}.migration"


class MigrationConflict(HomeAssistantError):
    """An id of the old entry is already taken on netvue_bridge."""


def without_alerts(options: Mapping[str, Any]) -> dict[str, Any]:
    """The options without those of the phone alerts (alert_*), removed in 0.23:
    Frigate's blueprint sends the alerts now."""
    return {key: value for key, value in options.items() if not key.startswith("alert_")}


def without_turn(data: Mapping[str, Any]) -> dict[str, Any]:
    """The entry data without the TURN key (turn_*), removed in 0.24: Home
    Assistant's own ICE servers relay every camera now."""
    return {key: value for key, value in data.items() if not key.startswith("turn_")}


def old_entry(hass: HomeAssistant) -> ConfigEntry | None:
    return next(iter(hass.config_entries.async_entries(OLD_DOMAIN)), None)


async def async_prepare(hass: HomeAssistant, old: ConfigEntry) -> dict[str, Any]:
    """Back up and unload the old entry; return the new entry's creation data."""
    devices = dr.async_entries_for_config_entry(dr.async_get(hass), old.entry_id)
    entities = er.async_entries_for_config_entry(er.async_get(hass), old.entry_id)
    store = Store(hass, 1, _STORE, private=True)
    # A backup of this entry from an earlier, interrupted attempt is kept: it
    # holds the state before any change, but the TURN key, a secret no longer used.
    if _backup_entry_id(await store.async_load()) != old.entry_id:
        await store.async_save({
            "old_entry": {**old.as_dict(), "data": without_turn(old.data)},
            "devices": [{"id": device.id, "identifiers": sorted(map(list, device.identifiers)),
                         "config_subentry_id": device.config_subentry_id,
                         "name_by_user": device.name_by_user,
                         "disabled_by": device.disabled_by} for device in devices],
            "entities": [{"entity_id": item.entity_id, "unique_id": item.unique_id,
                          "platform": item.platform, "device_id": item.device_id,
                          "config_subentry_id": item.config_subentry_id, "name": item.name,
                          "disabled_by": item.disabled_by, "hidden_by": item.hidden_by}
                         for item in entities],
        })
    if old.minor_version < 2:
        async_store_stream_names(hass, old)
    if old.state is ConfigEntryState.LOADED:
        await hass.config_entries.async_unload(old.entry_id)
    return {
        "data": without_turn(old.data),
        "options": without_alerts(old.options),
        "subentries": [{"data": dict(subentry.data), "subentry_id": subentry.subentry_id,
                        "subentry_type": subentry.subentry_type, "title": subentry.title,
                        "unique_id": subentry.unique_id}
                       for subentry in old.subentries.values()],
    }


async def async_finish(hass: HomeAssistant, entry: ConfigEntry) -> None:
    """Move what is left on the old entry to `entry`, then remove the old entry.

    Only for the old entry the backup names, whose cameras `entry` holds: a
    Netvue Bridge entry added beside Netvue Local, or a Netvue Local entry
    added after the migration, gets a repair issue instead.
    """
    if (old := old_entry(hass)) is None:
        ir.async_delete_issue(hass, DOMAIN, ISSUE_OLD_ENTRY_LEFT)
        return
    backup = await Store(hass, 1, _STORE, private=True).async_load()
    if (_backup_entry_id(backup) != old.entry_id
            or not set(old.subentries) <= set(entry.subentries)):
        ir.async_create_issue(
            hass, DOMAIN, ISSUE_OLD_ENTRY_LEFT, is_fixable=False, config_entry_id=entry.entry_id,
            severity=ir.IssueSeverity.WARNING, translation_key=ISSUE_OLD_ENTRY_LEFT)
        return
    if old.state is ConfigEntryState.LOADED:
        await hass.config_entries.async_unload(old.entry_id)
    _drop_duplicates(hass, old.entry_id, entry.entry_id)
    # Entities first: moving a device removes its entities left on the old entry.
    _move_entities(hass, old.entry_id, entry.entry_id)
    _move_devices(hass, old.entry_id, entry.entry_id)
    for subentry_id in list(old.subentries):
        hass.config_entries.async_remove_subentry(old, subentry_id)
    await hass.config_entries.async_remove(old.entry_id)
    issues = ir.async_get(hass)
    for domain, issue_id in list(issues.issues):
        if domain == OLD_DOMAIN or issue_id == f"integration_not_found.{OLD_DOMAIN}":
            issues.async_delete(domain, issue_id)
    ir.async_delete_issue(hass, DOMAIN, ISSUE_OLD_ENTRY_LEFT)
    _LOGGER.info("Netvue Local entry %s migrated to Netvue Bridge", old.entry_id)


def _backup_entry_id(backup: dict | None) -> str | None:
    return backup["old_entry"]["entry_id"] if backup else None


def _bridge_id(old_id: str, new_id: str, value: str) -> str:
    # Only the bridge's own ids carry the entry id; a camera subentry id can
    # equal it (cameras merged in 0.6), so they are matched exactly.
    return new_id + value.removeprefix(old_id) if value.startswith(f"{old_id}_bridge") else value


def _unique_id(old_id: str, new_id: str, item: er.RegistryEntry) -> str:
    return item.unique_id if item.config_subentry_id else _bridge_id(old_id, new_id, item.unique_id)


def _identifiers(old_id: str, new_id: str, device: dr.DeviceEntry) -> set[tuple[str, str]]:
    return {(DOMAIN, _bridge_id(old_id, new_id, value)) if domain == OLD_DOMAIN
            else (domain, value) for domain, value in device.identifiers}


@callback
def _drop_duplicates(hass: HomeAssistant, old_id: str, new_id: str) -> None:
    """Remove from the old entry what `new_id` already holds under the same id,
    recreated by the old code; refuse before any move when another entry holds
    an id: Home Assistant would register the entity twice."""
    entities = er.async_get(hass)
    conflicts = []
    for item in er.async_entries_for_config_entry(entities, old_id):
        taken = entities.async_get_entity_id(item.domain, DOMAIN, _unique_id(old_id, new_id, item))
        if taken and entities.async_get(taken).config_entry_id == new_id:
            entities.async_remove(item.entity_id)
        elif taken:
            conflicts.append(f"{item.entity_id} ({taken})")
    devices = dr.async_get(hass)
    for device in dr.async_entries_for_config_entry(devices, old_id):
        identifiers = _identifiers(old_id, new_id, device)
        if any(devices.async_get_device_by_identifier(identifier, new_id)
               for identifier in identifiers):
            devices.async_remove_device(device.id)
    if conflicts:
        raise MigrationConflict(", ".join(conflicts))


@callback
def _move_devices(hass: HomeAssistant, old_id: str, new_id: str) -> None:
    devices = dr.async_get(hass)
    for device in dr.async_entries_for_config_entry(devices, old_id):
        devices.async_update_device(
            device.id, new_identifiers=_identifiers(old_id, new_id, device), new_config_entry_id=new_id,
            new_config_subentry_id=device.config_subentry_id,
            # Disabled with a disabled old entry: the new entry is enabled.
            disabled_by=(None if device.disabled_by is dr.DeviceEntryDisabler.CONFIG_ENTRY
                         else device.disabled_by))


@callback
def _move_entities(hass: HomeAssistant, old_id: str, new_id: str) -> None:
    entities = er.async_get(hass)
    for item in er.async_entries_for_config_entry(entities, old_id):
        # Home Assistant refuses an unchanged unique id given as a new one.
        unique_id = _unique_id(old_id, new_id, item)
        entities.async_update_entity_platform(
            item.entity_id, DOMAIN, new_config_entry_id=new_id,
            new_config_subentry_id=item.config_subentry_id,
            **({"new_unique_id": unique_id} if unique_id != item.unique_id else {}))
        if item.disabled_by is er.RegistryEntryDisabler.CONFIG_ENTRY:
            entities.async_update_entity(item.entity_id, disabled_by=None)


@callback
def async_store_stream_names(hass: HomeAssistant, entry: ConfigEntry) -> None:
    """Minor version 2: each camera keeps the stream Frigate reads when its address
    changes, named after the address Frigate read ("frigate_host", then dropped).
    While Frigate had not followed an address change, the coordinator restarts
    the bridge session under that name, unless it is named after another
    camera's address: that camera keeps it, and this one takes its own."""
    cameras = list(entry.subentries.values())
    taken = {stream_name_for_host(camera.data[CONF_HOST]) for camera in cameras}
    for camera in cameras:
        name = stream_name_for_host(camera.data[CONF_HOST])
        if (frigate_host := camera.data.get("frigate_host")) is not None:
            read = stream_name_for_host(frigate_host)
            if read not in taken:
                name = read
                taken.add(read)
        data = {key: value for key, value in camera.data.items() if key != "frigate_host"}
        hass.config_entries.async_update_subentry(
            entry, camera, data={**data, CONF_STREAM_NAME: name})
    hass.config_entries.async_update_entry(entry, minor_version=2)
