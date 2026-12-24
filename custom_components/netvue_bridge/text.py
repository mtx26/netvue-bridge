"""Camera settings of the Netvue app written as text (its name, its time zone),
through the bridge's Netvue account."""

from homeassistant.components.text import TextEntity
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
        keys = coordinator.cloud_keys(subentry_id, "text")
        coordinator.async_remove_cloud_leftovers(Platform.TEXT, subentry_id, keys)
        async_add_entities([NetvueSettingText(coordinator, subentry_id, key) for key in keys],
                           config_subentry_id=subentry_id)


class NetvueSettingText(NetvueCloudEntity, TextEntity):
    # The bridge's longest name; time zone names are shorter.
    _attr_native_max = 64

    @property
    def native_value(self) -> str | None:
        value = self.setting.get("value")
        return value if isinstance(value, str) else None

    async def async_set_value(self, value: str) -> None:
        await self.async_write(value)
