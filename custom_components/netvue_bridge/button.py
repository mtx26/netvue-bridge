"""Explicit restart of a camera session, to reconnect without waiting for the bridge,
and the camera's one-shot Netvue commands."""

from homeassistant.components.button import ButtonDeviceClass, ButtonEntity
from homeassistant.const import EntityCategory, Platform
from homeassistant.core import HomeAssistant
from homeassistant.exceptions import HomeAssistantError
from homeassistant.helpers.entity_platform import AddConfigEntryEntitiesCallback

from .bridge_api import BridgeError, async_start_camera, async_stop_camera
from .const import DOMAIN
from .coordinator import NetvueConfigEntry
from .entity import NetvueEntity

PARALLEL_UPDATES = 1


COMMANDS = ("reboot", "format_sd")


async def async_setup_entry(
    hass: HomeAssistant, entry: NetvueConfigEntry, async_add_entities: AddConfigEntryEntitiesCallback
) -> None:
    coordinator = entry.runtime_data
    for subentry_id in coordinator.cameras:
        offered = coordinator.cloud_offered.get(subentry_id)
        commands = [command for command in COMMANDS if command in (offered or ())]
        # Formatting comes and goes with the SD card: its button stays as long
        # as an account serves the camera.
        coordinator.async_remove_cloud_leftovers(
            Platform.BUTTON, subentry_id, ("restart", *commands, *(("format_sd",) if offered is not None else ())))
        async_add_entities([NetvueRestartButton(coordinator, subentry_id, "restart"),
                            *(NetvueCommandButton(coordinator, subentry_id, command) for command in commands)],
                           config_subentry_id=subentry_id)


class NetvueRestartButton(NetvueEntity, ButtonEntity):
    _attr_translation_key = "restart_session"
    _attr_device_class = ButtonDeviceClass.RESTART
    _attr_entity_category = EntityCategory.CONFIG

    @property
    def available(self) -> bool:
        data = self.data
        # An asleep camera wakes from its sleep setting alone.
        return (super().available and data is not None and data.session is not None
                and data.session.state != "asleep")

    async def async_press(self) -> None:
        data = self.data
        try:
            # A running session is stopped first, to reconnect from scratch.
            if data is not None and data.session is not None \
                    and data.session.state != "stopped":
                await async_stop_camera(self.hass, self.coordinator.address, self.camera.host)
            await async_start_camera(
                self.hass, self.coordinator.address, self.camera.host, self.camera.stream_name)
        except BridgeError as exc:
            raise HomeAssistantError(
                translation_domain=DOMAIN, translation_key="restart_failed",
                translation_placeholders={"error": str(exc)},
            ) from exc
        await self.coordinator.async_request_refresh()


class NetvueCommandButton(NetvueEntity, ButtonEntity):
    """A one-shot command of the Netvue app, sent through the bridge's account."""

    _attr_entity_category = EntityCategory.CONFIG

    def __init__(self, coordinator, subentry_id: str, command: str) -> None:
        super().__init__(coordinator, subentry_id, command)
        self.command = self._attr_translation_key = command
        if command == "reboot":
            self._attr_device_class = ButtonDeviceClass.RESTART
        else:  # Formatting erases the card: the user enables it.
            self._attr_entity_registry_enabled_default = False

    @property
    def available(self) -> bool:
        return super().available and self.coordinator.cloud_command_offered(self.subentry_id, self.command)

    async def async_press(self) -> None:
        await self.coordinator.async_run_cloud_command(self.subentry_id, self.command)
