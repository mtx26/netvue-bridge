"""Constants for the Netvue Bridge integration."""

# Home Assistant's own keys among those the integration stores: every CONF_… of
# this module is a stored key (tests/ha/test_model_sync.py).
from homeassistant.const import CONF_API_TOKEN, CONF_HOST, CONF_URL  # noqa: F401

DOMAIN = "netvue_bridge"
BRIDGE_TITLE = "Netvue Bridge"
# Config subentry type of a camera, and its data.
SUBENTRY_CAMERA = "camera"
# Flow of a Netvue account of the bridge; it makes no subentry: the bridge keeps it.
SUBENTRY_ACCOUNT = "account"
# Bridge stream, named when the camera is added after its serial number (its
# address if unknown), then kept whatever the address or name.
CONF_STREAM_NAME = "stream_name"
# Serial number the bridge reads from the camera: the camera's identity when its
# address changes.
CONF_SERIAL = "serial_number"
# Video quality the bridge asks the camera for: HD, or SD alone for a weak
# Wi-Fi link (one 360p session for every stream).
CONF_QUALITY = "quality"
QUALITY_HD = "hd"
QUALITY_SD = "sd"
# Bridge entry data: the instance id of the bridge whose camera list the entry
# follows (a bridge's status "instance_id").
CONF_BRIDGE_ID = "bridge_id"
# Bridge entry data: the streams of the cameras as Home Assistant last followed
# the bridge. One without a subentry since was removed in Home Assistant.
CONF_FOLLOWED_STREAMS = "followed_streams"
# The bridge's RTSP port, from its status (--rtsp-listen); absent means 8554.
CONF_RTSP_PORT = "rtsp_port"
# Bridge entry data: streams of the cameras removed in Home Assistant that the
# bridge has not deleted yet; deleted again at each update.
CONF_DELETED_STREAMS = "deleted_streams"
# Bridge entry data, set only for a bridge on another host or container:
# CONF_URL, its API base URL (http://127.0.0.1:8765 when absent), and
# CONF_API_TOKEN, its bearer token.
UPDATE_INTERVAL = 30
# Bridge entry data: the id of the Frigate integration's entry the cameras go
# to; "" for none: nothing is then added or renamed in Frigate.
CONF_FRIGATE_ENTRY = "frigate_entry"
# Camera option: Frigate gets the camera (absent: yes). Frigate's bookkeeping:
# the camera was offered to Frigate, under this name.
CONF_FRIGATE = "frigate"
CONF_FRIGATE_OFFERED = "frigate_offered"
CONF_FRIGATE_CAMERA = "frigate_camera"

# Host names of the bridge on Home Assistant's own host.
LOOPBACK_HOSTS = ("127.0.0.1", "localhost", "::1")
# The bridge's port unless its status gives another (--rtsp-listen).
DEFAULT_RTSP_PORT = 8554
# Readers off the bridge's loopback give this user and a password derived from
# the bridge's API token (manager.RTSPPassword in Go).
RTSP_USER = "netvue"

# A camera's state, the same in the bridge and here (the bridge's docs/bridge.md).
CAMERA_STATES = ("live", "degraded", "reconnecting", "unavailable", "asleep", "stopped")
# The bridge's unavailable: Home Assistant keeps unavailable for an entity it
# cannot read, which a camera without video must not be mistaken for.
NO_VIDEO = "no_video"
STATES = tuple(NO_VIDEO if state == "unavailable" else state for state in CAMERA_STATES)
# Only Home Assistant cannot read the stream: its own cause, next to the bridge's.
STREAM_UNAVAILABLE = "stream_unavailable"
# The bridge's cause codes (SessionCause, and invalid_settings from its manager).
CAUSES = ("authentication_failed", "camera_refused", "connection_failed", "relay_unavailable", "invalid_data",
          "video_interrupted", "publication_failed", "invalid_settings", STREAM_UNAVAILABLE, "other")

# Error keys of an account the bridge did not take, by its status.
ACCOUNT_ERRORS = {422: "login_refused", 502: "netvue_unreachable"}

FRIGATE_DOMAIN = "frigate"
# Repair of an entry of 0.24 or older among several Frigate entries: choose one.
ISSUE_FRIGATE_CHOICE = "frigate_choice"
