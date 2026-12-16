# Netvue Bridge

Local bridge from Netvue (Vigil) cameras to RTSP, for the Netvue Bridge
integration of Home Assistant. The bridge uses no Netvue account or cloud;
the cameras must already be set up with the Netvue app. Unofficial project,
not affiliated with Netvue.

## Setup

1. In **Configuration**, set `source` to the IPv4 address of this Home
   Assistant OS host on the cameras' network, then start the app.
2. Install the Netvue Bridge integration and add it, with no URL nor token:
   the default `http://127.0.0.1:8765` reaches this app.
3. Add the cameras from the integration (**Add camera**).

## Limits

- Ports 8554 (RTSP) and 8765 (API) of the host must be free.
- The API and RTSP listen on `127.0.0.1` only, without authentication: Home
  Assistant and the apps on the host network can use them.
- The Frigate app is not on the host network and cannot read these streams:
  this combination is not supported.
- The bridge's web page is not offered (no ingress).

Full guide: <https://github.com/mtx26/netvue-bridge/blob/main/docs/README.md>
