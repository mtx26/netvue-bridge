# Netvue Bridge

Local bridge from Netvue (Vigil) cameras to RTSP, for the Netvue Bridge
integration of Home Assistant. The bridge uses no Netvue account or cloud;
the cameras must already be set up with the Netvue app. Unofficial project,
not affiliated with Netvue.

## Setup

1. In **Configuration**, set `source` to the IPv4 address of this Home
   Assistant OS host on the cameras' network, then start the app.
2. Install the Netvue Bridge integration. Home Assistant then offers this
   app's bridge under **Settings → Devices & services → Discovered**, with
   its token: choose **Add**. It can also be added by hand, with no URL, and
   no token unless `api_token` is set.
3. Add the cameras from the integration (**Add camera**).

## Options

- `rtsp_port` (8554): RTSP port from 1024, when 8554 is taken. Home
  Assistant follows it; cameras already in Frigate keep the old one.
- `sub_stream` (on): SD substream for detection; off, one session per camera,
  and Frigate detects on the HD stream (cameras already in Frigate: change
  their detection input).
- `api_token` (none, under **Show unused optional configuration options**):
  API token, at least 16 characters among letters, digits and `._~+/=-`. Home
  Assistant gets it from the app (asked only when the bridge is added by
  hand); RTSP stays open on `127.0.0.1`.
- `listen_lan` (off): API and RTSP on all interfaces instead of `127.0.0.1`,
  only with `api_token`. Other machines read the streams with the user
  `netvue` and a password derived from the token. Another Home Assistant
  adds this bridge by its URL: the app does not announce it on the network.

Restart the app after a change.

## Limits

- Port 8765 (API) and the RTSP port of the host must be free.
- By default, the API and RTSP listen on `127.0.0.1` only, without
  authentication: Home Assistant and the apps on the host network can use
  them.
- The Frigate app is not on the host network and cannot read these streams:
  this combination is not supported.
- The bridge's web page is not offered (no ingress).

Full guide: <https://github.com/mtx26/netvue-bridge/blob/main/docs/README.md>
