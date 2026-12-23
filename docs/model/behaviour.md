# Dynamic model

What the system does over time. The scenarios (+1 view) come first: the use
cases and two of them written out. The process view follows in three pages:
the sequences of a camera session, those of the Home Assistant integration,
and the states of a camera.

| Page | Diagrams |
|---|---|
| [Camera session](./camera-session.md) | Sequences: connection and supervision, LIVE reception (commands and audio, video), RTSP readers and microphone |
| [Home Assistant integration life cycle](./home-assistant-cycle.md) | Sequences: bridge entry, cameras in both directions, Frigate link |
| [Camera states](./camera-states.md) | States: supervision, main stream health |

## Use cases

This UML use case diagram shows what a user does with Netvue Bridge, the
bridge and its Home Assistant integration together. Detection, recording and
motion alerts are Frigate's and Home Assistant's, outside the system: the
bridge only serves them the streams ([Frigate](../frigate.md)).

```mermaid
flowchart LR
    user(["«actor»<br/>User"])
    subgraph system["Netvue Bridge"]
        watch(["UC1 Watch a camera live"])
        talk(["UC2 Talk through the camera"])
        add(["UC3 Add a camera"])
        search(["UC4 Search the LAN for cameras"])
        offer(["UC5 Add a camera to Frigate"])
        edit(["UC6 Change or remove a camera"])
        restart(["UC7 Restart a camera session"])
        health(["UC8 Check a camera's health"])
        setup(["UC9 Set up a new or reset camera"])
    end
    camera(["«actor»<br/>Netvue camera"])
    go2rtc(["«actor»<br/>HA's go2rtc"])
    frigate(["«actor»<br/>Frigate"])
    cloud(["«actor»<br/>Netvue cloud"])

    user --- watch
    user --- add
    user --- edit
    user --- restart
    user --- health
    talk -. "«extend» [microphone pressed]" .-> watch
    add -. "«include»" .-> search
    setup -. "«extend» [new or reset camera]" .-> add
    setup --- camera
    setup --- cloud
    offer -. "«extend» [Add to Frigate,<br/>a Frigate instance chosen]" .-> add
    watch --- go2rtc
    watch --- camera
    search --- camera
    offer --- frigate
```

- UC4 runs at the start of UC3, in Home Assistant and in the bridge's web
  page; in both, an address can also be typed.
- UC2 works only in the main stream, with one speaker per camera at a time.

### UC1 Watch a camera live

| Field | Content |
|---|---|
| ID | UC1 |
| Name | Watch a camera live |
| Description | The user sees and hears a camera in Home Assistant's player. |
| Primary actor | User |
| Preconditions | The camera is in the bridge and `live`; the integration is set up. |
| Postconditions | Nothing changes in the bridge: the viewer reads the stream already published, and the camera keeps a single session. |
| Main scenario | 1. The user opens the camera in a Home Assistant card or dialog.<br/>2. HA's go2rtc reads `/‹name›` from the bridge's RTSP server (`DESCRIBE`, `SETUP`, `PLAY`).<br/>3. The bridge answers with the published stream: H.264 and the camera's AAC or PCM sound.<br/>4. go2rtc sends it to the browser over WebRTC, the sound converted to Opus.<br/>5. The user sees and hears the camera. |
| Alternate scenarios | 1a. The user is away from home: WebRTC goes through Home Assistant's relay ([remote access](../remote-access.md)); back to step 2.<br/>3a. The stream is not published (no image yet, camera away): the bridge answers 404 after 3 s.<br/>3a.1. The player shows no video; the **Camera state** sensor tells why ([states](../home-assistant.md#camera-states)). The use case ends.<br/>5a. The user presses the microphone: UC2. |
| Trigger | The user opens the camera's live view. |

### UC3 Add a camera

| Field | Content |
|---|---|
| ID | UC3 |
| Name | Add a camera |
| Description | The user adds a camera of the LAN in Home Assistant; the bridge takes it into its list and starts its session. |
| Primary actor | User |
| Preconditions | The bridge entry is loaded: the bridge answers. |
| Postconditions | The camera is in the bridge's list, saved, and supervised (`reconnecting`, then `live`); Home Assistant has its subentry, device and entities. |
| Main scenario | 1. The user chooses **Add camera → Camera already installed** in the Netvue Bridge entry.<br/>2. The integration asks the bridge for a LAN search (UC4, `POST /api/v1/discovery`).<br/>3. The bridge returns the addresses and serial numbers found; the form lists those not yet in Home Assistant.<br/>4. The user picks an address and gives a name, a quality and **Add to Frigate**.<br/>5. The integration names the stream after the serial number, else the address.<br/>6. The integration sends the camera to the bridge (`POST /api/v1/cameras`).<br/>7. The bridge saves its list and starts the session.<br/>8. The integration creates the camera subentry and reloads the entry. |
| Alternate scenarios | 1a. The user chooses **New or reset camera**: UC9, its label's serial number, its network and Wi-Fi QR code, then the bridge searches the LAN for that serial (`POST /api/v1/setup/search`) and binds the camera to one of its Netvue accounts (`POST /api/v1/setup/bind`); back to step 5 with the address found ([setup](../home-assistant.md)).<br/>3a. The search fails or finds no new camera: the form says so, and the user types the address; back to step 4.<br/>4a. The address or the serial number is already in Home Assistant: form error; back to step 4.<br/>7a. The bridge refuses (409: address or stream already there; another error): form error; back to step 4.<br/>8a. **Add to Frigate** is on and a Frigate instance is chosen: at the reload, UC5 adds the camera to Frigate. |
| Trigger | The user adds a camera. |
