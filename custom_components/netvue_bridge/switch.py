"""On/off camera settings of the Netvue app, through the bridge's Netvue account."""

from typing import Any

from homeassistant.components.switch import SwitchEntity
from homeassistant.const import Platform
from homeassistant.core import HomeAssistant
from homeassistant.helpers.entity_platform import AddConfigEntryEntitiesCallback

from .coordinator import NetvueConfigEntry
from .entity import NetvueCloudEntity

# The bridge writes one camera setting at a time.
PARALLEL_UPDATES = 1


async def async_setup_entry(
    hass: HomeAssistant, entry: NetvueConfigEntry, async_add_entities: AddConfigEntryEntitiesCallback
) -> None:
    coordinator = entry.runtime_data
    for subentry_id in coordinator.cameras:
        keys = coordinator.cloud_keys(subentry_id, "switch")
        coordinator.async_remove_cloud_leftovers(Platform.SWITCH, subentry_id, keys)
        async_add_entities([NetvueSettingSwitch(coordinator, subentry_id, key) for key in keys],
                           config_subentry_id=subentry_id)


class NetvueSettingSwitch(NetvueCloudEntity, SwitchEntity):
    @property
    def is_on(self) -> bool | None:
        value = self.setting.get("value")
        return value if isinstance(value, bool) else None

    async def async_turn_on(self, **kwargs: Any) -> None:
        await self.async_write(True)

    async def async_turn_off(self, **kwargs: Any) -> None:
        await self.async_write(False)
