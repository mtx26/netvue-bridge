"""Test double of the Netvue Local 0.21.0 folder HACS leaves beside Netvue Bridge.

It keeps what matters to the migration: the entry loads and unloads, and its
removal stops the bridge session of each camera still in it, as 0.21.0 does.
"""

from custom_components.netvue_bridge.bridge_api import (
    BridgeError, async_delete_camera, bridge_address,
)


async def async_setup_entry(hass, entry):
    return True


async def async_unload_entry(hass, entry):
    return True


async def async_remove_entry(hass, entry):
    for subentry in entry.subentries.values():
        try:
            await async_delete_camera(hass, subentry.data["host"], bridge_address(hass, entry.data))
        except BridgeError:
            pass
