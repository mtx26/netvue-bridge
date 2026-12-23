DOMAIN = "netvue_bridge"
BRIDGE_TITLE = "Netvue Bridge"
# Config subentry type of a camera, and its data.
SUBENTRY_CAMERA = "camera"
# Flow of a Netvue account of the bridge; it makes no subentry: the bridge keeps it.
SUBENTRY_ACCOUNT = "account"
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
# Bridge entry data, set only for a bridge on another host or container: its
# API base URL (http://127.0.0.1:8765 when absent) and bearer token.
CONF_URL = "url"
CONF_API_TOKEN = "api_token"
UPDATE_INTERVAL = 30
# Bridge entry data: the id of the Frigate integration's entry the cameras go
# to; "" for none: nothing is then added or renamed in Frigate.
CONF_FRIGATE_ENTRY = "frigate_entry"
# Camera option: Frigate gets the camera (absent: yes). Frigate's bookkeeping:
# the camera was offered to Frigate, under this name.
CONF_FRIGATE = "frigate"
CONF_FRIGATE_OFFERED = "frigate_offered"
CONF_FRIGATE_CAMERA = "frigate_camera"
