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
Cameras, zones, tracked objects, playback, clips and exports are set in
Frigate: Netvue Bridge never reads or changes Frigate's configuration. For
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
   `rtsp://127.0.0.1:8564/{{ name }}` (the moved go2rtc port).
4. Add each camera to Frigate ([Add a camera](#add-a-camera)), then reload
   the Frigate integration, which creates the entities of new cameras when it
   loads.
5. Set zones and tracked objects in Frigate; for phone alerts, see
   [Phone alerts](#phone-alerts).

## MQTT

Frigate publishes its events on MQTT; the Frigate integration and alert
automations receive them through the HA MQTT integration. Netvue Bridge does
not use MQTT and does **not** provide a broker, and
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

## Add a camera

A camera of the bridge is added in Frigate like any RTSP camera, with
Frigate's **Add Camera** wizard or in its configuration editor. Its stream
name (`netvue_ab12cd34` below) and its URLs are in the bridge's
[web interface](./bridge.md#web-interface), which copies them, and in
`GET /api/v1/status`; the stream name never changes, whatever the camera's
name or address.

```yaml
go2rtc:
  streams:
    entrance:
      # The microphone opens its own connection: go2rtc 1.9.14 cannot add it
      # to a playing one. WebRTC has no AAC: the sound is converted to Opus.
      - rtsp://127.0.0.1:8554/netvue_ab12cd34#backchannel=0
      - rtsp://127.0.0.1:8554/netvue_ab12cd34
      - ffmpeg:entrance#audio=opus
cameras:
  entrance:
    friendly_name: Entrance
    ffmpeg:
      inputs:
        - path: rtsp://127.0.0.1:8554/netvue_ab12cd34_sd
          roles: [detect]
        - path: rtsp://127.0.0.1:8554/netvue_ab12cd34
          roles: [record]
      output_args:
        record: preset-record-generic-audio-copy
    detect:
      enabled: true # off by default since Frigate 0.18
      width: 640
      height: 360
    motion:
      mask:
        timestamp:
          friendly_name: Timestamp
          coordinates: 0.02,0.02,0.37,0.02,0.37,0.13,0.02,0.13
        logo:
          friendly_name: Netvue logo
          coordinates: 0.8,0.02,0.98,0.02,0.98,0.13,0.8,0.13
```

- **Address.** `127.0.0.1` without credentials for a Frigate on the bridge's
  host network. On another machine:
  `rtsp://netvue:<password>@<bridge IPv4>:8554/…`, with the password derived
  from the bridge's token
  ([Network and security](./network-and-security.md#players-and-recorders-on-another-machine)).
  When the token changes, replace the password in each of these URLs, in the
  camera inputs and the go2rtc sources.
- **Detection** on the `_sd` substream at 640×360, with the size given:
  without it Frigate probes the stream, and falls back to 1280×720 until its
  restart when the stream is not published yet. For an HD camera of a bridge
  with `NETVUE_SUB_STREAM=0`, or for sharper snapshots, detect on the main
  stream ([Measurements and limits](#measurements-and-limits)).
- **Recording** of the main stream with its sound.
- **go2rtc stream** named like the camera, for Frigate's live view with
  sound and the microphone.
- **Motion masks** on the clock (top left) and the Netvue logo (top right):
  they change the image every second, and Frigate would take them for
  motion. Check their place on your camera's image in **Settings > Masks and
  zones**.
- **Names.** The camera's name in Frigate (`entrance`) designates its
  recordings, entities and alerts; `friendly_name` is the name Frigate
  shows. Neither follows a rename in Home Assistant or in the bridge.
- A camera whose IPv4 changes keeps its bridge stream: nothing changes in
  Frigate. A camera removed from the bridge stays in Frigate until you
  remove it there.

Up to 1.17, the Home Assistant integration added the cameras to Frigate by
itself and kept their names and RTSP password there. This link is removed:
the cameras it added stay in Frigate as they are, and are yours to change.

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
default): set it once for all cameras in Frigate's configuration editor, for
example `[person, car, dog, cat]`. A camera with its own `objects.track`
keeps it. Frigate's free detection model does not know packages or delivery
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
- the camera configuration of [Add a camera](#add-a-camera): the shape used
  in production, on the bridge's host (one camera detects on `_sd`, two on
  the main stream; mask coordinates adjusted per camera); with the bridge's
  RTSP password, on another machine, isolated tests only
  ([Compatibility](./compatibility.md#frigate)).

## See also

- [Installation](./installation.md)
- [How it works](./how-it-works.md)
- [Troubleshooting](./troubleshooting.md)
- [Frigate documentation](https://docs.frigate.video/) and its
  [Home Assistant integration](https://docs.frigate.video/integrations/home-assistant)
