# Installation

This page installs the whole chain in order: the bridge, the Home Assistant
**Netvue Bridge** integration, then the cameras. Frigate is optional and
installed separately. Allow about fifteen minutes.

## 1. Prerequisites

- A Linux machine (amd64 or arm64) on the cameras' LAN, with Docker or Home
  Assistant OS; the [executable](#variant-without-docker-executable) needs
  neither.
- Home Assistant **2026.11** or later, with go2rtc active (the case with
  `default_config:`), on the same machine as the bridge: it reads the bridge
  on `127.0.0.1`. For a bridge on another machine, see
  [Network and security](./network-and-security.md).
- Free local ports on this machine: `8554` (bridge RTSP) and `8765` (bridge
  API, queried by the image health check) by default, plus Frigate's if it is installed (see
  [Frigate on the bridge's host](./frigate.md#frigate-on-the-bridges-host)).
- Cameras already set up with the Netvue app and connected to the LAN. The
  app stays needed for Wi-Fi, settings and firmware; a camera never set up
  with it has not been tested.
- H.264 video: the bridge does not read H.265. If the Netvue app offers H.265
  for a camera, keep H.264.

No Netvue account or camera password is requested: the bridge uses the key
that the camera announces on the LAN. The cameras keep their own connection
to the Netvue cloud; cutting their Internet access has not been tested.

## 2. Deploy the bridge

Four ways, depending on the machine:

| Installation | For |
|---|---|
| [Portainer stack](#portainer-stack) | A Docker Swarm node managed by Portainer, which also runs HA on the host network |
| [Bridge alone (Docker Compose)](#variant-the-bridge-alone-docker-compose) | Docker without Swarm, with or without HA |
| [Executable (Linux, without Docker)](#variant-without-docker-executable) | A Linux machine without Docker, with or without HA |
| [HA OS app](#variant-home-assistant-os-app) | Home Assistant OS, without a separate Docker server; no Frigate |

### Portainer stack

1. **Swarm → Stacks → Add stack → Web editor**, paste the content of
   [deployment/go-stack.yaml](../deployment/go-stack.yaml).
2. Fill in the variables:

   | Variable | Value |
   |---|---|
   | `NETVUE_NODE` | Name of the Swarm node that hosts HA (visible in Portainer) |
   | `NETVUE_SOURCE` | LAN IPv4 of this node (`ip -4 address` on the server), for example `192.168.1.10` |
   | `NETVUE_BRIDGE_IMAGE` | Optional: bridge tag or digest instead of `latest` |
   | `TZ` | Optional: time zone of the bridge's log timestamps, for example `Europe/Brussels`; UTC by default (also in `deployment/.env` with Compose) |
   | `NETVUE_RTSP_LISTEN`, `NETVUE_LISTEN` | Optional: RTSP and API addresses, `127.0.0.1:8554` and `127.0.0.1:8765` by default, for a port already taken ([Options](./bridge.md#options-and-variables)) |
   | `NETVUE_CPUS`, `NETVUE_MEMORY` | Optional: the bridge's limits in Docker's format, `0.50` CPU and `512M` by default (for example `1.5`, `1G`) |

3. **Deploy the stack**. No published port is needed.

The stack starts the `netvue-bridge` service on this node, on the host
network: API `127.0.0.1:8765`, RTSP streams `127.0.0.1:8554` and at most 0.5
CPU and 512 MB by default. The bridge's other options, such as session
delays, go under the service's `environment:` in the stack
([Options](./bridge.md#options-and-variables)).

### Variant: the bridge alone (Docker Compose)

Without Swarm, [deployment/compose.yaml](../deployment/compose.yaml)
starts the bridge alone, on an `amd64` server or an `arm64` device (same
image). Clone the repository, copy `deployment/.env.example` to
`deployment/.env` and set `NETVUE_SOURCE` in it (the host's LAN IPv4, for
example `192.168.1.10`), then start the bridge:

```sh
git clone https://github.com/mtx26/netvue-bridge.git
cd netvue-bridge
cp deployment/.env.example deployment/.env   # then edit NETVUE_SOURCE
docker compose -f deployment/compose.yaml up -d
```

The bridge's other options ([Options](./bridge.md#options-and-variables))
also go in `deployment/.env`: Compose passes that file to the bridge, and
Git leaves it alone on update.

Run every later command (update, logs, backup) from this folder with
`-f deployment/compose.yaml`: Compose then reads `deployment/.env`. The
Compose project is called `deployment`, after the file's folder. Keep that
name: under another one (`-p`), Compose would start a second bridge beside
the first, which holds port 8554. Another Compose project started from a
folder named `deployment` on the same machine shares the name; never use
`--remove-orphans` there.

In Portainer, the same file is deployed as a stack of a standalone Docker
environment (**Stacks → Add stack**). The bridge is on the host network
(camera discovery by LAN broadcast); API and RTSP stay on `127.0.0.1`. The
cameras are kept in the named volume `netvue-bridge-data` and come back when
the container is recreated. The bridge is restarted if it stops; a stuck
bridge shows as `unhealthy` in `docker ps` and Portainer (only Swarm replaces
it).

Cameras are added and watched in the bridge's
[web interface](./bridge.md#web-interface), `http://127.0.0.1:8765/` on its
machine (an SSH tunnel `ssh -L 8765:127.0.0.1:8765 <server>` leads there from
another computer). The first visit creates the administrator account.

### Variant: without Docker (executable)

Each [release](https://github.com/mtx26/netvue-bridge/releases/latest) holds
the bridge for Linux, `netvue-bridge_linux_amd64.tar.gz` and
`netvue-bridge_linux_arm64.tar.gz`: the `netvue-bridge` executable, the
FFmpeg it uses for the microphone, the live view and the camera images, and
their licences.
`checksums.txt` lists their SHA-256. Both executables are static: they need
no library. On arm64, replace `amd64` with `arm64`:

```sh
base=https://github.com/mtx26/netvue-bridge/releases/latest/download
curl -fL -O "$base/netvue-bridge_linux_amd64.tar.gz" -O "$base/checksums.txt"
sha256sum -c --ignore-missing checksums.txt
tar -xzf netvue-bridge_linux_amd64.tar.gz
cd netvue-bridge_linux_amd64
mkdir -p "$HOME/.netvue-bridge"
NETVUE_CAMERAS_FILE="$HOME/.netvue-bridge/cameras.json" PATH="$PWD:$PATH" \
  ./netvue-bridge serve --source 192.168.1.10
```

`--source` is the machine's LAN IPv4. The bridge finds FFmpeg in `PATH`.
Keep `NETVUE_CAMERAS_FILE` outside the extracted folder, so that an update
keeps the cameras. Start it as a service of the system (systemd, for
example) to restart it after a failure.

### Variant: Home Assistant OS (app)

On Home Assistant OS, the bridge is installed as an app:

1. Add the app repository with this button:

   [![Add the app repository](https://my.home-assistant.io/badges/supervisor_add_addon_repository.svg)](https://my.home-assistant.io/redirect/supervisor_add_addon_repository/?repository_url=https%3A%2F%2Fgithub.com%2Fmtx26%2Fnetvue-bridge)

   Or, in **Settings → Apps → App store**, menu **⋮ → Repositories**, add
   `https://github.com/mtx26/netvue-bridge`.
2. Install **Netvue Bridge**. In **Configuration**, set `source` to the IPv4
   of the HA machine on the cameras' LAN, then start it.
3. Install the integration ([step 3](#3-install-the-netvue-bridge-integration)).
   Home Assistant then offers the app's bridge by itself, under **Settings →
   Devices & services → Discovered**, token included: choose **Add**
   ([details](./home-assistant.md#bridge-found-by-itself)). Adding it by hand
   also works: the default URL, `http://127.0.0.1:8765`, with no token unless
   `api_token` is set.

The other options, to change before step 3 or followed by a restart of the
app; `api_token` appears under **Show unused optional configuration options**:

| Option | Default | Role |
|---|---|---|
| `rtsp_port` | 8554 | RTSP port from 1024, when 8554 is taken (a go2rtc app); HA follows it, cameras already in Frigate keep the old one |
| `sub_stream` | on | `_sd` substream; off, one camera session instead of two (`NETVUE_SUB_STREAM=0`), and Frigate detects on the HD stream; for cameras already in Frigate, fix the detection input ([Automatic camera addition](./frigate.md#automatic-camera-addition)) |
| `api_token` | none | API token, at least 16 characters among letters, digits and `._~+/=-`; HA then asks for it ([Token on the loopback](./network-and-security.md#token-on-the-loopback)) |
| `listen_lan` | off | API and RTSP on all interfaces instead of `127.0.0.1`; needs `api_token`. Players on other machines read `rtsp://netvue:<password>@<HA IPv4>:<rtsp_port>/<stream>` ([Players and recorders on another machine](./network-and-security.md#players-and-recorders-on-another-machine)) |

Limits:

- Port 8765 (API) and the RTSP port of the host must be free. The go2rtc
  built into HA uses 18554 and does not interfere.
- The app is on the host's network (UDP discovery broadcast). By default, API
  and RTSP listen only on `127.0.0.1`, without a token: HA itself, HA OS
  services and apps on the host network, including those from a third-party
  repository, can call them. `api_token` closes the API; RTSP stays open
  without credentials on the loopback.
- The Frigate app is not on the host network and cannot read `127.0.0.1`:
  this combination is not supported.
- The bridge's [web interface](./bridge.md#web-interface) is not offered:
  without ingress, it is reachable only from the host, or from the LAN with
  `listen_lan` (plain HTTP).
- If a bridge already runs on another machine, the app is not needed:
  Netvue Bridge connects to it through **Connection to the bridge**
  ([Network and security](./network-and-security.md#bridge-on-another-machine-than-home-assistant)).

The cameras and the Netvue accounts (`cloud.json`) are kept in the app's
folder: they survive restarts and updates, and an HA backup includes them,
the accounts' password MD5 too. The bridge runs with its own user; the
startup script is root only long enough to give it the `/data` folder, which
the Supervisor creates as root.

## 3. Install the Netvue Bridge integration

Home Assistant installs the integration through its **Marketplace** (formerly
HACS), which follows the versions published on GitHub:

1. In the Marketplace, menu **⋮ → Custom repositories**: add
   `https://github.com/mtx26/netvue-bridge`, category **Integration**.
2. Install **Netvue Bridge**, then restart Home Assistant.

## 4. Configure the integration

1. **Settings → Devices & services → Add integration → Netvue Bridge**. One
   entry per bridge: **Add hub** on the Netvue Bridge page adds another one.
2. Submit: the integration checks that the bridge answers (otherwise: "Cannot
   reach the Netvue bridge"). The **Connection to the bridge** section is for
   a bridge on another machine, or for the token of a bridge kept on the
   loopback ([token on the loopback](./network-and-security.md#token-on-the-loopback));
   the **Frigate** section chooses the Frigate instance that receives the
   cameras (to be done after step 6 if Frigate is not installed yet). The
   cameras already in the bridge appear on their own.
3. For microphone and video away from home, see
   [Remote access](./remote-access.md): the relay is set up in Home
   Assistant, not in Netvue Bridge.

## 5. Add the cameras

On the integration's page, click **Add camera**, then **Camera already
installed**. The form starts a LAN search through the bridge and lists the
cameras found that are not configured yet; you can also type a camera's
private IPv4. Give a name (for example "Entrance") and submit: the session
starts immediately.

A new or reset camera can be set up without the Netvue app once the bridge
has a Netvue account: **Add camera → New or reset camera**
([details](./home-assistant.md#managing-cameras)).

Then check the camera entity's image, the **HD stream unavailable** sensor
(`off`) and the **Camera state** (**Live**, see
[Use in Home Assistant](./home-assistant.md#camera-states)).

## 6. Connect Frigate

Frigate is installed separately: on the bridge's host, move its ports first
([Frigate on the bridge's host](./frigate.md#frigate-on-the-bridges-host)).
Then follow its [setup](./frigate.md#getting-started): MQTT broker, HA's
MQTT integration, the Frigate integration, choosing this instance in Netvue
Bridge (⋮ → **Reconfigure**, **Frigate** section), then, as you wish, phone
alerts through [`mtx26/ha-blueprints`](https://github.com/mtx26/ha-blueprints).

## Update

The bridge and the integration go together, at the same version `X.Y.Z`,
and can be updated in either order. An integration newer than the bridge
only reads it, with the repair **Netvue bridge outdated**, until the bridge
is updated; an integration from 0.24.0 on works with a newer bridge. The
RTSP streams and Frigate do not stop. Only an integration older than 0.24.0,
Netvue Local included, must be updated first: it silently removes from a
0.24.0 or later bridge the cameras added through its web page.

1. **Integration**: the Marketplace offers each published version; update,
   then restart Home Assistant.
2. **Bridge**, depending on the installation:
   - **Portainer stack**: `latest` does not update an already deployed
     stack. Update the stack with **Re-pull image** enabled. This keeps the
     stack file pasted at installation: when
     [deployment/go-stack.yaml](../deployment/go-stack.yaml) has changed
     (see the version's
     [release notes](https://github.com/mtx26/netvue-bridge/releases)),
     open the stack's **Editor** instead, replace its content with the
     current file, keep the variables and the options added under
     `environment:`, and update with **Re-pull image**.
   - **Bridge alone (Docker Compose)**, from the cloned folder:

     ```sh
     git pull
     docker compose -f deployment/compose.yaml pull
     docker compose -f deployment/compose.yaml up -d
     ```

   - **Executable**: download the new archive as at
     [installation](#variant-without-docker-executable), stop the bridge,
     extract the archive in the same folder, then start the bridge again.
     The cameras stay in `NETVUE_CAMERAS_FILE`.
   - **HA OS app**: **Settings → Apps → Netvue Bridge → Update**, offered
     once the new version is published.

A version may require one more step: see its
[release notes](https://github.com/mtx26/netvue-bridge/releases).

### Channels and rollback

| Channel | Images | Integration |
|---|---|---|
| **Stable** | `X.Y.Z`, and `latest` for the highest | Published version (GitHub release `vX.Y.Z`), offered by the Marketplace |
| **Development** | `edge`: the latest commit of `main` | Default branch, if the Marketplace is set to it |

- Pin or go back to a bridge version:
  `NETVUE_BRIDGE_IMAGE=ghcr.io/mtx26/netvue-bridge-go:X.Y.Z`, then update the
  stack. An `X.Y.Z` tag designates a version; only the digest (`@sha256:…`)
  pins an image exactly.
- Go back to an integration version: in the Marketplace, **Redownload** and
  choose the version, then restart HA. Once migrated from Netvue Local, the
  integration cannot go back before 0.22.0.
- Follow the development channel: `NETVUE_BRIDGE_IMAGE=…:edge`.

Publishing versions and checking an image:
[Versions and verification](./testing.md#versions-and-verification).

## Back up and restore the bridge

The cameras (`cameras.json`), the web interface administrator
(`admin.json`) and the Netvue accounts (`cloud.json`, whose password MD5s open
the accounts like the passwords) are in the bridge's volume: `netvue-bridge-data` with Docker
Compose, `<stack>_netvue-bridge-data` in a Portainer stack
(`docker volume ls`). The API token, if used (bridge on another machine, or
[token on the loopback](./network-and-security.md#token-on-the-loopback)), is
a Docker secret to be backed up separately, outside Git.

Backup (steps 1, 2 and 4) and restore (steps 1, 3 and 4) are done separately;
in a stack, on the bridge's node (`NETVUE_NODE`), where the volume is.

1. Stop the bridge: `docker compose -f deployment/compose.yaml stop` (from
   the cloned folder), or in a stack set the service to
   0 (`docker service scale <stack>_netvue-bridge=0`), since Swarm would
   restart it otherwise.
2. Archive the volume and check that the archive contains `cameras.json` (a
   wrong volume name creates an empty volume and an empty archive, with no
   error):

   ```bash
   volume=netvue-bridge-data # <stack>_netvue-bridge-data in a stack
   docker run --rm -v "$volume:/data:ro" -v "$PWD:/backup" busybox tar -C /data -cf /backup/netvue-bridge-data.tar .
   tar -tf netvue-bridge-data.tar | grep cameras.json
   ```

3. Restore, into a new or empty volume, before starting the bridge:

   ```bash
   docker run --rm -v "$volume:/data" -v "$PWD:/backup:ro" busybox tar -C /data -xpf /backup/netvue-bridge-data.tar
   ```

4. Restart the bridge (`docker compose -f deployment/compose.yaml start`, or
   the service back to 1).

The restarted bridge finds its cameras, their names and the administrator
again, with no duplicates, and saves its changes again
(`scripts/restore-check.sh`, isolated test with the public example's settings
and two simulated cameras). Home Assistant is backed up by its own backup
feature, which includes the HA OS app.

## From Netvue Local

The integration was called **Netvue Local** (domain `netvue_local`) until
0.21.0. Netvue Bridge 1.15.0 is the last version that migrates a Netvue
Local installation: migrate with 1.15.0 or older first
([procedure of 1.15.0](https://github.com/mtx26/netvue-bridge/blob/v1.15.0/docs/migration-netvue-local.md#procedure)),
then update.

## Migration from the old stack (before 0.4.0)

Only read this if the stack still contained MediaMTX or the in-house AI
(versions before 0.4.0).

- Update the stack and the integration together: the old integration calls
  WebRTC, AI and recording routes that the bridge no longer has.
- Portainer does not delete services removed from the file: tick **Prune
  services** when deploying, or delete `mediamtx`, `recordings-init`,
  `protected-recordings-init`, `netvue-ai` and `netvue-ai-init` by hand.
  Otherwise the old MediaMTX keeps port 8554 and the bridge does not start (it
  waits up to 30 s for the port to be freed).
- The old volumes remain on the node: `recordings` (in-house recordings and
  the old `.netvue-settings.json` file, which contains the TURN token in clear
  text), `recordings-protected` and `netvue-ai-config`. Deleting them erases
  this data for good: first retrieve the videos to keep. If `recordings` is
  kept, delete this TURN key in Cloudflare.
- Remove the `custom:netvue-*` cards from the dashboards, which no longer
  exist, and replace them with HA camera cards. Automations that used the
  integration's AI triggers or events must be redone with Frigate.

## See also

- [Use in Home Assistant](./home-assistant.md)
- [Network and security](./network-and-security.md)
- [Remote access](./remote-access.md)
- [Frigate](./frigate.md)
- [Troubleshooting](./troubleshooting.md)
