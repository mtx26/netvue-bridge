"""Downloadable diagnostics, without secrets, addresses or serial numbers."""

from dataclasses import asdict
from typing import Any

from homeassistant.components.diagnostics import async_redact_data
from homeassistant.core import HomeAssistant

from .const import CONF_HOST
from .coordinator import NetvueConfigEntry

# "account" is the e-mail of the Netvue account a camera goes through.
TO_REDACT = {CONF_HOST, "serial_number", "wifi_ssid", "account"}


async def async_get_config_entry_diagnostics(
    hass: HomeAssistant, entry: NetvueConfigEntry
) -> dict[str, Any]:
    # While setup waits for the bridge, there is no runtime data (the bridge did
    # not answer) or a coordinator that read nothing (its first read failed; Home
    # Assistant keeps runtime data until an unload): configuration only.
    coordinator = getattr(entry, "runtime_data", None)
    data = (coordinator and coordinator.data) or {}
    cameras = {}
    for subentry_id, subentry in entry.subentries.items():
        camera = {"title": subentry.title, "host": subentry.data[CONF_HOST]}
        if (state := data.get(subentry_id)) is not None:
            session = state.session
            camera |= {
                "rtsp_available": state.rtsp_available,
                "bridge_error": state.manager_error,
                "session": session and {
                    "state": session.state,
                    "cause": session.cause,
                    "error": session.error,
                    "connection_port": session.connection_port,
                    "health": session.health and session.health._asdict(),
                    "metadata": session.metadata and asdict(session.metadata),
                    # Which settings, not their values: a time zone tells where the camera is.
                    "cloud": (cloud := session.cloud) and {
                        **asdict(cloud), "settings": sorted(cloud.settings)},
                },
            }
        cameras[subentry_id] = camera
    return async_redact_data({
        "loaded": coordinator is not None,
        "bridge_version": coordinator.bridge_version if coordinator else None,
        "netvue_accounts": [account.state for account in coordinator.accounts] if coordinator else None,
        "cameras": cameras,
    }, TO_REDACT)
