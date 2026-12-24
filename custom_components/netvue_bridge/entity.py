"""What the entity platforms share: the base entities of a camera."""

from collections.abc import Mapping

from homeassistant.const import EntityCategory, Platform
from homeassistant.core import HomeAssistant, callback
from homeassistant.helpers import entity_registry as er
from homeassistant.helpers.device_registry import DeviceInfo
from homeassistant.helpers.update_coordinator import CoordinatorEntity

from .bridge_api import CameraCloud
from .const import DOMAIN
from .coordinator import CameraData, NetvueCoordinator


@callback
def async_remove_entity(hass: HomeAssistant, platform: Platform, unique_id: str) -> None:
    """Forget an entity the integration no longer provides: the registry would
    keep it, shown as no longer provided."""
    registry = er.async_get(hass)
    if entity_id := registry.async_get_entity_id(platform, DOMAIN, unique_id):
        registry.async_remove(entity_id)


class NetvueEntity(CoordinatorEntity[NetvueCoordinator]):
    """An entity of one camera; its unique id keeps the pre-0.6 scheme."""

    _attr_has_entity_name = True

    def __init__(
        self, coordinator: NetvueCoordinator, subentry_id: str, key: str | None = None
    ) -> None:
        super().__init__(coordinator)
        self.subentry_id = subentry_id
        self.camera = coordinator.cameras[subentry_id]
        self._attr_unique_id = subentry_id if key is None else f"{subentry_id}_{key}"

    @property
    def device_info(self) -> DeviceInfo:
        return self.coordinator.device_info(self.subentry_id)

    @property
    def data(self) -> CameraData | None:
        return (self.coordinator.data or {}).get(self.subentry_id)

    @property
    def cloud(self) -> CameraCloud | None:
        data = self.data
        return data.session.cloud if data and data.session else None


class NetvueCloudEntity(NetvueEntity):
    """A camera setting of the Netvue app, known by the bridge's key, changed
    through the bridge's Netvue account."""

    _attr_entity_category = EntityCategory.CONFIG

    def __init__(self, coordinator: NetvueCoordinator, subentry_id: str, key: str) -> None:
        super().__init__(coordinator, subentry_id, key)
        self.key = self._attr_translation_key = key
        # Switched in daily use, not set up once.
        if key in ("floodlight", "siren", "sleep"):
            self._attr_entity_category = None

    @property
    def setting(self) -> Mapping:
        """As last read, whether it can be changed or not: its value, bounds, options."""
        cloud = self.cloud
        return (cloud.settings.get(self.key) if cloud else None) or {}

    @property
    def available(self) -> bool:
        return super().available and self.coordinator.cloud_setting(self.subentry_id, self.key) is not None

    async def async_write(self, value) -> None:
        await self.coordinator.async_set_cloud_setting(self.subentry_id, self.key, value)
