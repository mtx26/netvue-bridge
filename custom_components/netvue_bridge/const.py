DOMAIN = "netvue_bridge"
BRIDGE_TITLE = "Netvue Bridge"
# Config subentry type of a camera, and its data.
SUBENTRY_CAMERA = "camera"
CONF_HOST = "host"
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
# Bridge entry data; TURN is on when both are set.
CONF_TURN_KEY_ID = "turn_key_id"
CONF_TURN_API_TOKEN = "turn_api_token"
# Bridge entry data, set only for a bridge on another host or container: its
# API base URL (http://127.0.0.1:8765 when absent) and bearer token.
CONF_URL = "url"
CONF_API_TOKEN = "api_token"
UPDATE_INTERVAL = 30
# Bridge option: Frigate labels alerted, of any review severity, and checked by
# Frigate's AI; empty or absent means no filter.
CONF_ALERT_OBJECTS = "alert_objects"
# Camera option: Frigate gets the camera (absent: yes). Frigate's bookkeeping:
# the camera was offered to Frigate, under this name.
CONF_FRIGATE = "frigate"
CONF_FRIGATE_OFFERED = "frigate_offered"
CONF_FRIGATE_CAMERA = "frigate_camera"
# Repair of a camera the bridge's Frigate link left out (frigate.state conflict).
ISSUE_FRIGATE_CONFLICT = "frigate_conflict"
