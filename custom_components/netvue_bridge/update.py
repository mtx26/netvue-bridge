"""Camera firmware, as the Netvue cloud reports it through the bridge's account."""

from typing import Any

from homeassistant.components.update import UpdateDeviceClass, UpdateEntity, UpdateEntityFeature
from homeassistant.const import Platform
from homeassistant.core import HomeAssistant
from homeassistant.helpers.entity_platform import AddConfigEntryEntitiesCallback

from .coordinator import NetvueConfigEntry
from .entity import NetvueEntity

PARALLEL_UPDATES = 0


async def async_setup_entry(
    hass: HomeAssistant, entry: NetvueConfigEntry, async_add_entities: AddConfigEntryEntitiesCallback
) -> None:
    coordinator = entry.runtime_data
    for subentry_id in coordinator.cameras:
        offered = subentry_id in coordinator.cloud_offered
        coordinator.async_remove_cloud_leftovers(Platform.UPDATE, subentry_id, ("firmware",) if offered else ())
        if offered:
            async_add_entities([NetvueFirmwareUpdate(coordinator, subentry_id, "firmware")],
                               config_subentry_id=subentry_id)


class NetvueFirmwareUpdate(NetvueEntity, UpdateEntity):
    """The installed and latest firmware, installed through the bridge when the Netvue
    app would offer it: a newer version, the owner's account."""

    _attr_device_class = UpdateDeviceClass.FIRMWARE

    @property
    def available(self) -> bool:
        return super().available and self.cloud is not None

    @property
    def installed_version(self) -> str | None:
        return self.cloud.firmware_installed if self.cloud else None

    @property
    def latest_version(self) -> str | None:
        return self.cloud.firmware_latest if self.cloud else None

    @property
    def supported_features(self) -> UpdateEntityFeature:
        if self.coordinator.cloud_command_offered(self.subentry_id, "install_firmware"):
            return UpdateEntityFeature.INSTALL | UpdateEntityFeature.PROGRESS
        return UpdateEntityFeature.PROGRESS

    @property
    def in_progress(self) -> bool:
        """upgradeState 1 to 6: download, update, verification and reboots."""
        state = self.cloud.upgrade_state if self.cloud else None
        return state is not None and 1 <= state <= 6

    async def async_install(self, version: str | None, backup: bool, **kwargs: Any) -> None:
        await self.coordinator.async_run_cloud_command(self.subentry_id, "install_firmware")
