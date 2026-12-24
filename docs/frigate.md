# Detection and recording with Frigate

This page connects [Frigate](https://docs.frigate.video/) to the bridge:
object detection, event-based recording and playback. Netvue Bridge does none
of this itself, and its deployment files do not install Frigate.

## Role

Frigate reads the bridge streams (the 360p `_sd` substream for detection, the
1080p stream for recording) without creating an extra camera session. Install
it yourself, on the bridge's host (see
[Frigate on the bridge's host](#frigate-on-the-bridges-host)) or on another
machine ([Network and security](./network-and-security.md#players-and-recorders-on-another-machine)).
Zones, tracked objects, playback, clips and exports are set in Frigate; for
phone alerts, see [Phone alerts](#phone-alerts).

## Frigate on the bridge's host

On the same host network, Frigate's defaults collide with the bridge. Install
Frigate by [its documentation](https://docs.frigate.video/frigate/installation),
on the host network, and keep three points:

- **Never start Frigate on its defaults.** They bind port 8554, the bridge's
  RTSP port. Write Frigate's configuration before its first start, with its
  ports moved, for example:

  ```yaml
  # Only 8971 (TLS and login) and 8555 (WebRTC media) are reachable on the LAN.
  networking:
    listen:
      internal: "127.0.0.1:5005" # 5000 is often taken
      external: 8971
  go2rtc:
    api:
      listen: "127.0.0.1:1984"
    rtsp:
      listen: "127.0.0.1:8564" # 8554 is the bridge
    webrtc:
      listen: ":8555"
  mqtt:
    enabled: false
  cameras: {}
  ```

  For live view away from home, add the `stun:8555` candidate
  ([Remote access](./remote-access.md#frigate-live-view-stun8555-candidate)).

- **Moving the internal port off 5000 breaks the image's health check.** The
  image polls `127.0.0.1:5000`: under Docker Swarm, Frigate is then stopped
  as unhealthy every five minutes. Replace the health check of Frigate's
  service, with the image's intervals:

  ```yaml
  healthcheck:
    test:
      - CMD-SHELL
      - test -f /dev/shm/.frigate-is-stopping && exit 0; curl --fail --silent --show-error http://127.0.0.1:5005/api/version || exit 1
  ```

- **Point the Frigate integration at the moved go2rtc port.** Its camera
  entities read port 8554 by default, which is the bridge: set its **RTSP
  URL Template** (step 3 of [Getting started](#getting-started)).

## Getting started

1. Open `https://<host>:8971`. The password of the `admin` user is in
   Frigate's log on first start.
2. Connect MQTT: steps 1 to 3 of [MQTT](#mqtt).
3. Install the **Frigate** integration through the Marketplace (formerly HACS)
   with Frigate's internal URL, `http://127.0.0.1:5005` in the example above
   (HA shares the host network). It creates the camera entities, the object
   sensors and the events. Its camera entities read Frigate's go2rtc on port
   8554 by default, which is the bridge here: they would get a 404 in a
   loop. With
   **Advanced mode** enabled in your HA user profile, open the Frigate
   integration's options and set **RTSP URL Template** to
   `rtsp://127.0.0.1:8564/{{ name }}` (the moved go2rtc port). Then pick
   this instance in Netvue Bridge (⋮ → **Reconfigure**, **Frigate**
   section): see [Automatic camera addition](#automatic-camera-addition).
4. Set zones and tracked objects in Frigate; for phone alerts, see
   [Phone alerts](#phone-alerts).

## MQTT

Frigate publishes its events on MQTT; the Frigate integration, alert
automations and Netvue Bridge (Frigate starts, see
[Automatic camera addition](#automatic-camera-addition)) receive them through
the HA MQTT integration. Netvue Bridge does **not** provide a broker, and
the example configuration above disables MQTT. With a broker already in
place, go to step 2.

1. **Broker**: in Portainer, deploy a second stack, for example
   `mosquitto` (local port `1883` free on the node):

   ```yaml
   version: "3.8"
   services:
     mosquitto:
       image: eclipse-mosquitto:2
       networks: [host]
       # Loopback only: HA and Frigate run on this node.
       command:
         - sh
         - -ec
         - |
           printf 'listener 1883 127.0.0.1\nallow_anonymous true\n' > /tmp/mosquitto.conf
           exec mosquitto -c /tmp/mosquitto.conf
       deploy:
         placement:
           constraints:
             - node.hostname == <NETVUE_NODE>
   networks:
     host:
       external: true
       name: host
   ```

   Replace `<NETVUE_NODE>` with the node of Home Assistant and Frigate. No
   credentials, like Frigate's internal API (`127.0.0.1:5005`): the broker is
   not reachable from the LAN.
2. **Frigate**: in its configuration editor, replace
   `mqtt: enabled: false` with the block below, then save and restart. Keep
   the default port `1883` and the `frigate` prefix.

   ```yaml
   mqtt:
     enabled: true
     host: 127.0.0.1
   ```

   A protected broker needs `user:` and
   `password: "{FRIGATE_MQTT_PASSWORD}"`; Frigate reads this value from the
   `FRIGATE_MQTT_PASSWORD` Docker secret, to be given to Frigate's
   service.
3. **Home Assistant**: **Settings > Devices & services > Add integration >
   MQTT**, broker `127.0.0.1`, port `1883`, no credentials (or those of the
   broker).

## Automatic camera addition

Netvue Bridge offers each camera with **Add to Frigate** checked (the
default) **once** to the Frigate instance chosen in its settings, as Frigate's
"Add Camera" wizard would:

- name taken from the camera name in HA (`Entrance` → `entrance`, displayed name
  `Entrance`);
- detection enabled on the `_sd` stream at 640×360, or, for an HD camera of
  a bridge with `NETVUE_SUB_STREAM=0`, on the HD stream at 1280×720 (costs
  below); Frigate 0.18 leaves it off unless asked. Tracked objects and frames
  per second are Frigate's own settings (`objects.track`, `detect.fps`, 5 by
  default), set once for all cameras in its configuration;
- recording of the main stream with sound;
- streams read where HA reads them: `rtsp://127.0.0.1:8554/…` for the bridge
  on the HA machine, readable only by a Frigate on the bridge machine's
  network; for a bridge set under **Connection to the bridge**, its address
  with the credentials derived from the token (see
  [Network and security](network-and-security.md#bridge-on-another-machine-than-home-assistant));
- go2rtc stream for live view and the microphone (return channel on a
  separate connection, sound converted to Opus).

**Frigate instance**: in the Netvue Bridge entry (when adding it, or ⋮ →
**Reconfigure**, "Netvue Bridge settings"), the collapsible **Frigate**
section picks an entry of the Frigate integration, installed with its
internal URL. Offered by default when there is only one. Empty: nothing is
ever added or renamed in Frigate, and the **Add to Frigate** choice
disappears from the camera form. Choosing an instance reloads Netvue Bridge,
which then offers it the checked cameras; choosing another one offers them
to it too, under names of its own, and leaves the previous instance as it
is. When updating from 0.24 or
earlier, an entry takes the only Frigate instance by itself; if there are
several, nothing is chosen and the **Choose the Frigate instance of
_bridge_** repair asks you to choose. The bridge itself does not know Frigate
(its 0.24 Frigate link is removed, see [bridge.md](bridge.md#frigate)).

Rules:

- a camera whose stream Frigate already reads, under any name, is left as it
  is; with two bridges on the same RTSP port, a stream is the bridge's only
  on the host Netvue Bridge writes, so a Frigate camera written by hand with
  another host is not recognised then;
- cameras are offered one after the other, also those of several bridges,
  and the Frigate integration is reloaded only once if any of them was added;
- a camera later removed from Frigate does not come back, unless an
  instance is chosen meanwhile (another one, or the same after none);
- a name already taken in Frigate is never overwritten;
- if a camera's IPv4 changes (⋮ → **Reconfigure**, or automatic tracking),
  its bridge stream keeps its name: Frigate and its alerts need no change;
- renaming a camera in HA (**Reconfigure**, or the device page) or in the
  bridge (the name comes back to HA) changes its displayed name in Frigate
  (`friendly_name`, applied without a restart); its Frigate name, which
  designates its recordings, entities and alerts, does not change;
- with a bridge on another machine, the password of its URLs follows the
  bridge's token ([New bridge token](#new-bridge-token));
- nothing else is ever modified or deleted in Frigate;
- an authenticated URL (port 8971) is refused: give the Frigate integration
  the internal port URL, or add the camera with Frigate's wizard;
- a refused camera (name taken, authenticated port…) has an HA repair
  **_Camera_ not added to Frigate**, removed once the camera and its go2rtc
  stream are in Frigate; refused, or with Frigate unreachable, it is retried
  at each Netvue Bridge load and each Frigate start;
- a camera added without its go2rtc stream (Frigate interrupted or too slow)
  keeps that repair and gets its go2rtc stream at the next load or Frigate
  start; so does a camera not yet offered that Frigate reads under exactly
  its Netvue name with no go2rtc stream;
- live view sound and Frigate's microphone arrive only at its next restart;
- if the substream is disabled on the bridge (`NETVUE_SUB_STREAM=0`) after a
  camera was offered, fix its detection input in Frigate.

For cameras already in HA before Frigate was installed, choose the instance in
the Netvue Bridge settings.

At each Frigate start (MQTT message `<prefix>/available`, also received at each
Netvue Bridge load, `<prefix>` being Frigate's `mqtt.topic_prefix`, read from
its API at load; `frigate` when Frigate did not answer then, until the next
load; the HA MQTT integration is required, see
[MQTT](#mqtt)), Netvue Bridge finds each camera by the bridge stream it
reads and records its Frigate name: a camera renamed in Frigate, which
restarts it, is followed. It also gives each camera, in Frigate, the name it
has in HA: a displayed name changed in Frigate alone is replaced by the HA
one. It then offers the cameras Frigate could not take yet. Frigate announces
itself before its API answers, and takes minutes to start on a Raspberry Pi or a NAS: Netvue Bridge retries every 10 s for about
5 minutes (up to 10 when Frigate does not answer at all); a refusal (HTTP 4xx)
is not retried.

Cameras added this way have two motion masks, on the clock (top left) and the
Netvue logo (top right): they change the image every second, and Frigate
would take them for motion.

### New bridge token

With a bridge on another machine (**Connection to the bridge**), Frigate reads
its streams with a password derived from the bridge's token
([Network and security](./network-and-security.md#players-and-recorders-on-another-machine)).
When the token changes, HA asks for the new one (or takes it in
**Reconfigure**) and reloads Netvue Bridge. At that load and at each Frigate
start (MQTT required, as above), Netvue Bridge gives the new password to the
Frigate URLs that read the bridge streams of the cameras it offered: camera
inputs and go2rtc sources, under any name.

- Frigate 0.18 or later. Frigate restarts the FFmpeg processes of each
  changed camera, not itself: its other cameras keep recording. An input with
  the `audio` role (audio detection) keeps the old password until Frigate's
  next restart. go2rtc takes each changed stream's first source at once (live
  view), all of them (microphone, Opus sound) at Frigate's next restart.
- Each camera and each go2rtc stream is changed on its own: one Frigate
  refuses does not hold back the others.
- Only URLs on the bridge's address and RTSP port, user `netvue`, with a
  password derived from another token, and only once the bridge accepts HA's
  token: a password already set by hand for a token HA does not have yet is
  kept.
- Left as they are: another address for the bridge (a name instead of the
  address HA uses), another user, a `{FRIGATE_*}` variable in a go2rtc source,
  a camera never offered to Frigate (**Add to Frigate** unchecked), and a
  Frigate reading the bridge's loopback (`127.0.0.1`, without credentials).
- Frigate's API gives camera inputs with their `{FRIGATE_*}` variables
  replaced, and a camera's inputs are written together: the bridge inputs of a
  changed camera are written in clear, even one set with such a variable. So a
  camera is changed only if each of its inputs is a bridge URL exactly as
  Netvue Bridge writes it (`rtsp://netvue:<password>@<bridge>:<port>/<stream>`,
  with `_sd` or not, no options). Any other input (a microphone, a NAS,
  Frigate's own restream, even without credentials, or a bridge URL with
  options or a password set by hand) leaves the camera alone, with a warning
  in the HA log, so that no other secret is written in clear: give its bridge
  URLs the new password by hand.
- A go2rtc `ffmpeg:` source with options Frigate 0.18 restricts (`#input=`,
  `#raw=`) is refused once changed (warning in the HA log at each try): give
  it the new password by hand.
- Frigate unreachable, refusing a change, or changing a camera while Netvue
  Bridge reads its config (warning in the HA log): tried again at its next
  start and at the next Netvue Bridge load. The warnings give the HTTP status,
  never the request: its URL can hold the password.

### Zones and false detections

Without a zone, everything the camera sees can raise an alert: a car in the
street, a neighbor, a parked car redetected every time someone walks past it.
In Frigate, **Settings > Masks and zones**, draw a zone on the property only,
then make it required for alerts, detections, snapshots and AI descriptions:

```yaml
cameras:
  front:
    zones:
      property:
        coordinates: 0.2,0.5,0.8,0.6,0.8,1,0.2,1
    review:
      alerts:
        required_zones: [property]
      detections:
        required_zones: [property]
    snapshots:
      required_zones: [property]
    objects:
      genai:
        required_zones: [property]
```

A zone does not limit detection: Frigate tracks objects across the whole
image. With only the alerts limited, a passer-by in the street becomes a
detection, with a snapshot and an AI call for its description. With all four
settings, it appears only in **Explore**. A zone can count only some objects
(`objects: [car]`): for example a zone at the gate for cars, which parked
cars do not reach, and a zone on the yard for people. Frigate refuses a zone
with the same name as a camera.

In infrared fog, Frigate's free model took a whole car for a person, and its
open trunk for another car. A size filter (`objects.filters.person.max_area`)
would rule out the car (40 to 53% of the image), but a real person close to
the camera already covered 27% of it: the filter risks missing them. It is
better to let the AI verdict rule out these detections (see
[AI descriptions](https://github.com/mtx26/ha-blueprints/blob/main/docs/frigate-ai.md)).

YOLOv9 (`s` and `t`, 320×320, OpenVINO on CPU) was compared with the free
model on 229 real objects from the cameras: no more real people found and no
more false ones ruled out, for 60 to 100 ms per image instead of 13 ms on a
Ryzen 3 5400U. The default model is kept.

## Phone alerts

Netvue Bridge sends no notification: Frigate alerts on phones come from the
blueprints of [`mtx26/ha-blueprints`](https://github.com/mtx26/ha-blueprints).

When updating to 0.23.0, the Netvue Bridge alert options (phones, cameras,
objects, hours, absence, delay, wait for the AI, page) are removed at the
first load (up to 1.15.0; no longer used after), and "camera offline" alerts are no longer sent: set up the smart
notifications blueprint (BP2), and for a camera that drops, an automation on
the **HD stream unavailable** sensor ([example](./home-assistant.md#example-camera-unavailable-alert)). The
`fausse alerte` sub-labels already written stay in Frigate.

An object is seen only if Frigate tracks it (`objects.track`, `person` by
default). The cameras Netvue Bridge adds to Frigate follow Frigate's global
`objects.track`: set it in Frigate's configuration editor, for example
`[person, car, dog, cat]`. Cameras that earlier versions of Netvue Bridge
added keep their own `person`, `car`, `dog` and `cat`. Frigate's free detection model does not know packages or delivery
people: a [Frigate+](https://frigate.video/plus/) model is needed (`package`,
`amazon`, `ups`, `fedex`, `dhl`…).

## Measurements and limits

Local measurement (one camera, calm scene, 150 s test, OpenVINO on the
CPU): 5 frames/s analyzed, about 10 ms per inference, 5 to 9% of one core and
1.1 GB of memory, memory caches included; text search adds about 1.5 GB. Size
Frigate's memory limit for the number of cameras, and the retention of its
recordings for the disk.

Detecting on the HD stream at 1280×720 gives sharper notification snapshots
and sees smaller objects. Measured: decoding the HD stream costs 8% of one
core per camera against 1% for the substream, and about 30 MB of `/dev/shm`
per camera:

```yaml
cameras:
  garage:
    ffmpeg:
      inputs:
        - path: rtsp://127.0.0.1:8554/netvue_ab12cd34
          roles: [detect, record]
    detect:
      width: 1280
      height: 720
```

A camera set to "SD only" has no HD stream: it stays at 640×360. The HD
stream does not clearly improve AI descriptions
([HD stream and descriptions](https://github.com/mtx26/ha-blueprints/blob/main/docs/frigate-ai.md#hd-stream-and-descriptions)).

If the camera refuses the second session (substream), the bridge retries it
every minute and Frigate has no detection stream in the meantime. The
camera's **SD stream unavailable** sensor in HA then turns on: it watches
the `_sd` substream, whatever stream the camera's detection input in Frigate
reads.

**Level of evidence** (details in [Compatibility](./compatibility.md#frigate)):

- detection and recording in real use, in production since 2026-12-08:
  three cameras detected at 5 fps ([phase 78](https://github.com/mtx26/netvue-bridge/blob/ba769abef7b27f3dddec4d6e3425d5553215b41e/findings/phase78-audit-connexions.md));
  on 2026-12-14, 40 completed reviews and about 36 GB of recordings
  (passive read of production);
- microphone through Frigate's go2rtc: real (Frigate Cameras page, over 4G,
  [#53](https://github.com/mtx26/netvue-bridge/issues/53));
- new bridge token given to a Frigate on another machine: automated tests with
  a fake Frigate, written against the API of Frigate 0.18.4 (its source), not
  tried on a real Frigate ([#78](https://github.com/mtx26/netvue-bridge/issues/78));
- automatic camera addition by the integration: covered by automated tests
  only; in production, the cameras already existed in Frigate.

## See also

- [Installation](./installation.md)
- [How it works](./how-it-works.md)
- [Troubleshooting](./troubleshooting.md)
- [Frigate documentation](https://docs.frigate.video/) and its
  [Home Assistant integration](https://docs.frigate.video/integrations/home-assistant)
