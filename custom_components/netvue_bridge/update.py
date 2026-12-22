"""Camera firmware, as the Netvue cloud reports it through the bridge's account."""

from homeassistant.components.update import UpdateDeviceClass, UpdateEntity
from homeassistant.config_entries import ConfigEntry
from homeassistant.core import HomeAssistant
from homeassistant.helpers.entity_platform import AddConfigEntryEntitiesCallback

from .coordinator import NetvueEntity

PARALLEL_UPDATES = 0


async def async_setup_entry(
    hass: HomeAssistant, entry: ConfigEntry, async_add_entities: AddConfigEntryEntitiesCallback
) -> None:
    coordinator = entry.runtime_data
    for subentry_id in coordinator.cameras:
        if subentry_id in coordinator.cloud_offered:
            async_add_entities([NetvueFirmwareUpdate(coordinator, subentry_id, "firmware")],
                               config_subentry_id=subentry_id)


class NetvueFirmwareUpdate(NetvueEntity, UpdateEntity):
    """The installed and latest firmware; no install from Home Assistant yet."""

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
