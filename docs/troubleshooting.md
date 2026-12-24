# Troubleshooting

This page starts from a symptom and gives the probable cause and the fix. The
states and causes quoted are those of the **Camera state** and **Outage**
sensors (see
[Using Home Assistant](./home-assistant.md#camera-states)).

## Reading the logs

| Log | Where |
|---|---|
| Bridge (Portainer stack) | Portainer → **Services → `netvue-bridge` → Logs**, or `docker service logs <stack>_netvue-bridge` on the node |
| Bridge (Docker Compose) | `docker compose -f deployment/compose.yaml logs netvue-bridge`, from the cloned folder; state: `docker ps` (`healthy`) |
| Bridge (Home Assistant OS) | **Settings → Apps → Netvue Bridge → Log** |
| Home Assistant | **Settings → System → Logs**; filter on `netvue_bridge` |
| Frigate | Its container log (Portainer, `docker logs` or `docker service logs`) |

In each camera message of the bridge, the first attributes are the camera's
current name, its address and its stream, for example
`WARN Camera session will retry camera=Entrance host=192.168.1.20 stream=/netvue_… error=… delay=2s`.
A camera without a name shows its stream name. The stack and the Compose file
keep at most three log files of 10 MB per container. Docker deletes a
container's logs with the container: to read why a bridge stopped after Swarm
replaced it, the node must keep old tasks (`docker swarm update
--task-history-limit 5`, Docker's default).

For more detail on the HA side, temporarily enable the debug level:

```yaml
logger:
  logs:
    custom_components.netvue_bridge: debug
```

In its errors, the bridge distinguishes protocol, media frame, H.264
processing, connection and publication, with a step and a reason. It logs no
raw data, camera key or token; the cameras' names and IPv4 addresses appear in
it, and their serial number in the stream names (`netvue_<number>`). Mask
names, addresses, stream names and identifiers before sharing a log, and prefer the HA
diagnostics file (secrets already masked).

## Symptoms

### The integration shows "Cannot reach the Netvue bridge" or the entry retries endlessly

The **Camera state** sensor is unavailable.

- Check that the bridge is running (`netvue-bridge` service at `1/1` in
  Portainer, container `healthy` in `docker ps`, app started on HA OS) and
  read its log.
- Check that HA and the bridge share the **host network** of the same node:
  HA calls `127.0.0.1:8765`.
- The bridge does not start if port 8554 is taken (see below).

HA automatically retries setting up the entry as long as the bridge does not
answer. An API outage does not hide an RTSP stream that is still active.

### Connection refused: 401, 421

- **API, 401**: the bridge has a token (`NETVUE_API_TOKEN_FILE`) and the
  request does not carry it, or not the right one. HA asks for the new token
  by itself (**Authentication expired for Netvue Bridge** in Settings →
  System → Repairs, or **Reconfigure** on the Netvue Bridge card of Settings →
  Devices & services, see [Repairs](./home-assistant.md#repairs)); the
  cameras stay, and a remote Frigate gets the new RTSP password
  ([New bridge token](./frigate.md#new-bridge-token)). Other remote players
  keep the old one
  ([network and security](./network-and-security.md#players-and-recorders-on-another-machine)).
  In the web interface, log in again.
- **API, 421**: the bridge has no token and the request does not target
  `127.0.0.1`, `localhost` or `[::1]`. Use one of these addresses, or give
  the bridge a token to open it to the network.
- **RTSP, 401**: a player outside the bridge's machine must give the user
  `netvue` and the password derived from the token
  ([network and security](./network-and-security.md#players-and-recorders-on-another-machine)).
  A Frigate URL left with an old password: see what Netvue Bridge leaves as
  it is in [New bridge token](./frigate.md#new-bridge-token).

### The bridge web interface answers 404, 401 or 503

- **404 on `/`**: the bridge has no `NETVUE_CAMERAS_FILE` (set by the stack
  and the Compose example); without a kept camera list, there is no web page.
- **401**: session expired (seven days by default, `NETVUE_WEB_SESSION_TTL`) or closed (bridge restart, password
  changed from another session); log in again.
- **503 on a live view**: four live views are already open (close one),
  FFmpeg is not found in the image, or the bridge is stopping. On a camera
  image (`still.jpg`): the other images took the 15 s (several pages open),
  or FFmpeg is not found.
- **502 on a live view or a camera image** (`still.jpg`): the camera's RTSP
  stream is not published, or sent no keyframe within 15 s (see the
  **Camera state** sensor or the bridge log). The tile keeps its previous image.

### Port 8554 is taken / the bridge stops at startup

Another program listens on port 8554, the bridge's default RTSP port and that
of Frigate's go2rtc, of a standalone go2rtc and of MediaMTX. The bridge waits 30 s for it
to be released, then fails. Find the holder on the bridge's machine:

```sh
sudo ss -ltnp 'sport = :8554'
```

Move the other program's port, for Frigate with
`go2rtc: rtsp: listen: "127.0.0.1:8564"` (see
[Frigate on the bridge's host](./frigate.md#frigate-on-the-bridges-host)), or
the bridge's with `NETVUE_RTSP_LISTEN` (see [Options](./bridge.md#options-and-variables)),
best before cameras are added to Frigate: their inputs keep the old port.
After an update from a stack
older than 0.4.0, the holder is its old `mediamtx` service: remove it (see
[Migrating from the old stack](./installation.md#migration-from-the-old-stack-before-040)).

### The bridge stops at startup with an unreadable data file

The bridge log ends with `Netvue service stopped` and `restore the saved
cameras: …` or `read the bridge identity …`: `cameras.json` or `bridge_id`,
in the bridge's volume (`/data`), is empty or damaged (power cut, file edited
by hand, incomplete restore). The bridge refuses to start rather than run
without its cameras, which Home Assistant would then remove.

1. Stop the bridge and reach its volume as for a
   [backup](./installation.md#back-up-and-restore-the-bridge). Restoring a
   backup instead keeps the identity, but Home Assistant then removes the
   cameras added since that backup.
2. Delete **both** `cameras.json` and `bridge_id`, then start the bridge. It
   takes a new identity, and Home Assistant gives it back its cameras
   (address, quality, name, unchanged stream name) at its next update, within
   30 s. Without Home Assistant, add the cameras again.

Never delete `cameras.json` alone: the bridge would keep its identity with an
empty list, and Home Assistant, which follows it, would remove every camera,
with its device and entities. An unreadable `admin.json` (`unreadable web
administrator file …`) only concerns the web interface: delete it, and the
page asks for a new administrator.

### The camera search finds nothing

- `NETVUE_SOURCE` must be the node's IPv4 address **on the cameras' network**:
  the broadcast leaves from that interface.
- The broadcast may be filtered (VLAN, Wi-Fi isolation) or the model
  unsupported.
- Only one search at a time: retry a few seconds later.
- A camera that answers late, through a Wi-Fi repeater for example: raise
  `NETVUE_DISCOVERY_DURATION` ([Go bridge](./bridge.md)).
- Enter the camera's IPv4 address directly (visible in the router).

### Authentication rejected

Cause of **Unavailable**. The camera refused the local login. The bridge retries every minute. Check
that it really is a compatible Netvue camera at this address (another machine
may have taken the IPv4 address), then **Restart bridge session** so you do
not have to wait. Fixing the cameras' IPv4 addresses in the router avoids
this case.

### Unable to connect, endless reconnections

State: **Reconnecting…**, or **Unavailable** with the cause **Camera does
not answer**.

- Camera off, off Wi-Fi or moved to another address: check that it answers on
  the LAN. A camera whose IPv4 address changed is found again by its serial
  number within 5 minutes (warning "found at a new address" in the HA log);
  otherwise (LAN search filtered, address still configured for another
  camera, camera never connected since Netvue Local 0.18), ⋮ of the camera →
  **Reconfigure**, which is also used for a camera replaced by another at the
  same address (serial number learned again).
- Error "source address not assigned to this machine": `NETVUE_SOURCE` is
  not an IPv4 address of the bridge's host (DHCP change, other server, typo).
  Set the host's current LAN IPv4 (`ip -4 address`) and redeploy.
- Transient errors are retried endlessly, with growing intervals
  ([delays](./netvue-connections-and-reconnection.md#reconnection)).

### Live stream refused by the camera

The camera answers the live view request with an error (`A=11`); the code is
in the `last_error` (or `details`) attribute of the **Camera state**. Most
often `camera session limit reached (SESSIONS_LIMIT_EXCESS)`: the camera has
too many sessions (Netvue app open, another local client). Close the other
client; the bridge retries on its own.

### Frozen, jerky or very slow image

- **Frame rate** below 3: the camera only sends keyframes after Wi-Fi
  congestion; the bridge requests the stream again and the frame rate
  usually comes back within a few seconds.
- **Frozen image**: more than 10 s without a frame. Beyond 30 s, the bridge
  closes and reconnects the session.
- Moving the camera closer to the access point improves the bitrate (**Video
  bitrate** sensor, disabled by default: enable it in the **Diagnostic**
  section of the device).

### Home Assistant cannot read the stream

Cause of **Unavailable**: the bridge says the camera is live, but Home
Assistant cannot read its RTSP stream as H.264 video. Check that Home
Assistant reaches the bridge's RTSP port (same host network, port not taken
by another program, [Port 8554 is taken](#port-8554-is-taken--the-bridge-stops-at-startup))
and read the bridge log. A camera that sends no video is unavailable with
the cause **Camera sends no image** instead.

### Camera that drops off Wi-Fi

The camera disappears from the network at times, the image stutters (under 3
frames/s) or the delay exceeds one second, while the other cameras are fine.
Test: stop its session (`POST /api/v1/cameras/<ip>/stop`) for a few minutes
while measuring a `ping` to the camera, then restart it (`…/start`).

- Reachable without loss once stopped: its Wi-Fi link is not enough for HD
  plus the substream (about 2.3 Mbit/s). Switch the camera to **SD only
  (360p, weak Wi-Fi)** (⋮ → **Reconfigure**), or improve the Wi-Fi.
- It drops even when stopped: signal or power supply (adapter, cable).

A wireless Wi-Fi repeater divides the bitrate: connecting one to the router
by cable or powerline near the camera is the most lasting solution.

### SD stream unavailable

The `_sd` substream no longer receives frames: Frigate no longer detects
anything and no longer sends alerts, even if live view works. The camera
often refuses a second session (Netvue app open, session limit). The bridge
retries every minute; the cause is in the `sub_stream.error` attribute of the
bridge status and in its log.

### The player has no image

- go2rtc must be active in HA (`default_config:` or a `go2rtc:` section);
  otherwise HA only offers HLS.
- Check that **HD stream unavailable** (or **SD stream unavailable** for a
  camera in SD) is `off`.

### No sound

- The `_sd` substream has no sound: listen to the main stream
  (`/<stream>`).
- Players often start muted (browser autoplay), the bridge's web live view
  too: unmute the player.
- In Frigate, a camera added by Netvue Bridge has sound in live view only
  after Frigate's next restart. WebRTC does not carry AAC: a go2rtc stream
  added by hand needs a source that converts the sound to Opus
  (`ffmpeg:<camera>#audio=opus`), like those Netvue Bridge adds
  ([Frigate](./frigate.md#automatic-camera-addition)).

### No microphone button, or the microphone does not work

- Enable **Settings → System → Labs → Two-way audio** (HA 2026.11 or later).
- Open HA over **HTTPS** and allow the microphone in the browser.
- Only one person speaks at a time: another speaker is ignored until the
  first has paused briefly.
- The camera mutes its own microphone while you speak (half-duplex): this is
  normal.
- With go2rtc 1.10.0 (HA 2026.12.2), on the third microphone on a stream
  left open (reproduced with RTSP backchannel clients, not with the
  browser's microphone), go2rtc may reconnect to the bridge every second
  (`can't add track error="wrong response on SETUP"`, then `start from CONN
  state` or `EOF`) and live view stays cut: restart go2rtc or HA. A go2rtc
  defect, fixed after 1.10.0 ([compatibility](./compatibility.md)).

### The microphone or video works on the LAN but not remotely

The remote relay is set up in Home Assistant, not in Netvue: see
[Remote access](./remote-access.md).

### A camera does not appear in Frigate

See the automatic addition rules in [Frigate](./frigate.md#automatic-camera-addition):
name already taken or authenticated Frigate URL (port 8971), reported by the
repair **_Camera_ not added to Frigate**, camera deliberately removed from
Frigate, Frigate integration missing, or Frigate instance not chosen in
Netvue Bridge (⋮ → **Reconfigure**, **Frigate** section; repair **Choose the
Frigate instance of _bridge_** if there are several).

### The alert only shows "person" instead of the AI's sentence

Frigate has no description for the object: check its event in Frigate's
**Explore**. Frigate's triggers:
[Example prompt](https://github.com/mtx26/ha-blueprints/blob/main/docs/frigate-ai.md#example-prompt).
BP2's wait: its
[guide](https://github.com/mtx26/ha-blueprints/blob/main/docs/frigate_smart_notifications.en.md#behaviour).

### Cause "Invalid camera data"

The camera sent data that the bridge could not read (Netvue protocol or
H.264 video): probably a model or a setting that the bridge does not
support. The bridge reads H.264 only: if the Netvue app offers H.265 for this
camera, switch it back to H.264. Otherwise, report it with the bridge log
([report a problem](#report-a-problem)).

## Report a problem

Open an [issue](https://github.com/mtx26/netvue-bridge/issues/new/choose)
with the versions, the installation path, the camera model and the masked
log or HA diagnostics file. A security flaw is reported privately: see
[SECURITY.md](../SECURITY.md).

## See also

- [Using Home Assistant](./home-assistant.md)
- [How it works](./how-it-works.md)
- [Connection and reconnection delays](./netvue-connections-and-reconnection.md)
