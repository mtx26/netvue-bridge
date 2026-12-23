"""Camera backed by the bridge's RTSP stream.

Home Assistant's go2rtc serves live WebRTC from ``stream_source`` and relays the
browser microphone to the bridge's RTSP backchannel, with Home Assistant's own
ICE servers. Thumbnails come from the 360p sub-stream while it runs.
"""

from io import BytesIO
from math import hypot

from PIL import Image, ImageDraw, ImageFont
from homeassistant.components.camera import (
    Camera, CameraEntityCapabilities, CameraEntityFeature,
    async_get_stream_image,
)
from homeassistant.components.ffmpeg import async_get_image as async_get_ffmpeg_image
from homeassistant.components.stream import CONF_RTSP_TRANSPORT
from homeassistant.config_entries import ConfigEntry
from homeassistant.core import HomeAssistant
from homeassistant.helpers.entity_platform import AddConfigEntryEntitiesCallback
from homeassistant.helpers.translation import async_get_translations

from .const import DOMAIN
from .coordinator import NetvueCoordinator, NetvueEntity

PARALLEL_UPDATES = 0
_BADGE_SIZE = 80
_STATE_KEY = f"component.{DOMAIN}.entity.sensor.diagnostic.state.{{}}"
# By state and its word in Home Assistant's language.
_state_images: dict[tuple[str, str], bytes] = {}


def _badge_image(image: bytes) -> bytes:
    with Image.open(BytesIO(image)) as source:
        # Leave room for JPEG edge artifacts and circular HA badges.
        scale = (_BADGE_SIZE - 6) / hypot(source.width, source.height)
        size = (max(1, round(source.width * scale)),
                max(1, round(source.height * scale)))
        resized = source.convert("RGB").resize(size, Image.Resampling.LANCZOS)
        badge = Image.new("RGB", (_BADGE_SIZE, _BADGE_SIZE), "black")
        badge.paste(resized, ((_BADGE_SIZE - size[0]) // 2, (_BADGE_SIZE - size[1]) // 2))
        output = BytesIO()
        badge.save(output, format="JPEG")
        return output.getvalue()


def _state_image(state: str, text: str) -> bytes:
    """A dark 16:9 frame with the word for the state, under a crescent moon when
    asleep, a stop square when stopped."""
    # Drawn at twice the size, then scaled down: smooth edges.
    image = Image.new("RGB", (1280, 720), (17, 20, 24))
    draw = ImageDraw.Draw(image)
    if state == "asleep":
        draw.ellipse((560, 200, 720, 360), fill=(200, 205, 214))
        draw.ellipse((604, 176, 764, 336), fill=(17, 20, 24))
    else:
        draw.rounded_rectangle((580, 220, 700, 340), radius=16, fill=(200, 205, 214))
    font = ImageFont.load_default(size=72)
    width = draw.textlength(text, font=font)
    draw.text(((1280 - width) / 2, 420), text, font=font, fill=(200, 205, 214))
    output = BytesIO()
    image.resize((640, 360), Image.Resampling.LANCZOS).save(output, format="JPEG", quality=85)
    return output.getvalue()


async def async_setup_entry(
    hass: HomeAssistant, entry: ConfigEntry, async_add_entities: AddConfigEntryEntitiesCallback
) -> None:
    coordinator = entry.runtime_data
    for subentry_id in coordinator.cameras:
        async_add_entities([NetvueCamera(coordinator, subentry_id)],
                           config_subentry_id=subentry_id)


class NetvueCamera(NetvueEntity, Camera):
    # Frigate's camera of the same device name then keeps camera.<name>, without _2.
    _attr_name = "Netvue"
    # The bridge stream offers an RTSP backchannel that HA's go2rtc relays.
    _attr_camera_entity_capabilities = CameraEntityCapabilities(two_way_audio=True)

    def __init__(self, coordinator: NetvueCoordinator, subentry_id: str) -> None:
        Camera.__init__(self)
        NetvueEntity.__init__(self, coordinator, subentry_id)
        self.stream_options[CONF_RTSP_TRANSPORT] = "tcp"

    @property
    def available(self) -> bool:
        # Asleep or stopped, it has no stream but shows so instead of a failure.
        return super().available and self.data is not None and not self.data.unavailable

    @property
    def supported_features(self) -> CameraEntityFeature:
        # Home Assistant then shows the still image, with no live view to try.
        if self.data is not None and self.data.resting:
            return CameraEntityFeature(0)
        return CameraEntityFeature.STREAM

    async def async_camera_image(
        self, width: int | None = None, height: int | None = None
    ) -> bytes | None:
        if self.data is not None and self.data.resting:
            image = await self._async_state_image(self.data.session.state)
            if width == height == _BADGE_SIZE:
                return await self.hass.async_add_executor_job(_badge_image, image)
            return image
        session = self.data.session if self.data is not None else None
        image = None
        if (width or height) and session is not None and session.sub_stream == "live":
            # A thumbnail, which Home Assistant then scales down: the sub-stream is
            # enough, and cheaper to decode. The bridge serves RTSP over TCP only.
            # FFmpeg gives no image if the sub-stream dropped since the last poll.
            image = await async_get_ffmpeg_image(
                self.hass, "-rtsp_transport tcp -i "
                + self.coordinator.stream_url(f"{self.camera.stream_name}_sd")) or None
        if image is None:
            # The main stream, through Home Assistant's go2rtc, else HA Stream.
            image = await async_get_stream_image(
                self, wait_for_next_keyframe=width is None and height is None
            )
        if image is not None and width == height == _BADGE_SIZE:
            return await self.hass.async_add_executor_job(_badge_image, image)
        return image

    async def _async_state_image(self, state: str) -> bytes:
        language = self.hass.config.language
        text = (await async_get_translations(self.hass, language, "entity", [DOMAIN])).get(
            _STATE_KEY.format(state), state.capitalize())
        if (state, text) not in _state_images:
            _state_images[state, text] = await self.hass.async_add_executor_job(_state_image, state, text)
        return _state_images[state, text]

    async def stream_source(self) -> str:
        return self.coordinator.stream_url(self.camera.stream_name)
