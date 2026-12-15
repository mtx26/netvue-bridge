# Netvue Bridge — English guide

Netvue Bridge makes **Netvue** (Vigil) cameras work locally, without the cloud,
in **Home Assistant** and **Frigate**. It provides live view, sound, the
microphone, detection and recording. The full documentation is in French
([wiki](../README.md)). This page covers the install paths, remote readers,
updates and the main limits; the detailed troubleshooting, the repairs and
Frigate's MQTT setup are only in French.

```text
Netvue cameras ──(LAN, Netvue protocol)──► netvue-bridge (Go)
                                            │ camera list (the reference), web page
                                            │ API  :8765 ◄──► Home Assistant integration (optional)
                                            │ RTSP :8554 (1080p + sound + mic, 360p _sd)
                 ┌──────────────────────────┼──────────────────────────┐
                 ▼                          ▼                          ▼
    Frigate (detection,        Home Assistant through its go2rtc   Other RTSP players
    recording, playback)       (live view, microphone)             (VLC, NVR, go2rtc…)
```

The bridge holds the cameras and works alone; the optional Home Assistant
integration follows its list both ways (a camera added, changed or removed in
the bridge is in Home Assistant too, and the other way round), with one name
per camera. The bridge acts like a standard RTSP IP camera. By default its API and RTSP
server listen on `127.0.0.1` only, without authentication. The Netvue
protocol it speaks is not encrypted, so use it on a trusted LAN only.

## Requirements

- Linux on amd64 or arm64, with Docker.
- The host and the cameras on the same LAN.
- The bridge must use `network_mode: host`: camera discovery is a UDP
  broadcast.

## 1. The bridge alone (Docker Compose)

```bash
curl -fsSLO https://raw.githubusercontent.com/mtx26/netvue-bridge/main/deployment/compose.yaml
NETVUE_SOURCE=192.168.1.10 docker compose up -d   # this host's LAN IPv4
```

Open the bridge's web interface at `http://127.0.0.1:8765/` on its host (from
another computer: `ssh -L 8765:127.0.0.1:8765 <server>`). The first visit
creates the administrator account. Then search for or add the cameras, watch
them live and copy their RTSP URLs
([details](../bridge.md#interface-web)). You can also add a camera through
the API, then play `rtsp://127.0.0.1:8554/front` in VLC or FFmpeg (over TCP):

```bash
curl -X POST http://127.0.0.1:8765/api/v1/cameras \
  -d '{"host": "192.168.1.20", "stream_name": "front"}'
```

The sub-stream is at `…/front_sd` (360p, no sound). API reference:
[bridge.md](../bridge.md#api-http-serve).

On Home Assistant OS, install the bridge as an app instead: add the
repository `https://github.com/mtx26/netvue-bridge` under **Settings → Apps →
App store → ⋮ → Repositories**, install **Netvue Bridge**, set its `source`
option to the host's LAN IPv4 and start it
([details](../installation.md#variante--home-assistant-os-application)).
Ports 8554 and 8765 of the host must be free. The Frigate app is not on the
host network and cannot read the bridge: this combination is not supported.

## 2. Portainer stack (bridge + Frigate)

Deploy [deployment/go-stack.yaml](../../deployment/go-stack.yaml) with
`NETVUE_NODE` (the swarm node) and `NETVUE_SOURCE` (its LAN IPv4). Details
and updates are in [installation.md](../installation.md).

## 3. Home Assistant (Marketplace)

1. Home Assistant installs the integration through its **Marketplace**
   (formerly HACS), which follows the versions published on GitHub. In the
   Marketplace, **⋮ → Custom repositories**: add
   `https://github.com/mtx26/netvue-bridge`, category **Integration**.
   Install **Netvue Bridge**, then restart Home Assistant.
2. **Settings → Devices & services → Add integration → Netvue Bridge**. For
   the microphone and video away from home, set up a relay in Home Assistant
   itself, for every camera (Frigate included): the community
   [Cloudflare TURN](https://github.com/luiscast84/ha-cloudflare-turn)
   integration, `web_rtc: ice_servers`, or Nabu Casa. Netvue has no TURN
   setting since 0.24.0.
3. **Add a camera**: pick one found on the LAN, or type its IPv4.

**Quality**: each camera has an HD stream (the camera's resolution, with sound) and an SD
sub-stream `_sd` (360p, no sound) for detection. On a weak Wi-Fi link, add
the camera in SD only: one 360p stream then serves both.

**Audio**: the camera's sound comes with the HD stream. The microphone goes
through Home Assistant's player (Labs → Two-way audio, HTTPS). According to the
app (APK), the camera is half-duplex; only Vigil cameras are confirmed.

## 4. Network and security

By default the bridge's API (8765) and RTSP (8554) listen on `127.0.0.1`
only, without authentication: any process on the host network can use them.
Without a token, the API also refuses a `Host` header other than
`127.0.0.1`, `localhost` or `[::1]` (421). Details: [Réseau et
sécurité](../reseau-et-securite.md) (French).

Home Assistant on another machine:

1. Give the bridge a random token file of at least 16 characters:
   - `openssl rand -hex 32`, stored as a Docker secret (Portainer:
     **Secrets → Add secret**, name `netvue_api_token`);
   - point `NETVUE_API_TOKEN_FILE` to it (`/run/secrets/netvue_api_token`);
   - add `--listen 0.0.0.0:8765 --rtsp-listen 0.0.0.0:8554` to the `serve`
     command (the YAML is in the French page above).
2. In Home Assistant, enter the bridge URL and the token under
   **Reconfigure → Connection to the bridge**. Cameras, entities and stream
   names are kept.

Netvue Bridge then offers the cameras to the chosen Frigate instance at that
same address, with the RTSP credentials below: any Frigate reaching the bridge
on the LAN reads them. With the bridge on Home Assistant's machine (no
Connection set), it writes `127.0.0.1`, readable only by a Frigate on the
bridge's host network. A camera offered earlier keeps its old source in
Frigate: fix it by hand.

The token travels in clear over HTTP and RTSP is not encrypted, so stay on
the LAN or use a VPN. Never expose these ports to the Internet.

Readers and recorders on another machine (a NAS, VLC, another Frigate) need
the same token and `--rtsp-listen 0.0.0.0:8554`. They read the streams over
RTSP/TCP at `rtsp://netvue-view:<password>@<bridge IPv4>:8554/<stream>` (add
`_sd` for the sub-stream), where the password is the first 32 hex characters
of `HMAC-SHA256(token, "netvue-bridge rtsp view")`:

```bash
printf 'netvue-bridge rtsp view' | openssl dgst -sha256 -hmac "$(tr -d '[:space:]' < /path/to/token)" | awk '{print substr($NF, 1, 32)}'
```

`netvue-view` only plays the streams: off the loopback, the backchannel is
never offered to it. The user `netvue`, with `HMAC-SHA256(token, "netvue-bridge rtsp")`, also
talks through the camera: give it only to trusted software that needs the
microphone. Neither password administers the bridge. They are shared by all
remote readers: to revoke them, change the bridge's token and enter it again
in Home Assistant.

Generic examples for a stream named `front` (on the bridge's host, use
`127.0.0.1` without credentials; elsewhere,
`netvue-view:<password>@<bridge IPv4>`). Frigate, as Netvue Bridge offers the
camera (validated on real cameras):

```yaml
cameras:
  front:
    ffmpeg:
      inputs:
        - path: rtsp://127.0.0.1:8554/front_sd
          roles: [detect]
        - path: rtsp://127.0.0.1:8554/front
          roles: [record]
      output_args:
        record: preset-record-generic-audio-copy
    detect:
      enabled: true # off by default since Frigate 0.18
      width: 640
      height: 360
      fps: 5
    objects:
      track: [person, car, dog, cat]
    motion:
      mask: # clock and logo of the image
        timestamp:
          coordinates: 0.02,0.02,0.37,0.02,0.37,0.13,0.02,0.13
        logo:
          coordinates: 0.8,0.02,0.98,0.02,0.98,0.13,0.8,0.13
```

go2rtc, MediaMTX, VLC and recorders (Agent DVR, ZoneMinder, Shinobi,
motionEye, Scrypted): tried settings and limits in
[Recorders and other software](./recorders.md).

## 5. Frigate and optional generative AI

Frigate reads the `_sd` stream for detection and the main stream for
recording. Netvue Bridge can offer each camera once to the Frigate instance chosen in
its settings (Frigate section; "Add to Frigate" in the camera form, on by
default), then keeps its name there; it never removes anything nor touches
zones, AI or recording ([details](../frigate.md#ajout-automatique-des-caméras)).
Frigate starts without MQTT: set up a broker, Frigate's `mqtt:` block and
Home Assistant's MQTT integration first ([steps](../frigate.md#mqtt), French).
The bridge itself knows nothing of Frigate. Generative AI
is set in Frigate alone: provider, model, prompt and JSON schema. Netvue
Bridge never writes them. There are three paths:

| Path | What leaves your network | What works |
|---|---|---|
| No generative AI | Nothing | Frigate alerts on detected objects |
| Local model (Ollama) | Nothing | Descriptions; false-alert and delivery verdicts if the model follows the JSON schema (`runtime_options.format`) |
| Remote provider (Gemini, OpenAI, Azure) | Snapshots of each described object | The same, with `response_json_schema` (Gemini) or `response_format` (OpenAI/Azure) |

Netvue Bridge sends no notification (since 0.23.0): phone alerts come from
the BP2 "Frigate Smart Notifications" blueprint of
[`mtx26/ha-blueprints`](https://github.com/mtx26/ha-blueprints), alone or
with BP1, which marks false positives. The blueprints read the fields
`description`, one boolean per object label (for example `person`) and
`delivery`; the [BP1 guide](https://github.com/mtx26/ha-blueprints/blob/main/docs/bp1.en.md#expected-json-answer)
describes what each field does. Examples: [frigate-ia.md](../frigate-ia.md) (French; the YAML blocks
are the same in any language).

## Troubleshooting

- **Bridge unreachable**: is the bridge running on the same host, and is the
  token right for a remote bridge?
- **Camera keeps reconnecting**: is its IPv4 right? Is the Netvue app open
  on a phone? The cameras accept a limited number of sessions.
- **Refused, 401**: the bridge has a token and the request lacks it. Enter
  it again in Home Assistant (**Reconfigure → Connection to the bridge**),
  or log in again in the web interface. An RTSP reader on another machine
  needs the user `netvue` and the password above.
- **Refused, 421**: the bridge has no token and was called by a name other
  than `127.0.0.1`, `localhost` or `[::1]`.
- **Logs**: `docker compose -f deployment/compose.yaml logs netvue-bridge`,
  `docker service logs <stack>_netvue-bridge` in a stack, or **Settings →
  Apps → Netvue Bridge → Log** on Home Assistant OS.
- **Repairs** in Home Assistant: **Netvue bridge outdated** means the bridge
  is older than the integration: update the bridge.

The French [troubleshooting page](../depannage.md) goes from symptom to
cause.

## Backup and restore

The cameras (`cameras.json`) and the web administrator (`admin.json`) live in
the bridge's volume: `netvue-bridge-data` with Docker Compose,
`<stack>_netvue-bridge-data` in a Portainer stack (`docker volume ls`). The
API token, if used (bridge on another
machine), is a Docker secret to back up apart, outside Git.

Backup (steps 1, 2 and 4) and restore (steps 1, 3 and 4) are separate; in a
stack, run them on the bridge's node (`NETVUE_NODE`), which holds the volume.

1. Stop the bridge: `docker compose stop`, or scale a stack's service to 0
   (`docker service scale <stack>_netvue-bridge=0`), as Swarm restarts it
   otherwise.
2. Archive the volume and check the archive holds `cameras.json` (a wrong
   volume name creates an empty volume and an empty archive, without error):

   ```bash
   volume=netvue-bridge-data # <stack>_netvue-bridge-data in a stack
   docker run --rm -v "$volume:/data:ro" -v "$PWD:/backup" busybox tar -C /data -cf /backup/netvue-bridge-data.tar .
   tar -tf netvue-bridge-data.tar | grep cameras.json
   ```

3. Restore, into a new or empty volume, before starting the bridge:

   ```bash
   docker run --rm -v "$volume:/data" -v "$PWD:/backup:ro" busybox tar -C /data -xpf /backup/netvue-bridge-data.tar
   ```

4. Start the bridge again (`docker compose start`, or scale back to 1).

The restarted bridge finds its cameras, names and administrator again, with
no duplicate, and saves its changes again (`scripts/restore-check.sh`,
isolated check with the public example's settings and two simulated
cameras). Home Assistant backs itself up with its own backup feature, which
includes the HA OS app.

## Updates and rollback

- **Order**: bridge and integration go together, at the same `X.Y.Z`.
  Update the integration first, then the bridge. An integration newer than
  the bridge only reads it (repair **Netvue bridge outdated**). An
  integration older than 0.24.0, Netvue Local included, silently removes
  from a 0.24.0 or newer bridge the cameras added in its web page.
- **Updating the bridge**: Portainer stack, update with **Re-pull image**;
  Docker Compose, `docker compose -f deployment/compose.yaml pull && docker compose -f deployment/compose.yaml up -d`;
  Home Assistant OS app, **Settings → Apps → Netvue Bridge → Update**.
- **Channels**:
  - `latest` and `X.Y.Z` are stable releases, published from a `vX.Y.Z` tag
    together with the GitHub release that the Marketplace offers;
  - `edge` and `sha-<commit>` follow `main`.
- **Bridge**: to stay on a version or go back, set
  `ghcr.io/mtx26/netvue-bridge-go:X.Y.Z`. Before the stable channel, use
  `sha-<commit>` of a commit pushed to `main` whose CI passed (check GHCR).
- **Netvue Bridge**: in the Marketplace, **Redownload** and pick the version, then
  restart Home Assistant. Going back below 0.22.0 is not possible once
  migrated.
- **From Netvue Local (0.21.0 and earlier)**: back up Home Assistant. The
  Marketplace of Home Assistant 2026.12 refuses the update (domain changed):
  uninstall the old version, install Netvue Bridge, restart, then **Add
  integration → Netvue Bridge**. Uninstalling removes the code, not the
  entry: never delete the Netvue Local entry, its devices or entities (in the
  real run of [#24](https://github.com/mtx26/netvue-bridge/issues/24) it vanished during this step, cause unknown: restore the
  backup if it is gone). The wizard
  migrates the Netvue Local entry for good: cameras, devices, entity ids,
  names are kept (not the TURN key, removed in 0.24.0, nor the alert options:
  set up BP2), and so are automations and dashboards. A copy of the old entry,
  which may hold an old TURN key, stays in
  `.storage/netvue_bridge.migration`: delete it once the migration is done. An interrupted migration resumes at the next
  start. Then delete the old `custom_components/netvue_local` folder.
  Before the migration, never use the "integration not found" repair's
  button that removes old configurations: it deletes the entry, its devices
  and entities. Entries from before 0.6 need Netvue Local 0.21.0 first.
- Details: [installation](../installation.md#mettre-à-jour),
  [release notes per version](../testing.md#notes-par-version) and the
  [Netvue Local migration](../migration-netvue-local.md) (French).

## Licence

Netvue Bridge is released under the [MIT licence](../../LICENSE). You may
reuse it, commercially too, if you keep the copyright and licence notice.

Third-party components keep their own licences:

- Go libraries: gortsplib, mediacommon, pion, astits and go-astikit under MIT; Google
  uuid, gorilla/websocket and golang.org/x under BSD.
- The bridge image ships FFmpeg, built without GPL parts, under the LGPL 2.1
  or later, on a Debian `bookworm-slim` base with its own package licences.
- Home Assistant, Frigate and go2rtc are separate projects with their own
  licences.

Compatibility is documented from synthetic tests and a few real cameras. It
is not a guarantee for every model.
