# Network and security

This page says who can reach the bridge, and how to open it to another
machine: Home Assistant elsewhere than on the bridge, or a player, NAS or
recorder that reads the streams. The options mentioned are described in
[Go bridge](./bridge.md#options-and-variables).

## By default: loopback only

The bridge's API (`8765`) and RTSP (`8554`) listen only on `127.0.0.1`,
without authentication. Any process on the machine's host network can
therefore call them: Home Assistant, Frigate, but also any other container on
the host network. A camera it deletes from the bridge also disappears from
HA, with its device and entities.

Without a token, the API rejects a request whose `Host` header is not
`localhost` or a loopback address such as `127.0.0.1` or `[::1]` (421): a web page whose name points to the
loopback interface (DNS rebinding) cannot use it from the browser of the
bridge's machine.

Never publish these ports on the Internet, and never relay them from the
bridge's machine (proxy, port forwarding): the relay would be a local reader,
exempt from credentials.

### Token on the loopback

When other containers share the host network (monitoring, other stacks), give
the bridge a token without opening it: only Home Assistant, which holds the
token, then drives the API. RTSP stays without credentials on the loopback, so
a Frigate on the same host does not change.

1. Create the Docker secret `netvue_api_token` (value from
   `openssl rand -hex 32`, at least 16 characters).
2. In the stack, keep the API on the loopback and give the secret to the
   bridge: `secrets: [netvue_api_token]` in the service,
   `NETVUE_API_TOKEN_FILE: /run/secrets/netvue_api_token` in its environment,
   and `netvue_api_token: {external: true}` under the top-level `secrets`.
3. Home Assistant gets 401 and asks for the token by itself
   (**Authentication expired for Netvue Bridge** in Settings → System →
   Repairs, or **Reconfigure** on the Netvue Bridge card of Settings →
   Devices & services, see [Repairs](./home-assistant.md#repairs)): enter it
   there. Integration 1.2.0 or later.

Keep a copy of the token readable by its owner only: the bridge's status
(`/api/v1/status`) now needs it too (`Authorization: Bearer <token>`).

## Listening and authentication

| Setting | API (`--listen`) | RTSP (`--rtsp-listen`) | Who can read |
|---|---|---|---|
| No token (default) | `127.0.0.1:<port>` only; loopback `Host` header | `127.0.0.1:<port>` only | Any process on the machine |
| With `NETVUE_API_TOKEN_FILE` | `127.0.0.1` or all interfaces (`0.0.0.0`, `::`); `Authorization: Bearer <token>` required everywhere, loopback included (401 otherwise) | `127.0.0.1` or all interfaces | Loopback: without credentials. Elsewhere: user `netvue` and a password derived from the token |

- The token is a file, preferably a Docker secret, of at least 16
  characters. The bridge refuses to start otherwise.
- The image's health check queries `127.0.0.1` at the port of `NETVUE_LISTEN`
  with this same file: hence the choice between `127.0.0.1` and all
  interfaces, with no intermediate address.
- The token, the RTSP password and the Netvue account's password (set from
  HA or the web page) travel in clear text: between two machines, go through
  a TLS reverse proxy (`https://` URL in HA) or a VPN. RTSP is not encrypted:
  LAN or VPN only.

## Bridge on another machine than Home Assistant

1. Create the token in a Docker secret. In Portainer: **Secrets → Add
   secret**, name `netvue_api_token`, value taken from `openssl rand -hex 32`.
2. In the stack, give the secret to the bridge and open its listeners:

   ```yaml
   services:
     netvue-bridge:
       environment:
         NETVUE_CAMERAS_FILE: /data/cameras.json
         NETVUE_LISTEN: 0.0.0.0:8765
         NETVUE_RTSP_LISTEN: 0.0.0.0:8554
         NETVUE_API_TOKEN_FILE: /run/secrets/netvue_api_token
       secrets: [netvue_api_token]
   secrets:
     netvue_api_token:
       external: true
   ```

   The rest of the service does not change. A Swarm secret is readable by the
   bridge's user (mode 0444 by default). This stack file was only tried in an
   isolated equivalent (`scripts/remote-rtsp-check.sh`, token mounted as a
   file): check that the service starts. With Docker Compose, declare the
   secret with `file:`.
3. In Home Assistant, **Netvue Bridge → Reconfigure → Connection to the
   bridge**: the URL (`http://<bridge IPv4>:8765`, or `https://` behind a TLS
   reverse proxy on the bridge's machine) and the content of the token file.
   Cameras, entities and stream names are kept: the new bridge receives HA's
   cameras; the old one keeps its own.

Once its API listens on the LAN, the bridge announces itself there by mDNS
(`_netvue-bridge._tcp`: its API port and its `instance_id`, never the
token), and a Home Assistant that does not have it yet offers it
([details](./home-assistant.md#bridge-found-by-itself)); `NETVUE_MDNS=0`
stops the announcement. Anything on the LAN can announce a bridge and so
have Home Assistant ask for a token: check that the address shown is your
bridge's before typing it, as the token goes there over plain HTTP. Home
Assistant never moves a bridge it already has to an announced address.

HA then reads the streams on the bridge's host and RTSP port, which its
status gives (`rtsp://<bridge host>:8554` by default), with the
credentials derived from the token, which it computes by itself. When the
bridge refuses the token (401: token changed on the bridge), HA asks for the
new one (see [Repairs](./home-assistant.md#repairs)), then reloads the entry
with its cameras and gives Frigate the new RTSP password
([New bridge token](./frigate.md#new-bridge-token)).

Frigate receives the cameras with the same address as HA
([automatic addition](./frigate.md#automatic-camera-addition)). With a
bridge on HA's machine, without **Connection to the bridge**, this address is
`127.0.0.1`: only a Frigate on the network of the bridge's machine can read
it. For a Frigate elsewhere, set **Connection to the bridge** as above.
A camera already offered keeps its old address in Frigate: fix it by hand.

## Players and recorders on another machine

With the token and `NETVUE_RTSP_LISTEN: 0.0.0.0:8554` (previous section), a NAS,
VLC or another Frigate reads the streams over RTSP/TCP, with no go2rtc relay
or API access:

- HD: `rtsp://netvue:<password>@<bridge IPv4>:8554/<stream name>`;
- SD: the same path followed by `_sd` (the stream name appears in the
  bridge's web interface, which copies these URLs, and in
  `GET /api/v1/status`).

The password is the first 32 hexadecimal characters of
`HMAC-SHA256(token, "netvue-bridge rtsp")`. Compute it from the token file:

```bash
printf 'netvue-bridge rtsp' | openssl dgst -sha256 -hmac "$(tr -d '[:space:]' < /path/to/token)" | awk '{print substr($NF, 1, 32)}'
```

The bridge accepts Basic and Digest authentication. This password:

- does not allow administering the bridge (the API rejects it);
- gives reading **and** the backchannel of the main stream: its holder can
  speak through the camera's speaker. A player that does not request the
  backchannel does not take the microphone;
- is shared by all remote players: to revoke it, change the bridge's token,
  then enter it again in Home Assistant (it asks for it) and in each remote
  player. Netvue Bridge then updates Frigate's URLs of the cameras it offered
  ([New bridge token](./frigate.md#new-bridge-token)); in Frigate's other
  URLs, replace the password with the one computed above;
- may appear in the URL shown by FFmpeg's debug log in HA.

Only hand it to trusted players.

Generic example for Frigate, with a camera whose stream is called `front`, as
Netvue Bridge offers it (validated in real use). On the bridge's machine, the
address is `127.0.0.1`, without credentials; elsewhere,
`netvue:<password>@<bridge IPv4>`:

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
    motion:
      mask: # clock and logo of the image
        timestamp:
          coordinates: 0.02,0.02,0.37,0.02,0.37,0.13,0.02,0.13
        logo:
          coordinates: 0.8,0.02,0.98,0.02,0.98,0.13,0.8,0.13
```

go2rtc, MediaMTX, VLC and recorders (Agent DVR, ZoneMinder, Shinobi,
motionEye, Scrypted): proven settings and limits in
[Recorders and other software](./recorders.md).

## Web interface open to the LAN

The web interface follows the API's listener: with the token and
`--listen 0.0.0.0:8765`, it is reachable from the LAN. Creating the
administrator account then requires the token. Between two machines, put it
behind a TLS proxy. Account protections: [Go bridge](./bridge.md#web-interface).

## Cameras and container

- A camera gives its local key to any device on its network that sends a
  discovery request (UDP 36868); with it, that device can watch the camera
  and use its speaker without the bridge, whose token protects only the
  bridge. The protocol is not encrypted: keep the cameras on a trusted or
  isolated network.
- `NETVUE_ALLOW_NONPRIVATE=1` lets the bridge reach cameras outside the
  private ranges. Their key, video and speaker then travel in clear on that
  path: use it only through an encrypted VPN or a routed private link, never
  for a camera exposed to the Internet. Whoever can add a camera (API token
  or web account) can then make the bridge send discovery datagrams (UDP
  36868) to any unicast IPv4 address, and connect over TCP to whatever
  answers there as a camera.
- The bridge logs neither camera key, nor token, nor raw data; it logs the
  cameras' display names, IPv4 addresses and stream names.
- The bridge's container runs unprivileged (`cap_drop: ALL`), with a
  read-only root and a non-root user (10001).

## See also

- [Installation](./installation.md)
- [Go bridge: options, API and ports](./bridge.md)
- [Remote access](./remote-access.md)
- [Troubleshooting: connection refused](./troubleshooting.md#connection-refused-401-421)
