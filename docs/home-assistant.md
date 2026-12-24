# Using Home Assistant

This page describes the **Netvue Bridge** integration in daily use: managing
cameras, reading entities, watching and talking, creating an alert and
downloading diagnostics. Installation is described in [Installation](./installation.md).

## Organization

The integration has **one config entry per bridge**. Each camera is a
subentry of its bridge's entry and has its own device and entities; these
devices are attached to the bridge's device. A bridge is added once:
**Add hub** on the integration page adds another one (its URL and token, see
[Installation](./installation.md)), and a bridge already added, recognised by
its `instance_id`, is refused. An entry whose address later reaches another entry's bridge
(an address given to another machine) stops at its next update and does not
load; its card names the entry that has that bridge: remove it, or
reconfigure it with its own bridge's address. The entry is titled **Netvue
Bridge** for this host's bridge and after its host name for another; rename
it in Home Assistant, its bridge device takes the new name at the next load.
Each bridge's cameras, actions, buttons and repairs go to that bridge only,
and its repairs name it.
Home Assistant never speaks the Netvue protocol: it drives the bridge's local
API, and the bridge handles discovery, authentication and video reception.

### Bridge found by itself

The bridge of the [Home Assistant OS app](./installation.md#variant-home-assistant-os-app)
is offered under **Settings → Devices & services → Discovered** once the
integration is installed and the app runs: the app announces it to the
Supervisor at each start ([`announce`](./bridge.md#version-and-health-check)),
with its API token if it has one. **Add** asks nothing else. A bridge already
added is not offered again; when the app's token changed, its entry takes the
new one, if it reaches the bridge at the announced address. A bridge that does not answer when announced is not offered: restart
the app, or add the bridge by hand.

A bridge on another machine, whose API listens on the LAN with a token
([Bridge on another machine](./network-and-security.md#bridge-on-another-machine-than-home-assistant)),
announces itself by mDNS ([`NETVUE_MDNS`](./bridge.md#options-and-variables)) and is
offered the same way, at `http://<its address>:<port>`: **Add** asks for its
API token, which goes to that address; check that it is your bridge's. Home Assistant must be on the same network, on the host network
(Home Assistant OS, or a container with `network_mode: host`). A bridge
already added is not offered again and keeps the address it was given: if
its address changed, reconfigure it. Nor is a bridge that lost its data and
comes back with a new identity at the address of its entry, which follows
it. Adding by hand a bridge that waits under **Discovered** works too, and
removes its offer.

A bridge on Home Assistant's own machine, with its API on `127.0.0.1`, is not
announced: add it by hand, with nothing to type.

**The bridge holds the list of cameras; Home Assistant follows and drives
it.** Each entry's coordinator polls its bridge every 30 s (`GET /api/v1/status`),
then probes each camera's RTSP stream:

- a camera added to the bridge (in its [web interface](./bridge.md#web-interface)
  or through the API) becomes an HA subentry, named as in the bridge
  (otherwise from its stream name), with its entities; it is also offered to
  Frigate, as if **Add to Frigate** were checked;
- the bridge adds by itself the cameras it finds on the network and, with a
  Netvue account, the account's ([cameras added by themselves](./bridge.md#cameras-added-by-themselves)):
  they arrive in HA the same way;
- a camera removed from the bridge disappears from HA, with its device and
  entities;
- a new address, quality or name in the bridge is copied into HA, without
  sending anything back to the bridge.

A camera is identified by its stream name, which never changes: its entities
and their `entity_id` stay. Adding, reconfiguring or deleting a camera in HA
changes the bridge in place; the last write wins.

A camera deleted in HA stays deleted, even while the bridge is unreachable
(restart, update) or outdated: HA records it and asks the bridge again at
each update until it accepts (a warning in the log once per load of the
integration), also after a restart of HA, unless the camera is added back
meanwhile. Another change made while the bridge is unreachable is
not sent again later: the bridge keeps its list, which HA follows once it
answers, so the change is undone (a warning in the log at the time); a
rename made meanwhile is reverted. Make the change again once the bridge
answers.

A bridge with a different identity (`instance_id`: another bridge, or a lost
`/data` volume) first receives HA's cameras, with their names; HA neither
deletes nor adds anything until the bridge has all of them (an address
conflict is reported in the log). A bridge older than the integration is only
read: **Netvue bridge outdated** repair.

## Managing cameras

| Action | Where | Effect |
|---|---|---|
| Add | Integration page → **Add camera → Camera already installed**, or the bridge web interface | LAN search by the bridge, list of the unconfigured cameras found; free entry of an IPv4 address is possible (private, unless the bridge has `NETVUE_ALLOW_NONPRIVATE=1`); a name. The bridge adds it and starts the session; a refusal from the bridge (address already taken, invalid address) is shown in the form, with the bridge's reason. The list also names the cameras of the bridge's Netvue accounts that did not answer on the network: the bridge reads them through the Netvue cloud, in one quality at a time, SD advised ([relay cameras](./bridge.md#relay-cameras)) |
| Set up a new or reset camera, without the Netvue app | Integration page → **Add camera → New or reset camera**; needs a Netvue account on the bridge that Netvue accepts | First its serial number: a photo of the camera's label, whose QR code the bridge reads (Home Assistant forms have no QR scanner: the photo is taken or chosen on the phone), or the number typed. Then a name, the connection and, for Wi-Fi, the network and its password: the network is suggested from the bridge's cameras, then from the phones' Wi-Fi sensor in the Home Assistant app (Android's **Wi-Fi connection**, iOS's **SSID**, under their usual entity IDs). For Wi-Fi, the camera is shown a QR code (its Wi-Fi button pressed, light flashing green) until it says "ding-dong". The bridge then waits for that serial on the LAN, up to 2 minutes (if it does not answer, the form goes back to the network), binds the camera to the account in Home Assistant's time zone (with several accounts, the one chosen in the first form, by default the first added), and it is added as above. The photo is removed once read, and the Wi-Fi password only goes into the QR code: neither Home Assistant nor the bridge keeps them. A camera on another Netvue account is refused: its owner must remove it in the Netvue app first ([bridge API](./bridge.md#http-api-serve)) |
| Rename, change the IPv4 address or the quality | ⋮ of the camera → **Reconfigure** (→ **Name, address and quality** when the Wi-Fi can be changed too), the device page (name only) or the bridge web interface | The bridge changes the camera in place: same stream name, which Frigate keeps reading. The name is the same in the bridge, HA and Frigate; a name changed in the bridge replaces the one on the device page. Changing the IPv4 address or the quality restarts the session, unless it is stopped: the change then applies at its next start (see below) |
| Delete | ⋮ of the camera → **Delete**, or the bridge web interface | Camera removed from the bridge, entities and device removed from HA |
| Choose the Frigate instance | ⋮ of the Netvue Bridge entry → **Reconfigure → Frigate** | Entry of the Frigate integration that receives the cameras; empty, nothing is added or renamed in Frigate (see [Frigate](./frigate.md#automatic-camera-addition)) |
| Change the bridge | ⋮ of the Netvue Bridge entry → **Reconfigure → Connection to the bridge** | The new bridge receives HA's cameras (entities and stream names kept), then HA follows its list; the old bridge keeps its own; the API token must be entered again ([network and security](./network-and-security.md#bridge-on-another-machine-than-home-assistant)) |
| Change the camera's Wi-Fi network | ⋮ of the camera → **Reconfigure → Wi-Fi network**, or the bridge web interface; offered to the camera's owner account | The bridge lists the networks the camera picks up, best signal first; choose one and type its password (empty for an open network, else at least 6 characters). **The camera leaves its current network**: with a wrong password it stays offline until set up again in the Netvue app, and nothing confirms that it joined. A form rather than an action: Home Assistant keeps an action's data in its history, and no flow input; the bridge does not keep the password either |
| Add a Netvue account | Integration page → **Add Netvue account → I already have a Netvue account** (with several bridges, Home Assistant asks which), or the bridge web interface | E-mail and password of a Netvue app account, sent to the bridge, which keeps them once the Netvue cloud accepts the login; Home Assistant keeps only the e-mail, as the account's device. The same e-mail again gives the bridge a new password. A bridge may have several accounts: each camera goes through the one with the most access to it (its owner, else the first added that has it shared), and the bridge reads the cloud every `NETVUE_CHECK_INTERVAL` ([bridge API](./bridge.md#http-api-serve)) |
| Create a Netvue account | Integration page → **Add Netvue account → Create a Netvue account**, or the bridge web interface (**Create an account** tab) | E-mail and password (at least 8 characters, with an uppercase letter, a lowercase letter and a digit, checked by the bridge); creating it accepts Netvue's terms of use, and Netvue sends a welcome e-mail. The bridge creates it in Home Assistant's language, then adds it as above. An e-mail that already has an account is refused: add it instead |
| Share a camera | ⋮ of the camera → **Reconfigure → Sharing**, or ⋯ of the camera on the bridge web interface → **Sharing**; offered when the camera goes through its owner's account | One line per account it is shared with, active or paused; choose one to pause, resume or stop it (after a confirmation), or **Share with a Netvue account**: its e-mail or Netvue user name. The account must exist and has nothing to accept: the camera shows at once in its Netvue app, with its video and notifications; paused, the camera leaves its list until resumed |
| Leave a share | ⋮ of the camera → **Reconfigure → Leave the share**, or ⋯ of the camera on the bridge web interface → **Leave the share**; offered when the camera goes through an account it is shared with | After a confirmation, the account the camera goes through leaves its share: unless another account of the bridge has the camera, its Netvue entities go; its stream stays. Only its owner can share it again |
| Give a refused password again | **Settings → Repairs → Netvue password refused** | The new password, sent to the bridge as above |
| Remove a Netvue account | Device page of the account → ⋮ → **Delete**, or the bridge web interface | The bridge forgets the account; its cameras go through another account that has them, else lose their Netvue entities. The streams keep working |
| Delete the integration | ⋮ of the Netvue Bridge entry → **Delete** | The bridge keeps its cameras and their sessions |

Disabling or reloading the integration **does not stop** the bridge's
sessions: Frigate keeps reading the streams.

**Stream name.** When added from HA, a camera gets a stream name derived from
its serial number, which the bridge reads on the local network: `AB12CD34`
gives `netvue_ab12cd34`, served at `rtsp://127.0.0.1:8554/netvue_ab12cd34`
(and `…_sd` for the substream). Without a known serial number (a camera that
the bridge's search did not find), the name comes from the address
(`netvue_192_168_1_20`). When added in the bridge web page, an installed camera takes the name
derived from the address by default, editable under **Advanced**, and a new
camera the name derived from its serial; through the API, the client chooses
the name. The name does not change afterwards, neither
with the address nor with the camera's name. No URL, port or credential has to
be entered. A given address, or a given serial number, can be configured only
once; a name already taken gets `…_2`.

**Address change tracking.** Netvue Bridge remembers the serial number that
the bridge reads from each camera:

- a camera that no longer answers at its address (session "unavailable"), or
  at whose address another camera answers, is searched for on the LAN by the
  bridge, at most once every 5 minutes;
- when found elsewhere, HA changes its address in the bridge, as with
  **Reconfigure**: same stream, same entities; the HA log reports it
  (warning "found at a new address");
- two cameras that swapped addresses are removed from the bridge and added
  again each at its new address, with their name and quality;
- an address still configured for a camera that has not moved is never taken,
  and a known camera found at a new address is not offered by **Add camera**;
- **Reconfigure**, or an address changed in the bridge, makes the bridge
  learn the serial number again at the given address (another camera, or a
  replaced camera);
- without HA, the bridge keeps calling the old address. A fixed DHCP lease
  for each camera is still recommended.

**Video quality** (add or **Reconfigure**):

- **HD (1080p)**, the default: two sessions per camera, the 1080p main stream
  (about 2 Mbit/s) and the 360p `_sd` substream for detection;
- **SD only (360p, weak Wi-Fi)**: a single 360p session (about 0.3 Mbit/s),
  served under both names. Live view, recording and detection are in 360p;
  Frigate has nothing to change. For a camera that drops off Wi-Fi in HD:
  without video it stays reachable, with two streams it saturates its link
  (see [Troubleshooting](troubleshooting.md#camera-that-drops-off-wi-fi)).

**Add to Frigate** (add or **Reconfigure**, checked by default): the camera
is offered to the Frigate instance chosen in the bridge settings (see
[Frigate](frigate.md#automatic-camera-addition)). Unchecked, nothing is
added; nothing is ever removed from Frigate. Without a chosen instance, this
choice does not appear.

The LAN search sends a UDP broadcast on the `NETVUE_SOURCE` network and waits
2 s; it starts no session. An empty list does not prove that no camera is
there (filtered broadcast, unsupported model): enter the address in that case.

## Entities of a camera

| Entity | Type | Content |
|---|---|---|
| Netvue | Camera | Live view, sound and microphone through HA's go2rtc; still image. Named `Living room Netvue` (`camera.living_room_netvue`), to leave `camera.living_room` to the Frigate integration's camera. Unavailable with the camera. While it is asleep or stopped: no live view, and a still image that says so |
| Camera state | Sensor | One of six states, see below |
| Outage | Sensor | Why the camera is **Unavailable**, see below; `none` otherwise |
| HD stream unavailable, or SD stream unavailable for a camera in SD | Binary sensor (problem) | `on` when the camera state is **Unavailable**: handy for alerts. `off` while the camera is asleep or stopped. Named after the quality of the main stream |
| SD stream unavailable | Binary sensor (problem) | For a camera in HD whose bridge serves the `_sd` substream with a second session (not with `NETVUE_SUB_STREAM=0`, nor for a camera of the Netvue relay): `on` when that substream, which Frigate detects on, is down while the main stream may still work. `off` while the camera is asleep or stopped. A camera in SD has one session for both streams, and so one sensor |
| Frame rate | Sensor | Published frame rate of the main stream; below 3, keyframes only |
| Video bitrate | Sensor (diagnostic, disabled by default) | kbit/s received from the camera |
| Resolution | Sensor (diagnostic, disabled by default) | For example `1920×1080`; unavailable before the first frame |
| Restart bridge session | Button (configuration) | Bridge action, not a camera action: stops then restarts the session, to reconnect the camera without waiting; only starts a stopped camera. Unavailable while the camera is asleep: its sleep mode wakes it |
| Reboot camera | Button (configuration) | With the owner's Netvue account: reboots the camera through the cloud |
| Format SD card | Button (configuration, disabled by default) | With the owner's Netvue account and a card in the camera: erases the card |
| Firmware | Update (firmware) | With a Netvue account: the installed and the latest firmware the Netvue cloud reports, `on` when a newer one exists. **Install** when the Netvue app would offer it (owner's account, newer version); in progress while the camera reports an update step |
| Wi-Fi signal | Sensor (diagnostic, disabled by default) | With a Netvue account: the camera's Wi-Fi signal in dBm, as the cloud last read it |
| Netvue settings | Switch, number, select, text (configuration) | With a Netvue account: one entity per setting of the Netvue app that the camera offers to the account ([list](./netvue-cloud.md#aws-iot)): all of them for the owner, sleep mode and floodlight for a shared account; not the time zone, which the bridge only shows. A change waits up to 6 s for the camera to show it; a camera that has not applied it yet keeps its old value. Unavailable while the account is not connected. **Video codec** offers H.265, which stops the bridge's video. Sleep mode, floodlight and siren are controls rather than configuration |
| Netvue account | Sensor (diagnostic) | With a Netvue account: `owner` or `shared`; as attributes, the settings changed by an action: Netvue detection zones and schedule, sleep and floodlight schedules |

The entities of the Netvue account appear once the bridge has read the
cloud for the camera: the integration reloads when a camera offers more than
its entities show (an account added, on the web page too, or a card put in). With the account
removed, or before the bridge's first read after a restart, they are
unavailable.

The sensors disabled by default (since 0.22.0) stay enabled on an
installation that already had them; elsewhere, enable them on the device
page, **Diagnostic** section. Without a Netvue account, no hardware command
of the camera (standby, reboot, privacy) is offered: none is confirmed per
model on the LAN ([commands](./netvue-commands.md)).

A camera its Netvue account shows asleep has no stream: its
state is **Asleep**, its problem sensors stay `off`, and its camera
shows a still image that says it is asleep. **Sleep mode** wakes it: the
switch turns off once the video is back, or 10 s after the camera woke
without it.

### Netvue accounts

Each Netvue account of a bridge is a device under the bridge's device, named
after its e-mail; it appears at the bridge's next read once the account is
added, from Home Assistant or the bridge web interface, and goes away with
it:

| Entity | Type | Content |
|---|---|---|
| Connection | Sensor (diagnostic) | `connected`, `authentication_failed` (password refused) or `unreachable`; `error` attribute with the bridge's reason |
| Cameras | Sensor | The names of the cameras that go through the account; as attributes, those it owns (`owned`) and those shared with it (`shared`) |

### Netvue actions

The settings made of several values are changed by actions, and the Wi-Fi
networks a camera sees are read by one; they target a camera of the
integration (its device or its area too), asleep or not:

| Action | Fields | Effect |
|---|---|---|
| `netvue_bridge.set_detection_zones` | `zones`: cells 1 to 12 of the 4 × 3 grid over the image, numbered row by row from the top left | Where the Netvue motion detection looks |
| `netvue_bridge.set_detection_schedule` | `slots`: up to five `{days, start, end}`; none for all day, every day | When the Netvue motion detection is on |
| `netvue_bridge.set_sleep_schedule` | `days`, `start`, `end`; all three left out removes the schedule | When the camera sleeps |
| `netvue_bridge.set_floodlight_schedule` | Same | The floodlight's schedule |
| `netvue_bridge.scan_wifi` | None; returns a response | The Wi-Fi networks each camera sees, by camera: `ssid`, `signal_dbm`, `secured` |

Days are `sun` to `sat`; an end before the start is the next day, and
`00:00` to `00:00` is all day. For example:

```yaml
action: netvue_bridge.set_detection_schedule
target:
  entity_id: camera.living_room_netvue
data:
  slots:
    - days: [mon, tue, wed, thu, fri]
      start: "08:00"
      end: "18:00"
```

The binary sensor "RTSP H.264 stream available", the exact inverse of
**HD stream unavailable**, was removed in Netvue Local 0.10.0, which deleted it
from existing installations when it loaded; an installation migrated from
Netvue Local 0.21.0 no longer has it.

Thumbnails (an image requested at a given size: cards, badges) are taken by
HA's FFmpeg on the 360p `_sd` substream as long as the bridge says it is
connected, then downscaled by HA: a card shows at most 640×360. An image
requested without a size (`camera.snapshot` action, notifications) comes
from the main stream, through HA's go2rtc; the same goes for any image
without a substream (SD only, `NETVUE_SUB_STREAM=0`, substream turned off).
For the small 80×80 badge next to the name, the whole image is fitted onto a
black background, without distortion; other captures are not modified.
Without video, frame rate and bitrate are 0.

### Camera states

| State | Meaning |
|---|---|
| Live | Video arrives |
| Frozen image | More than 10 s without a frame (bridge's `NETVUE_STALE_AFTER`); the session stays open |
| Reconnecting… | The bridge opens a session: at the start, or after the loss of a camera that streamed, with growing intervals ([delays](./netvue-connections-and-reconnection.md#reconnection)). No problem yet, for the main stream as for Frigate's detection, even if Home Assistant cannot read the stream meanwhile |
| Unavailable (`no_video`) | No video: a new try of the bridge failed (after a loss, once it has looked for a sleep: [delays](./model/camera-states.md#supervision-life-cycle)), or the bridge says the camera is live but Home Assistant cannot read the stream. The bridge keeps trying; the **Outage** sensor says why |
| Asleep | The Netvue account shows the camera asleep: no stream, no problem |
| Stopped | Stopped from the bridge's page or API: no stream, no problem; **Restart bridge session** starts it again |

The bridge's states and their causes are in
[Camera states](./model/camera-states.md). The sensor's value for
**Unavailable** is `no_video`, as Home Assistant keeps `unavailable` for an
entity it cannot read. Home Assistant adds the cause
**Home Assistant cannot read the stream** (`stream_unavailable`): the bridge
says the camera is live but its RTSP stream does not advertise H.264 video. Without
the bridge, or when the bridge does not have the camera, the sensor is
unavailable; the diagnostics download says why (`bridge_error`).

The sensors of a stream keep their entity ids from before 1.15.0
(`…_camera_unavailable`, `…_frigate_detection_unavailable`), and the
integration removes the entities it no longer provides. The sensor of the
main stream keeps its entity id too when the camera's quality changes: only
its name follows the quality.

Attributes of **Camera state**: `details` (technical diagnostic),
`reconnection_count`, `last_error` and, if the bridge provides them,
`connection_port`, `wifi_ssid` and `capabilities` (`audio`, `flip`, `light`,
`sd_card`; a missing capability is unknown, not false). These values are not
logged. The time of the last frame and the length of the outage, which change
at every poll, are not included: the state is written to the history only
when it changes (bridge status to look them up).

After a final failure, the bridge restarts the session every minute
([supervision](./how-it-works.md#supervision-and-reconnections)). Fix the
cause then press **Restart bridge session** so you do not have to wait.
See [Troubleshooting](./troubleshooting.md).

### Device page

If the bridge provides them, the device shows the manufacturer **Netvue**, the
serial number and the firmware; no model is inferred. A value missing from a
response does not replace the last known value. The serial number does not
identify the device (two cameras with the same serial remain two devices); it
names its stream and is used to follow it when it changes address (see above).

## Bridge device

The bridge device, named after its entry, carries the bridge version:
`X.Y.Z` for a stable image, the commit for `edge`, `dev` for a local build. It
is updated when it changes; during a bridge outage, the last known one stays
displayed. **Visit** opens the bridge address entered in the integration,
as it is. With the default address (`127.0.0.1`), it opens the bridge's port at
Home Assistant's local address (**Settings › System › Network**), from the home
network; the page answers there only when the bridge listens on all interfaces
(`--listen 0.0.0.0:8765`, the app's `listen_lan`, both with the token). Without a
local address, there is no link. It has one entity:

| Entity | Type | Content |
|---|---|---|
| Connectivity | Binary sensor (connectivity, diagnostic) | `on` when the last read of the bridge API (every 30 s) succeeded; handy for a "bridge unreachable" alert |

## Watching and talking

The player is Home Assistant's (**Picture** or **Picture entity** card, the
camera's dialog); video, sound and microphone go through the **go2rtc built
into HA**, from the bridge's RTSP stream. For a Frigate timeline in a
dashboard, [Advanced Camera Card](https://github.com/dermotduffy/advanced-camera-card)
also works.

For the microphone:

1. Enable **Settings → System → Labs → Two-way audio** (HA 2026.11 or later).
2. Open Home Assistant over **HTTPS** (the browser refuses the microphone
   otherwise).
3. Press the player's microphone and allow the browser.

Behavior:

- The camera is **half-duplex**: its microphone is muted while you speak.
- Several people can watch at the same time, but **only one speaks** at a
  time.
- Speech opens as soon as you speak and closes after a short silence;
  continuous speech is bounded. A microphone muted in the browser counts as
  silence ([values](./netvue-connections-and-reconnection.md#live-view-and-push-to-talk)).
- Pressing the microphone never recreates the camera session; a speech error
  does not cut the video.

Validated in real use on 2026-12-09: sound audible on the speaker from the
browser and the iPhone, on the LAN. Away from home, the relay is HA's
([Remote access](./remote-access.md)), not yet tried in real use with the
microphone. The microphone is offered for every camera but is only confirmed
on Vigil models, in alternating mode: simultaneous duplex is not demonstrated
and prerecorded voice messages are not planned.

## Example: "camera unavailable" alert

Netvue Bridge sends no notification (since 0.23.0). The **HD stream
unavailable** sensor (**SD stream unavailable** for a camera in SD) serves
directly as a trigger. A delay avoids false
alerts during a short reconnection:

```yaml
alias: Entrance camera unavailable alert
triggers:
  - trigger: state
    entity_id: binary_sensor.entrance_hd_stream_unavailable
    to: "on"
    for:
      minutes: 2
actions:
  - action: notify.notify
    data:
      title: Entrance camera
      message: >-
        Stream unavailable for 2 minutes
        ({{ states('sensor.entrance_outage') }}).
```

Adapt the `entity_id` values to those shown on the camera's page.

## Repairs

In **Settings → System → Repairs**, only what requires an action; each repair
disappears on its own once the problem is fixed:

- **Authentication expired for Netvue Bridge**: the bridge refused the
  stored API token (changed on the bridge, or a bridge that now has one).
  Open it and enter the bridge's token; the cameras stay. If another bridge
  now answers at that address, its token is refused: the entry keeps its
  bridge (**Reconfigure** the entry to change it). The same form
  opens from **Settings → Devices & services**: **Reconfigure** on the
  **Netvue Bridge** card of the **Discovered** section, or under **Needs
  attention** on the Netvue Bridge page. Meanwhile the **Camera state**
  sensor is unavailable, and a stream the bridge still serves stays visible.
- **Netvue password refused: _e-mail_ (bridge _bridge_)**: Netvue refused one
  of the bridge's accounts (password changed in the Netvue app); its
  cameras go through another account that has them, else their firmware,
  Wi-Fi signal and setting entities are unavailable; the streams are not
  affected. **Fix** asks for the new password and sends it to the bridge;
  the repair also goes away when the account is removed.
- **Netvue bridge outdated: _bridge_**: the bridge is older than the integration.
  Update the bridge: Portainer stack, Docker Compose or HA OS app
  (see [Installation](./installation.md#update)).
- **Choose the Frigate instance of _bridge_**: an entry from before 0.25
  with several Frigate instances; choose one (or none) through ⋮ →
  **Reconfigure** of that bridge's entry, **Frigate** section.
- **_Camera_ not added to Frigate**: Frigate refused the camera, see
  [Automatic camera addition](./frigate.md#automatic-camera-addition).

An unreachable bridge does not create one: a normal bridge restart takes 5
to 40 s, and the **Camera state** sensor (itself unavailable) and the
**HD stream unavailable** sensor already report it.

## Diagnostics

On the Netvue Bridge entry: ⋮ → **Download diagnostics**. The file contains
the bridge version, the states of its Netvue accounts (not their e-mails) and, per camera, the
session state, the stream health, the metadata and what the Netvue cloud
gave: access, firmware, Wi-Fi signal and the names of the settings, not their
values. If the bridge is unreachable, it only contains the list of
configured cameras. IPv4 addresses, serial numbers and SSIDs are masked. The
bridge's error messages are kept as they are: reread them before sharing the
file.

## Integration timeouts

| Item | Value |
|---|---:|
| Regular request to the bridge API | 5 s |
| LAN search request (the bridge listens for `NETVUE_DISCOVERY_DURATION`, 2 s by default, 20 s at most) | 30 s |
| Netvue account, setting or command request (the bridge logs in, or writes and reads back, or waits for the camera's answer) | 30 s |
| Reading of a label photo | 30 s |
| Search for a new camera (the bridge searches for 120 s at most) | 130 s |
| Binding of a new camera to the Netvue account | 60 s |
| RTSP probe of a stream (`DESCRIBE`) | 4 s |
| Coordinator update (state, RTSP probe) | every 30 s |
| Search for a moved camera | at most every 5 min |
| Request to the Frigate API | 10 s |

## What the integration does not do

No object detection, no recording, no playback: that is the role of
[Frigate](./frigate.md), to which each camera is offered automatically.
No notifications either: see [Phone alerts](./frigate.md#phone-alerts).

## See also

- [Installation](./installation.md)
- [Remote access](./remote-access.md)
- [Troubleshooting](./troubleshooting.md)
- [How it works](./how-it-works.md)
