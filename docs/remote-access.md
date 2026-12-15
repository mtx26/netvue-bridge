# Remote access

Live view and microphone go through the WebRTC of Home Assistant (go2rtc) or
Frigate. To make them reachable away from home (4G/5G), set up a relay **in
Home Assistant**, once for all cameras, Frigate included:

- the community integration
  [Cloudflare TURN](https://github.com/luiscast84/ha-cloudflare-turn) (no open
  port or VPN);
- or `web_rtc: ice_servers` in `configuration.yaml`
  ([documentation](https://www.home-assistant.io/integrations/web_rtc/));
- or Home Assistant Cloud (Nabu Casa).

Netvue Bridge has had no TURN setting since 0.24.0
([#53](https://github.com/mtx26/netvue-bridge/issues/53)). On update, the
integration removed the stored TURN key by itself; the key still has to be
deleted in the Cloudflare dashboard if it is no longer used.

## Frigate live view: `stun:8555` candidate

Frigate's starting configuration (stack) announces the `stun:8555` candidate
(`go2rtc: webrtc: candidates: [stun:8555]`): its public address, found by
STUN, on its WebRTC port.

- It opens no port. It only helps if the router forwards port 8555 to
  Frigate's machine, or keeps this port while translating the address;
  otherwise live view goes through the relay set up in HA.
- Measured on 4G: live view started in about 0.5 s, through this direct path.
- An already written Frigate configuration does not change: add the candidate
  in its editor.

The bridge's RTSP and API stay on the LAN: never expose them on the Internet
([Network and security](./network-and-security.md)).

## Level of evidence

| Path | Evidence |
|---|---|
| Frigate live view and microphone on 4G, direct path (`stun:8555`) | Real, 2026-12-14; relay never used |
| HA player away from home through HA's relay (Cloudflare TURN, `ice_servers`, Nabu Casa) | Not tested in real use since the TURN was removed from the bridge |
| Former bridge TURN (removed in 0.24.0) | Real on 4G on 2026-12-09, video and microphone |

Details per software: [Compatibility](./compatibility.md#home-assistant).
