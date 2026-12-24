# Netvue Go bridge

Reference for the `netvue-bridge` program: commands, options, ports, HTTP
API, web interface, RTSP server and video limits. To install it, see
[Installation](./installation.md); to understand its role, see
[How it works](./how-it-works.md).

## Build and test

Go 1.26+, from the repository root:

```sh
go build ./cmd/netvue-bridge
go test ./...
```

Full test strategy: [Tests and development](./testing.md). No test may
receive the address of a real camera.

## Commands

| Command | Use |
|---|---|
| `serve` | Production: HTTP API, web page, RTSP server; per camera, two sessions in `hd` quality, one in `sd` |
| `run` | One camera supervised until Ctrl+C or SIGTERM, served at the `--rtsp` address |
| `test` | Session bounded by `--duration` |
| `healthcheck` | Image health check ([details](#version-and-health-check)) |
| `announce` | Home Assistant OS app only: tells the Supervisor where the bridge answers ([details](#version-and-health-check)) |

```text
netvue-bridge serve --source 192.168.1.10 --listen 127.0.0.1:8765
netvue-bridge test --source 192.168.1.10 --camera 192.168.1.20 \
  --rtsp rtsp://127.0.0.1:8560/netvue_test --duration 15s
netvue-bridge run --source 192.168.1.10 --camera 192.168.1.20 \
  --rtsp rtsp://127.0.0.1:8560/netvue_test
```

- `test` and `run` contact a **real camera**: use them only with
  authorization, never in parallel with a `serve` that manages the same
  camera, and on a port other than the one of `serve`.
- The duration of `test` includes discovery, authentication and publication;
  the first video frame must arrive within 15 s.
- `run` and `serve` retry recoverable errors with no limit on the number of
  attempts, spaced further and further apart up to 30 s (`serve`: `NETVUE_RETRY_MAX_DELAY`), and again after 2 s
  when the dropped session had published at least 30 s of video
  ([delays](./netvue-connections-and-reconnection.md#reconnection)); a fatal
  error stops `run`, as it does `test`.
- The microphone goes through the RTSP backchannel of `serve`.

## Options and variables

| Option | Commands | Default | Role |
|---|---|---|---|
| `--source` | `serve`, `run`, `test` | required | Local IPv4 on the cameras' network: discovery interface |
| `--listen` | `serve` | `NETVUE_LISTEN`, else `127.0.0.1:8765` | API and web page; `127.0.0.1` or all interfaces (`0.0.0.0`, `::`), the latter only with the token. The image health check queries the port of `NETVUE_LISTEN`: a flag on another port logs a warning at startup, and Docker reports the bridge unhealthy |
| `--rtsp-listen` | `serve` | `NETVUE_RTSP_LISTEN`, else `127.0.0.1:8554` | RTSP; `127.0.0.1` or all interfaces, any port; all interfaces only with the token. Home Assistant follows the port from the status; a camera already in Frigate or another reader keeps the old URL: change it there |
| `--camera` | `run`, `test` | required | Camera IPv4 |
| `--rtsp` | `run`, `test` | required | Publication URL: loopback host, explicit port, path |
| `--duration` | `test` | required, positive | Session duration |

| Variable | Default | Role |
|---|---|---|
| `NETVUE_LISTEN` | `127.0.0.1:8765` | Default of `--listen`, also read by the health check: set the API port here in a container |
| `NETVUE_RTSP_LISTEN` | `127.0.0.1:8554` | Default of `--rtsp-listen` |
| `NETVUE_CAMERAS_FILE` | none: cameras forgotten at restart, no web page | Camera list (`/data/cameras.json` in the stack, volume `netvue-bridge-data`); `admin.json`, `bridge_id`, the Netvue accounts `cloud.json` and the deleted cameras `ignored.json` sit next to it |
| `NETVUE_API_TOKEN_FILE` | none: loopback only | API token file, at least 16 characters; required to listen outside loopback ([Network and security](./network-and-security.md)) |
| `NETVUE_SUB_STREAM` | substream enabled | `0` disables the `_sd` substream: one session per camera (CI E2E scenario) |
| `NETVUE_VIDEO_SILENCE_TIMEOUT` | `30s` | `15s` to `2m`. A session without video for this long ends and reconnects; raise it for a camera on a link that stalls longer |
| `NETVUE_RETRY_MAX_DELAY` | `30s` | `2s` to `5m`. Longest wait between reconnection attempts |
| `NETVUE_FAILED_RETRY_DELAY` | `1m` | `10s` to `1h`. Wait before a camera stopped by a fatal error, or a failed substream, is tried again |
| `NETVUE_STALE_AFTER` | `10s` | `2s` to `2m`, shorter than the video silence. Time without a frame before a stream shows `degraded` (substream: `unavailable`) |
| `NETVUE_TALK_MAX_DURATION` | `1m` | `10s` to `10m`. Longest continuous speech through the microphone; the speaker then stays muted until a pause |
| `NETVUE_WEB_SESSION_TTL` | `168h` (7 days) | `1h` to `2160h` (90 days), a duration such as `72h` (no `d` unit). How long a web page login lasts |
| `NETVUE_WEB_MAX_VIEWERS` | `4` | `1` to `32`. Simultaneous live views of the web page, each an FFmpeg process |
| `NETVUE_ALLOW_NONPRIVATE` | `0` | `1` lets `serve` also accept cameras and a `--source` outside the private ranges (any unicast IPv4 but link-local `169.254.x.y`): a camera whose own address is not private, `100.64.x.y` on a VPN for example, routed without NAT from `--source` (the camera must announce the address it is reached at). The search on the network covers only the `--source` subnet; such a camera is added by its address. The protocol is not encrypted: only through an encrypted VPN or a routed private link, never for a camera exposed to the Internet ([Network and security](./network-and-security.md#cameras-and-container)) |
| `NETVUE_CHECK_INTERVAL` | `5m` | `1m` to `1h`. Wait between two checks of the cameras: the bridge reads its Netvue accounts when it has some, then adds and moves the cameras ([cameras added by themselves](#cameras-added-by-themselves)); when no account answers, it retries after 1 min, doubling up to 1 h (one account's outage only marks it unreachable). Named `NETVUE_CLOUD_INTERVAL` up to 1.12 |
| `NETVUE_AUTO_ADD_LAN` | `1` | `0` stops the bridge from adding by itself the cameras that answer a search of the network, which it then runs every `NETVUE_CHECK_INTERVAL`, with or without a Netvue account ([cameras added by themselves](#cameras-added-by-themselves)) |
| `NETVUE_AUTO_ADD_RELAY` | `all` | Which cameras of its Netvue accounts the bridge adds by itself when they do not answer on the network, read through the Netvue relay: `all`, `owner` only those an account owns (not those shared with it), `0` none |
| `NETVUE_RELAY_AFTER` | `2m` | `30s` to `24h`. Time without video after which a LAN camera that no longer answers a search moves to the Netvue relay; `0` never moves it. Checked every `NETVUE_RETRY_MAX_DELAY` |
| `NETVUE_DISCOVERY_DURATION` | `2s` | `1s` to `20s`. How long a search of the cameras on the network (web page, Home Assistant) waits for their answers; raise it if a camera answers late, through a Wi-Fi repeater for example |
| `NETVUE_MDNS` | `1` | `0` stops the bridge from announcing itself on the LAN. With `1`, a bridge whose API listens on all interfaces (`NETVUE_LISTEN`, so with a token) announces the mDNS service `_netvue-bridge._tcp` on the interface of `--source`: its API port and its `instance_id`, never the token. Home Assistant then [offers the bridge](./home-assistant.md#bridge-found-by-itself). Nothing is announced for an API on `127.0.0.1`. Needs the host network and UDP 5353; a failure is only logged |
| `TZ` | UTC | Time zone of the log times, for example `Europe/Brussels`; the image includes the zones |

The test variables (`NETVUE_TEST_*`, `NETVUE_REQUIRE_INTEGRATION`) are in
[Tests](./testing.md#go-tests). The bridge has no TURN setting: see
[Remote access](./remote-access.md).

## Ports

| Port | Protocol | Direction | Role |
|---|---|---|---|
| 8765 by default | TCP | inbound | API and web page (`--listen`) |
| 8554 by default | TCP | inbound | RTSP (`--rtsp-listen`); no UDP |
| 36868 | UDP | outbound broadcast, inbound replies | Camera discovery |
| 5353 | UDP | multicast, both ways | mDNS announcement of the bridge, only with an API on the LAN (`NETVUE_MDNS`) |
| announced by the camera (5555 observed) | TCP | outbound | Camera session: login, LIVE, media, microphone |

Who can reach the API and RTSP, token and credentials of remote players:
[Network and security](./network-and-security.md).

## HTTP API (`serve`)

Listens on `--listen`, JSON. `{host}` is the camera IPv4. With a token, every
request carries `Authorization: Bearer <token>`.

| Method and path | Role |
|---|---|
| `GET /api/v1/status` | `{"version": "…", "revision": <integer>, "instance_id": "…", "rtsp_port": 8554, "cameras": [...], "accounts": [{"email": "…", "state": "…"}]}`: bridge version, revision of its code, identity, RTSP port, state of all cameras and of the Netvue accounts |
| `GET /api/v1/cameras/{host}` | State of one camera (404 if absent) |
| `POST /api/v1/cameras` | Adds `{host, stream_name, quality, name}` and starts it. Idempotent: 202 if added; 200 if already present with the same stream name and quality, its `name` then applied; 409 if present with another stream name or quality, or if the stream name is taken |
| `PATCH /api/v1/cameras/{host}` | Edits `{host, quality, name}` in place, each optional: new address or quality, the session restarts, except for a stopped camera, which uses them at its next start; the stream name stays. 200; 404 if absent; 409 if the address is taken |
| `POST /api/v1/cameras/{host}/start` | Restarts a stopped or failed session: 202 if it restarts, 200 otherwise (an asleep camera stays asleep: only its `sleep` setting wakes it) |
| `POST /api/v1/cameras/{host}/stop` | Stops the session without removing the camera |
| `DELETE /api/v1/cameras/{host}` | Stops and removes the camera: `{"status": "deleted"}`, 404 if absent |
| `GET /api/v1/cameras/{host}/live.mp4` | Live view as fragmented MP4 (`?quality=sd`: substream), copied by FFmpeg without re-encoding; at most 4 live views by default (`NETVUE_WEB_MAX_VIEWERS`, 503 beyond), 502 if the RTSP stream is missing |
| `GET /api/v1/cameras/{host}/still.jpg` | One JPEG image of the camera, decoded by FFmpeg from a keyframe of its substream while it runs, otherwise of its main stream (at most 960 pixels wide). One at a time: each request has 15 s for its turn and its keyframe; 503 if its turn does not come or FFmpeg is missing, 502 if no keyframe comes or the RTSP stream is missing |
| `PUT /api/v1/cloud/accounts` | Adds a Netvue account `{email, password}`, or replaces the one of that e-mail (case ignored), once the cloud accepts the login, and reads the cloud at once: 200 `{"email": "…", "state": "connected"}`; 422 `{"error": "netvue_login_refused"}`; 502 `{"error": "netvue_unreachable"}`, also after 25 s without an answer (Home Assistant waits 30 s); 400 without `NETVUE_CAMERAS_FILE` or an e-mail. A refused replacement leaves the account as it was |
| `DELETE /api/v1/cloud/accounts/{email}` | Forgets the account of that e-mail (case ignored, escaped in the path) and what it read; another account may then serve its cameras: 204; 404 `unknown_account` |
| `POST /api/v1/cloud/signup` | Creates a Netvue account `{email, password, locale}` (`locale` two lowercase letters, `en` by default, the language of Netvue's e-mails), then, a second later as the app does, adds it as `PUT /api/v1/cloud/accounts`, with its replies. 400 `password_rule` for a password without 8 characters, an uppercase letter, a lowercase letter and a digit, in ASCII (the Netvue app's rule, checked before anything is sent); 409 `netvue_account_exists` when Netvue already has the e-mail (the app then offers its sign-in); 422 `netvue_signup_refused` for any other refusal of Netvue; 502 `netvue_unreachable` |
| `POST /api/v1/cloud/password-reset` | Has Netvue e-mail `{email}` the link to its own page, where a new password is chosen, for an account of the bridge or not: 204, also when Netvue answers that it sent one less than a minute ago; 404 `{"error": "netvue_no_account"}` for an e-mail without a Netvue account; 502 `netvue_unreachable`; 400 without an e-mail. The bridge keeps nothing and the old password stays valid until changed: the new one is given by `PUT /api/v1/cloud/accounts` ([Netvue cloud](./netvue-cloud.md)) |
| `GET /api/v1/cameras/{host}/cloud/shares` | The camera's shares, through the account that owns it: 200 `{"shares": [{"id", "user", "enabled"}]}`, `user` as Netvue names the invitee (its user name). 403 `owner_only` when the camera is served by a shared account; 404 `camera_not_served` when no account of the bridge has the camera; the other errors as a setting write |
| `POST /api/v1/cameras/{host}/cloud/shares` | Shares the camera with `{user}`, a Netvue user name or e-mail; the invitee accepts nothing and sees the camera at once: 201 `{"id", "user", "enabled": true}`. 400 `user_required` without a user or beyond 254 characters; 422 `netvue_no_such_user`, `own_account` (the invitee owns the camera); 409 `already_shared`; then as `GET` |
| `PUT /api/v1/cameras/{host}/cloud/shares/{id}` | Pauses or resumes a share, `{enabled}`: 204; 404 `unknown_share` when `id` is not one of the camera's shares, read first (stopped elsewhere, another camera's, or not a number); errors as `GET` |
| `DELETE /api/v1/cameras/{host}/cloud/shares/{id}` | Stops a share: 204; 404 `unknown_share` as `PUT`; errors as `GET` |
| `POST /api/v1/cameras/{host}/cloud/leave` | Removes the camera from the shared account that serves it, then reads the cloud: another of the bridge's accounts may serve it. 204; 409 `not_shared` when the serving account owns it (the bridge does not unbind a camera from its owner); 404 `camera_not_served` as the shares; the other errors as a setting write |
| `PUT /api/v1/cameras/{host}/cloud/settings/{key}` | Changes one setting `{value}` (the form of `settings.{key}.value`; `null` clears the sleep or floodlight schedule): 200 `Camera`. The bridge reads the camera afresh, sends that key alone, then reads it back after 1, 3 and 6 s until the camera shows it; the camera returned holds what was then read: a value the camera has not applied yet (asleep, for instance) is the former one, or the value asked with `pending: true` for a setting of the camera's shadow. A wake (`sleep` false) answers once the camera's first frame arrives, 10 s at most, so that a client reading the stream right after it finds it. 404 for an unknown camera, one that no account of the bridge has (`camera_not_served`), a setting it lacks or a read-only one (`writable: false`); 403 `owner_only` for a shared account, `netvue_refused` when the cloud refuses; 400 for a bad value, `category_needed` for turning off `alert_all_motion` while no category is chosen, or the last category while `alert_all_motion` is off (the Netvue app asks for one too); 422 `netvue_login_refused` when Netvue refuses the account (as during a read, its password is not tried again); 502 `netvue_unreachable`, also after 25 s without an answer. One write at a time, never during a cloud read |
| `POST /api/v1/cameras/{host}/cloud/commands/{command}` | Sends one of the camera's `commands` once: 200 `{"result": …}`, `null` except for `scan_wifi`, which gives `{"networks": [{"ssid", "signal_dbm", "secured"}]}`, one per name at its best signal, the best first. `change_wifi` takes `{ssid, password}` (SSID of 1 to 32 bytes; password empty for an open network, else 6 to 64 characters), sent to the camera alone, never logged or kept; nothing tells whether the camera joined the network. After `install_firmware`, the bridge reads the cloud every 10 s, for 15 min at most, until the camera runs the new version and its `upgrade_state` no longer shows a step. Same errors and limits as a setting write; 404 also for a command not offered now |
| `POST /api/v1/discovery` | UDP broadcast on the `--source` network, listening for 2 s (`NETVUE_DISCOVERY_DURATION`); `{"cameras": [{"host": "…", "connection_port": 5555, "metadata": {…}}], "relay": [{"host": "relay-…", "name": "…", "serial_number": "…"}]}`; with `?relay=1`, `relay` lists the cameras of the Netvue accounts that neither the bridge has nor the search found ([relay cameras](#relay-cameras)), none from an account that does not answer within 25 s; 409 if a search is already running |
| `POST /api/v1/wifi-qr` | The Wi-Fi QR code a new or reset camera reads, `{ssid, password, language}` (SSID of 1 to 32 bytes, password of at most 63 and without a space, as the Netvue app; no line break; `language` among `en zh de es fr it ja pt ru` or empty for another one, as the app sends it): a PNG in UTF-8, as the Netvue app draws it, 12 pixels per module, not cached. The password only passes through: never stored or logged |
| `POST /api/v1/setup/label` | Reads the serial number from a photo of the camera's label (JPEG or PNG body of 24 MiB at most, sent within 60 s): 200 `{"serial"}`. One photo at a time. 422 `label_unreadable` when no QR code is read, `not_a_label` when it does not hold 16 digits; 415 `unsupported_image` for another format (HEIC, WebP); 413 `photo_too_large` for a larger body or image: 51 megapixels for a baseline YCbCr or grey JPEG, read on its luminance plane; 12.6 for any other image (a progressive, RGB or CMYK JPEG, a PNG), half at 16 bits |
| `POST /api/v1/setup/search` | After the camera has read its Wi-Fi QR code, searches the `--source` network, for 120 s at most, until the camera with that serial answers, `{serial}` (1 to 32 letters or digits): 200 `{"host", "serial"}`, 404 `not_found` after 120 s. Ends with the request; a search already running (the bridge's own, another client's) is waited for within those 120 s; 400 for a bad serial, 409 if that search is still running after them, 409 `cloud_account_needed` without a Netvue account that logs in |
| `POST /api/v1/setup/bind` | Gives the last search's camera to a Netvue account, `{serial, name, time_zone, account}` (an IANA zone such as `Europe/Paris`; `account`, optional, the e-mail of the account, else the first added that the cloud has not refused), then writes its time zone once (the Netvue app makes 3 more attempts); a failed time zone write is only logged. As the app, a network failure is retried (3 attempts, 2 s apart), and the account's list read up to 3 times until it shows the camera; 50 s at most in all. 200 `{"serial"}`, also for a camera already on this account. Adding it to the bridge is then `POST /api/v1/cameras`. 400 for a bad name or zone, checked before binding; 404 `not_found` for another serial than the last search's; 409 `owned_elsewhere` when another account has it (its owner must remove it), `binding_refused` when the cloud refuses it, or the camera sent no offline token, `cloud_account_needed` without an account or when it is refused; 400 `unknown_account` for an e-mail the bridge does not have; 403 `netvue_refused`; 422 `netvue_login_refused` (the account is then refused, as for a setting); 502 `netvue_unreachable`, also after 50 s |

Body validation rules:

| Field | Rule | Error |
|---|---|---|
| `host` | Private (or loopback) IPv4, any unicast IPv4 with `NETVUE_ALLOW_NONPRIVATE=1`; different from `--source` | 400 |
| `stream_name` | Required when adding; 1 to 128 characters `A-Z a-z 0-9 _ -`; does not end in `_sd`; never editable (`PATCH` refuses it) | 400; 409 if already taken |
| `quality` | `hd` (default) or `sd`: the camera's quality on the LAN | 400 |
| `relay_quality` | `hd` (default) or `sd`: its quality through the Netvue relay; absent from a `PATCH`: unchanged | 400 |
| `name` | Display name, at most 64 characters, no control character; absent: unchanged | 400 |
| Body | A single JSON object, at most 4 KiB, no unknown field | 400 |

Other errors, always with `{"error": "…"}`: 503 manager stopped, or request
abandoned by the client during another operation on the camera; 500 for any
other error, among them a change applied but not saved in
`NETVUE_CAMERAS_FILE` (volume full or not writable): a restarted bridge would
lose it.

Camera state:

```json
{
  "host": "192.168.1.20",
  "stream_name": "netvue_192_168_1_20",
  "rtsp_url": "rtsp://127.0.0.1:8554/netvue_192_168_1_20",
  "quality": "hd",
  "name": "Garage",
  "state": "live",
  "connection_port": 5555,
  "metadata": {"serial_number": "…", "firmware_version": "…",
               "wifi_ssid": "…",
               "capabilities": {"audio": true}},
  "sub_stream": {"state": "live", "last_frame_at": "…"},
  "health": {"last_frame_at": "…",
             "frame_rate": 12.5, "bitrate_kbps": 900,
             "width": 1920, "height": 1080,
             "reconnection_count": 1, "downtime_seconds": 0,
             "last_error": "…"}
}
```

`state` is `live`, `degraded` (no frame for 10 s), `reconnecting`,
`unavailable` (with `cause` and `error`, the code and text of the failure), `asleep` (the Netvue account shows
the camera asleep: no session runs) or `stopped`; `sub_stream.state` is
`live`, `reconnecting`, `unavailable`, `asleep` or `stopped`
([states, causes and transitions](./model/camera-states.md)). `health` gives
`frame_rate` and `bitrate_kbps` (0 unless `live`), and `width` and `height`
while `live` only.
`sub_stream` is absent if the substream is disabled or the camera is in `sd`.
The fields `metadata`, `health`, `sub_stream`, `connection_port`, `cause`,
`error`, `last_error` and `name` are optional.

**Netvue accounts.** Optional: the streams never depend on them. For each
account the bridge keeps the e-mail, the password's MD5 (equivalent to the
password, so keep the data volume private) and a random device id (`udid`;
the client id sent is the Netvue app's) in `cloud.json`, mode 0600, in the order added, and reads the cloud every
`NETVUE_CHECK_INTERVAL`: the cameras that the bridge streams, matched by
serial number (saved in `cameras.json`, so a sleeping camera that does not
answer discovery is still found). A camera that several accounts see goes
through the one with the most access to it: its owner, else the first added
that has it shared; settings and commands use that account. Each account of
`accounts` has a `state`: `connected`, `authentication_failed` (password
changed: set the account again; until then or a restart the bridge does not
try it again, and its cameras move to another account that sees them, or lose
`cloud`) or `unreachable`, with `error` (its cameras keep the last read).
The status never gives a password. Each matched camera gets `cloud`:

| Field | Content |
|---|---|
| `account` | E-mail of the account the camera goes through |
| `access` | `owner` or `shared`: a shared account sees only the settings it may change ([netvue-cloud.md](./netvue-cloud.md)) |
| `read_at` | Time of the last successful read; an unreachable cloud keeps the previous one |
| `settings` | By key: `kind` (`switch`, `number`, `select`, `text`, `value`), `value` (`null` when unknown), `min` and `max`, `options`, `writable` (`false` for a setting the bridge only shows, the time zone), `pending` (`true` while the camera has not applied the value asked of its shadow). Only what the account may change is listed: every setting for the owner, `sleep` and `floodlight` for a shared account |
| `commands` | The commands the camera and the account allow now, as the app offers them: `reboot`, `scan_wifi`, `change_wifi`, `install_firmware` with a newer version, `format_sd` with a card in |
| `firmware` | `installed`, `latest` and, when the camera reports it, `upgrade_state` (0 none, then the update's steps, −1 failure: [netvue-cloud.md](./netvue-cloud.md)) |
| `wifi_signal_dbm`, `asleep` | Wi-Fi signal and sleep state reported by the camera |

`connection_port` and `metadata` come from the session's LAN discovery; a
search (`POST /api/v1/discovery`) refreshes them. `metadata` holds only the
serial number, the firmware, the SSID and the capabilities `audio`, `flip`,
`light`, `sd_card`: never the camera key or its other discovery fields.
Serial number and firmware keep their last non-empty value; SSID and
capabilities follow the last valid reply and disappear if it omits them (a
received `false` is kept).

A stream name is unique, cannot end in `_sd` and no longer changes after the
camera is added: Frigate, go2rtc and the other players read the camera by
it.

**A single camera list, the bridge's.** It is kept in `NETVUE_CAMERAS_FILE`
with, next to it, the bridge identity (`bridge_id`, `instance_id` in the
status), each written whole and synced to disk: an unreadable file stops the
bridge from starting, because a bridge that restarted without its cameras
would have them removed from Home Assistant
([recovery](./troubleshooting.md#the-bridge-stops-at-startup-with-an-unreadable-data-file)).
For the same reason, a saved camera that the bridge refuses at startup (for
example, its address became the bridge's `NETVUE_SOURCE`) stays in the list,
`unavailable` (cause `invalid_settings`, the reason in `error`), not started:
a `PATCH` that corrects the refused setting starts it, and a stop or a start
leaves it so until then. A
refused stream name cannot be corrected: delete the camera and add it again.
One without an IPv4 address, or with the address or stream of another camera,
is dropped.
Without this variable, the bridge forgets its cameras at every
restart and takes a new identity. Restoring a backup of `/data` keeps the
identity: Home Assistant follows the restored bridge and removes the cameras
added since the backup. The `managed_by` field of versions 0.23 and earlier
is ignored when reading. Any API client (web page, Home Assistant, script)
adds, edits or deletes any camera; the last write wins. With
[Home Assistant](./home-assistant.md#managing-cameras), a camera added,
edited or deleted through the API is also added, edited or deleted in HA at
its next update (30 s at most).

### Cameras added by themselves

Every `NETVUE_CHECK_INTERVAL`, after reading its Netvue accounts when it has
some, the bridge follows the cameras, each on the path that reaches it: the
LAN when it answers a search there, the Netvue relay otherwise.

- **On the network.** A camera that answers the search and that the bridge
  does not have is added at its address, on the stream `netvue_<serial>`
  (`NETVUE_AUTO_ADD_LAN`), with or without an account; an account that lists
  it gives its name. A camera that announces no serial is left to the search
  by hand.
- **Through the relay.** A camera an account lists, which does not answer on
  the network, is added as a relay camera (`NETVUE_AUTO_ADD_RELAY`: every
  camera by default, `owner` leaves out those shared with the account).
- Home Assistant then follows the bridge's list.
- **Deleted, not added again.** The serial of a camera deleted from the
  bridge is kept in `ignored.json`, next to the cameras file; adding it by
  hand forgets it.
- **Moved.** A relay camera that answers on the LAN moves to its address. A
  LAN camera without video for `NETVUE_RELAY_AFTER`, which does not answer
  the search either, moves to the relay when an account lists it; a shorter
  outage is left to the LAN's reconnections, and `0` keeps it on the LAN. The
  stream, the name and the settings stay. Between two checks, every
  `NETVUE_RETRY_MAX_DELAY`, the bridge looks again for a camera whose path
  has just failed: a LAN camera down for that long, or a relay camera it
  moved there whose relay gives no video. So a camera changes path, and comes
  back, within about 30 s of the delay.
- Two devices that announce the same serial add and move nothing. While a
  camera at an address has no known serial yet, none is added through the
  relay.
- A started bridge waits one `NETVUE_CHECK_INTERVAL` before adding from the
  network: one that lost its data first gets its cameras back from Home
  Assistant. When no account answers, the cameras of the network are still
  added, and a relay camera that answers there still comes back.

### Relay cameras

A camera of a Netvue account that the bridge does not reach on its network
(another site, an isolated network, a LAN outage) is read through the Netvue
cloud's relay ([protocol](./netvue-protocol.md#netvue-relay)). It needs one of
the bridge's Netvue accounts, owner or shared, for as long as it streams.

- Its `host` is `relay-` followed by its serial number, wherever a camera's
  host goes (`POST /api/v1/cameras`, the `{host}` routes); the search offers
  it with `?relay=1`. Its status has `"connection": "relay"`.
- Video, sound, microphone, name, Netvue settings and sleep work as for a
  camera on the LAN.
- One quality at a time, the camera's `relay_quality`: one session serves
  `{stream}` and `{stream}_sd`. In `hd`, about 1.6 Mbit/s goes through
  Netvue's servers and a reader of `{stream}_sd` gets 1080p.
- The video depends on the Netvue cloud. An outage on the way is retried as
  on the LAN; a session that cannot open (ticket refused, camera away) is
  tried again after `NETVUE_CHECK_INTERVAL`, or `NETVUE_FAILED_RETRY_DELAY`
  when longer.
- A `PATCH` with an IPv4 `host` moves it to the LAN, its stream kept.

In real use, with a probe and not the bridge: one camera, sessions of 30 s at
most ([#164](https://github.com/mtx26/netvue-bridge/issues/164)). How long
Netvue lets a relay session last is not known.

## Web interface

`http://<--listen address>/` opens an interface in French or English
(according to the browser, then the FR | EN choice in the header, remembered
by the browser), with or without Home Assistant. An eye in each password field
shows what is typed. Each camera is a tile: it shows the camera's latest
image with the time it was taken, a touch opens its live view, a
badge says its state in words (online, reconnecting, frozen image, offline,
stopped; an offline tile says for how long), and its last error shows only
while it is not doing well, in the page's language (the technical text of the
API is in its tooltip). The camera's address is in its edit dialog.
The **⋯** menu holds the less frequent actions; the account button in the
header holds the Netvue accounts, the page's password and logging out. A
dialog closes with its cross at the top right (a confirmation with Cancel) or
Escape; where the browser supports `closedby`, the live view, the RTSP URLs
and the settings also close with a click beside them. The interface lets
you:

- add a camera: on its **Already installed** tab, the dialog searches the
  network by itself and lists the cameras found, those already added greyed
  out; an address can also be typed;
- set up a new or reset camera, with a Netvue account (**New camera** tab):
  a photo of its label, whose QR code the bridge reads, or its serial number
  typed; a name, the account that receives it when several are connected
  (the first added by default), the connection, and for Wi-Fi the network
  (suggested from the cameras') and its password, made into a QR code shown
  to the camera until it says "ding-dong". The bridge then searches for that
  serial, binds the camera to that account in the browser's time zone and adds it, or
  follows it at its new address if it is already there
  ([setup API](#http-api-serve)). Closing the dialog stops it all and clears
  the password and the code;
- edit a camera's address, display name or quality, restart it, or delete it
  (after confirmation);
- open its live view, above the list, in HD or SD;
- copy its RTSP URLs. Outside loopback, these URLs carry the user `netvue`
  and its password derived from the token, which also lets you talk through
  the camera (backchannel);
- add, fix and remove the Netvue accounts (**account button → Netvue
  accounts**): one row per account with its e-mail, never its password, the
  cameras it serves and its state; **Fix** takes a refused account's new
  password, **Remove** asks first. **Add an account** has two tabs: an
  account of the Netvue app, or a new one (**Create an account**: e-mail,
  password and its confirmation, created in the page's language). With an account, each tile also says
  whether its account owns the camera or has it shared, its Wi-Fi signal and
  whether a newer firmware exists;
- change the camera's Netvue settings (**⋯ → Netvue settings**, with a
  Netvue account): the settings the account may write, one at a time,
  through the [bridge API](#http-api-serve). What is being sent spins in
  place, with nothing moving (a switch in its knob, an Apply button in its
  place): a switch, list or slider keeps the camera's value until the bridge
  has read the camera back. Only a refusal, or a value the camera does not
  show yet, is written out. Detection zones as a 4×3 grid
  over the latest image, schedules as periods of days, start and end.
  H.265 asks for confirmation, as the bridge reads H.264 only. The time zone
  is shown, not changed;
- share a camera that goes through its owner's account (**⋯ → Sharing**):
  one row per account it is shared with, active or paused, to pause, resume
  or stop (after confirmation), and a field to share it with an existing
  account by its e-mail or Netvue user name; or leave the share of a camera
  that goes through an account it is shared with (**⋯ → Leave the share**,
  after confirmation): unless another account of the bridge has the
  camera, its Netvue settings go; its streams stay.

When adding an installed camera, the proposed stream name is `netvue_`
followed by the address (`netvue_192_168_1_20`), editable under
**Advanced**; a new camera's is `netvue_` followed by its serial number, as
in Home Assistant. It no longer changes afterwards.

It requires `NETVUE_CAMERAS_FILE` (set by the stack). Without this file, `/`
answers 404.

**Account**: a single administrator, created on the first visit.

- With `NETVUE_API_TOKEN_FILE`, creation also asks for the token.
- Without a token, the API listens only on loopback, open to any process on
  the machine (Home Assistant, Frigate): the account protects the interface
  and the cameras' live view and images, not the rest of the API.
- The password (at least 8 characters) is stored hashed (PBKDF2-SHA256,
  600,000 iterations) in `admin.json`, next to `NETVUE_CAMERAS_FILE`.
  Deleting this file and restarting the bridge resets the account. An
  unreadable file stops the bridge from starting.
- Sessions last seven days by default (`NETVUE_WEB_SESSION_TTL`), 16 at most, and are kept in memory: a restart
  logs everyone out.
- The cookie is `HttpOnly` and `SameSite=Strict`, and `Secure` behind an
  HTTPS proxy (`X-Forwarded-Proto`).
- A change coming from another site's page is refused (403,
  `http.CrossOriginProtection` in Go), with or without a token.
- One password check at a time: the following ones receive 429.
- Every login, account creation and refusal (wrong password or token, check
  already running) is logged with the client address, never the password;
  `X-Forwarded-For` is only copied alongside.
- Changing the password closes the other sessions.
- Logged out, the browser no longer has access to the live view and the
  camera images (401). With a token, it no longer has access to the rest of the API either.
- The API always accepts the token: Home Assistant is not affected.
- The login page says which password it expects. **Forgot the password?**,
  under each password of the page, is one button: under the page's password
  it opens how to reset the account (above), as there is no other reset;
  under a Netvue account's password it has Netvue send its reset e-mail
  (`POST /api/v1/cloud/password-reset`), the new password being chosen on
  Netvue's page and then typed here.
- The page, its style and its script are separate files, served under a CSP
  without `unsafe-inline`.

All cameras can be edited and deleted from the interface, whichever client
added them. **Edit** changes the address, the quality and the display name in
place (`PATCH`); the stream name cannot be changed there.

**Access**: by default, the interface listens on loopback only, like the API.
To open it to the LAN: `--listen 0.0.0.0:8765` with the token, and a TLS
proxy between two machines
([Network and security](./network-and-security.md#web-interface-open-to-the-lan)).

**Live view**: the image's FFmpeg copies the loopback RTSP stream to
fragmented MP4 for the `<video>` element, without re-encoding.

- It closes with the view, and the view resumes by itself if the stream
  returns.
- It also stops if the browser stops reading for 10 s (suspended tab), or if
  the stream sends nothing for 10 s.
- The browser must decode H.264 in continuous fragmented MP4. Chrome, Edge
  and Firefox are expected to work, but not open-source Chromium (no H.264).
  Safari and iOS are not verified: this endless stream, without partial
  requests, may not work for them.

**Camera images**: the page asks the bridge for an image of each online
camera, one camera after the other, when it opens, then once a minute while
it is visible (`still.jpg`, above). Each image is a short FFmpeg process that waits for the next
keyframe, usually a few seconds; an image that fails leaves the previous one
in place, and an offline camera keeps its plain tile.

## Version and health check

`version` is set at build time (`X.Y.Z` for a release, the commit for `edge`,
`dev` otherwise) and logged at startup. `revision` (integer, `revision` in
`internal/manager/http.go`) increases by one with each version of the bridge
code (non-test Go files under `cmd/` and `internal/`), by itself with the
`pre-commit` hook (see [Tests](testing.md#getting-started)); Netvue Bridge asks for
the revision it was written with (`BRIDGE_REVISION`, equal) and reports an
older bridge with the repair **Netvue bridge outdated**. CI checks both rules
(see [Tests](testing.md#what-ci-checks)).

`netvue-bridge healthcheck` queries `GET /api/v1/status` on `127.0.0.1` at
the port of `NETVUE_LISTEN` (8765 by default), with the token if there is one (3 s at most): this is the
image health check, which makes Swarm replace a bridge whose API no longer
answers.

`netvue-bridge announce`, started by the Home Assistant OS app next to
`serve`, waits up to 1 min for that same status, then posts to the
Supervisor's discovery (`POST http://supervisor/discovery`, with the app's
`SUPERVISOR_TOKEN`) the service `netvue_bridge` and `{host: "127.0.0.1",
port, api_token}`: the port of `NETVUE_LISTEN`, and the token only when the
bridge has one. Home Assistant then offers the bridge
([discovery](./home-assistant.md#bridge-found-by-itself)). Outside an app
(`SUPERVISOR_TOKEN` unset) it sends nothing and exits with an error.

If the RTSP server stops by itself (its library stops it at the
first connection accept error), `serve` exits with an error. The stack
restarts the bridge with no limit on attempts.

## Frigate

The bridge does not know Frigate: it serves RTSP streams, which Frigate reads
like those of an IP camera, once added there ([frigate.md](frigate.md#add-a-camera)). The
bridge's Frigate link (0.24, `NETVUE_FRIGATE_URL`) is removed in 0.25: the
variable is no longer read, and the `frigate`, `frigate_name` and
`frigate_key` fields of an earlier `NETVUE_CAMERAS_FILE` are ignored at load,
then erased at the next save. Nothing is removed from Frigate.

## RTSP server

`127.0.0.1:8554` by default (another address or port with `--rtsp-listen`),
TCP only, like an IP camera:

- `/<stream_name>`: H.264 1080p (360p in `sd` quality), sound, and an ONVIF
  Opus backchannel offered to players that ask for it (only if the camera has
  sound);
- `/<stream_name>_sd`: H.264 360p, video only; in `sd` quality, the same
  stream as `/<stream_name>` (a single camera session);
- 404 for an unknown path, or one whose camera is away (no image in its last
  session) or stopped, sent after 3 s: Frigate restarts a failed
  recording FFmpeg every second, and the delay spaces out these attempts and
  their log lines; no publication accepted. During a recoverable
  reconnection the path stays published
  ([Reconnection](./netvue-connections-and-reconnection.md#reconnection)).

At startup, the bridge waits up to 30 s for its RTSP port to be released. Since
0.25.1, each 400 response (invalid RTSP request) is sent after 1 s: a client
that reconnects immediately in a loop, such as go2rtc 1.10.0 in the case
described in [Compatibility](./compatibility.md#relays), is slowed to one
attempt per second.

## Diagnostics and logs

Errors distinguish protocol, media frame, H.264 processing, connection and
publication, with a predefined step and reason. Each new recoverable attempt
is preceded by a warning giving the delay. A fatal error (protocol, frame,
login refused) ends the session supervisor, without the quick retries: the
camera is `unavailable` with the error's cause. In `serve`, the
manager restarts it once a minute (`NETVUE_FAILED_RETRY_DELAY`), with no limit, because the cause may go
away (session limit, Netvue app open); `run` and `test` stop
([details](./netvue-connections-and-reconnection.md#reconnection)). Logs
contain no raw data, no camera key and no received system error; they do
contain the cameras' names and IPv4 addresses.

An error reported by the camera (`A=11`) in reply to the LIVE request stops
the session immediately, without waiting for the startup deadline, with the
diagnostic `Camera reported an error [LIVE response]` followed by the named
code (for example `camera session limit reached (SESSIONS_LIMIT_EXCESS)`); it
is still retried like a drop. An `A=11` received during an established LIVE
is ignored.

A camera's messages start with `camera` (its current display name, its stream
name without one) and `host` (IPv4); those of a stream's session add `stream`
(RTSP path, `/<stream_name>` or `/<stream_name>_sd`). Each connection logs its
first published frame (`Netvue camera stream published`, with the
resolution): a recovery after failed attempts is visible there. The main
stream's frames coming back after a gap (`NETVUE_STALE_AFTER`, 10 s, or more without a frame, or a
reconnection) log `Camera video resumed` with the `downtime`.

## Video limits

- Start after SPS, PPS and IDR. The SPS is checked before and after cropping,
  with bounded calculations. On a parameter change, the publication stays
  open and the video waits for the next IDR with the new SPS/PPS; audio
  continues. Several contradictory SPS/PPS in one access unit are rejected.
  Validated synthetically with FFmpeg and during a real change from 640×360
  to 1920×1080 (then through MediaMTX).
- Annex B, SPS and resolution limits are checked; frames are not decoded in
  production. B-frames and fragments spread over several packets remain
  unverified.
- The RTP clock accepts the natural 32-bit wrap. Duplicate timestamp,
  backward step or jump longer than the video silence (30 s by default): increment of 1 ms (90 ticks),
  without inferring the frame rate. This guarantees output order, not real
  temporal continuity. A non-monotonic DTS reported by FFmpeg during the real
  resolution change remains of unknown origin.
- Long-term stability and compatibility with other models are not
  established by synthetic tests.

## See also

- [How it works](./how-it-works.md)
- [Network and security](./network-and-security.md)
- [Connections and reconnections](./netvue-connections-and-reconnection.md)
- [Netvue LAN protocol](./netvue-protocol.md)
- [Tests and development](./testing.md)
