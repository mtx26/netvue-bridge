# Home Assistant integration life cycle

These UML sequence diagrams show the Netvue Bridge integration in Home
Assistant. The bridge holds the camera list; Home Assistant follows it and
changes it. The first diagram covers the bridge entry, the second the cameras,
the third the optional Frigate link.

The bridge's API paths start with `/api/v1` (`GET /status` is
`GET /api/v1/status`), Frigate's with `/api` (`GET config` is
`GET /api/config`).

## Bridge entry

```mermaid
%%{init: {"sequence": {"actorMargin": 30, "width": 130}}}%%
sequenceDiagram
    actor User
    participant Flow as Config flow
    participant Entry as Bridge entry
    participant Coord as Coordinator
    participant FLink as Frigate link
    participant Bridge as Netvue bridge<br/>API, RTSP

    Note over User,Bridge: Add the bridge entry
    alt a Netvue Local entry exists
        Flow->>Entry: take over its cameras,<br/>devices and entities
    else no Netvue Local entry
        User->>Flow: URL (empty: bridge<br/>on this host), token,<br/>Frigate instance
        Note over Flow: The only Frigate<br/>instance is pre-filled.
        Flow->>Bridge: GET /status
        alt invalid, 401, unreachable
            Flow-->>User: form error
        else accepted
            Flow->>Entry: entry created
        end
    end
    Note over User,Bridge: Load the entry, also at each reload
    Entry->>Bridge: GET /status
    alt 401
        Entry-->>User: reauthentication (below),<br/>loading stops
    else unreachable, or takeover unfinished
        Entry-->>User: not ready, retried later
    else bridge answers
        Entry->>Coord: first update
        Entry->>FLink: start in the background<br/>(Frigate link)
    end
    Note over Entry,Bridge: Unloading or deleting the entry<br/>stops no bridge session:<br/>Frigate keeps reading them.
    Note over User,Bridge: Reconfigure or reauthenticate
    alt Reconfigure
        User->>Flow: URL, token,<br/>Frigate instance
    else token refused
        User->>Flow: new token,<br/>same URL
    end
    Flow->>Bridge: GET /status with the new settings
    alt invalid, 401, unreachable
        Flow-->>User: form error
    else accepted
        Flow->>Entry: saved, reload
        Note over Entry,Coord: Another URL: the new<br/>bridge gets HA's cameras,<br/>the old one keeps its own.
    end
```

## Cameras

```mermaid
%%{init: {"sequence": {"actorMargin": 30, "width": 130}}}%%
sequenceDiagram
    actor User
    participant Flow as Config flow
    participant Entry as Bridge entry
    participant Coord as Coordinator
    participant FLink as Frigate link
    participant Bridge as Netvue bridge<br/>API, RTSP

    Note over User,Bridge: Update, every 30 s
    loop
        Coord->>Bridge: GET /status
        alt unreachable or 401
            Coord-->>User: bridge unavailable,<br/>401: reauthentication
        else revision too old, or no instance_id
            Coord-->>User: repair "Netvue bridge outdated":<br/>the list is only read
        else instance_id not the followed one
            Coord->>Bridge: POST /cameras: HA cameras<br/>it lacks, PATCH {name}<br/>where it has none
            Coord->>Entry: follow instance_id<br/>once it has them all
            Note over Coord: Nothing is removed<br/>or added before:<br/>a bridge that lost its<br/>data must not empty HA.
        else followed bridge
            Coord->>Entry: subentries made<br/>as in the bridge:<br/>added, removed,<br/>address, quality,<br/>name copied
        end
        opt bridge read and not outdated, a camera lost:<br/>another serial number at its address, or unavailable
            Coord->>Bridge: POST /discovery<br/>(at most every 5 min)
            Coord->>Bridge: PATCH /cameras/{old host} {host}:<br/>where its serial number answers<br/>(swapped: DELETE, POST)
            Coord->>Entry: new address
        end
        Coord->>Bridge: RTSP DESCRIBE of each stream (H.264?)
        Coord-->>User: camera, sensors, button
    end
    Note over Entry,Coord: Adding, removing or changing<br/>a camera reloads the entry.
    Note over Coord,Bridge: The stream name never changes:<br/>Frigate keeps reading the camera.
    Note over User,Bridge: Add a camera in HA
    User->>Flow: Add camera → Camera already installed
    Flow->>Bridge: POST /discovery (starts no session)
    Bridge-->>Flow: addresses and serial numbers
    User->>Flow: address, name, quality,<br/>Add to Frigate (with a<br/>Frigate instance)
    Note over Flow: Refused if its address<br/>or serial number is in HA.<br/>Stream named after the<br/>serial, else the address.
    Flow->>Bridge: POST /cameras {host, stream_name, quality, name}
    alt refused: 409 or another error
        Flow-->>User: form error
    else accepted
        Note over Bridge: Saves its list,<br/>starts the session.
        Flow->>Entry: subentry (unique_id<br/>= stream name),<br/>reload
    end
    Note over User,Bridge: Set up a new or reset camera in HA
    User->>Flow: Add camera → New or reset camera:<br/>a photo of its label, or its serial
    Flow->>Bridge: POST /setup/label (the photo)
    Bridge-->>Flow: serial number
    User->>Flow: name, connection, Wi-Fi<br/>network and password
    Flow->>Bridge: POST /wifi-qr
    Flow-->>User: QR code, shown to the camera<br/>until it says "ding-dong"
    Flow->>Bridge: POST /setup/search {serial}
    alt not found in 2 min
        Flow-->>User: back to the network
    else found
        Flow->>Bridge: POST /setup/bind {serial, name, time_zone}
        Note over Bridge: Netvue account,<br/>then time zone.
        Flow->>Bridge: POST /cameras, as above
    end
    Note over User,Bridge: Change or remove a camera
    alt Reconfigure in HA
        User->>Flow: name, address, quality,<br/>Add to Frigate (with a<br/>Frigate instance)
        Flow->>Bridge: PATCH /cameras/{host} {host, quality, name}
        Flow->>Entry: same subentry<br/>and stream, reload
    else rename on the device page
        User->>FLink: renames the device<br/>(device registry event)
        FLink->>Coord: send the name
        Coord->>Bridge: PATCH /cameras/{host} {name}
        FLink->>FLink: name sync, with a Frigate<br/>instance (Frigate link)
    else delete in HA
        User->>Entry: deletes the camera
        Entry->>Bridge: DELETE /cameras/{host}, then reload
        Note over FLink: Frigate keeps the camera:<br/>nothing is removed there.
    else add, change or delete in the bridge web page
        User->>Bridge: POST, PATCH or DELETE
        Note over Coord,Bridge: HA copies it at<br/>the next update.
    else Restart bridge session button
        User->>Entry: presses the button
        Entry->>Bridge: POST /cameras/{host}/stop<br/>if supervising, then /start
        Entry->>Coord: refresh now
    end
```

## Frigate link

```mermaid
%%{init: {"sequence": {"actorMargin": 30, "width": 130}}}%%
sequenceDiagram
    actor User
    participant Entry as Bridge entry
    participant Coord as Coordinator
    participant FLink as Frigate link
    participant Bridge as Netvue bridge<br/>API, RTSP
    participant Frigate as Frigate<br/>API

    Note over User,Frigate: With a Frigate instance chosen in the entry
    loop each load, one at a time: cameras with<br/>Add to Frigate, never offered
        FLink->>Frigate: GET config
        alt Frigate reads its stream (any name)<br/>and has its go2rtc stream
            FLink->>Entry: offered, nothing written
        else name taken, or HTTP below 500 (401: authenticated port)
            FLink-->>User: repair "not added to Frigate"
        else unreachable, HTTP 5xx, too slow
            Note over FLink: Tried again<br/>at the next load.
        else name free, or the camera has this name<br/>but no go2rtc stream
            FLink->>Frigate: PUT config/set: camera, detect<br/>on _sd, record the main stream<br/>(skipped if it has the camera)
            FLink->>Frigate: PUT config/set and<br/>go2rtc/streams: go2rtc stream
            alt go2rtc stream refused
                FLink-->>User: repair "go2rtc #lt;name#gt;"
            else written
                FLink->>Entry: offered, with its Frigate name
            end
        end
    end
    FLink->>FLink: reload the Frigate<br/>integration if added

    opt Frigate starts (MQTT <prefix>/available if HA has MQTT and a Frigate is chosen,<br/>retained, so also at each load), or a device is renamed
        FLink->>Frigate: GET config<br/>(retried for about 5 minutes)
        FLink->>Entry: Frigate name of each<br/>camera, found by its stream
        FLink->>Coord: streams Frigate<br/>detects on
        FLink->>Frigate: PUT config/set: friendly_name<br/>= name in HA, no restart
        opt bridge on another host: RTSP password derived from its token
            FLink->>Frigate: GET config/raw_paths<br/>(config hides the credentials)
            FLink->>Bridge: GET /status:<br/>token accepted?
            FLink->>Frigate: PUT config/set: bridge URLs with<br/>the new password, one at a time
            Note over FLink,Frigate: Frigate keeps the URLs it got.<br/>A camera changes only if each input<br/>is exactly as Netvue Bridge writes it:<br/>no other secret is written in clear.
        end
    end
```


## Where in the code

All files are in `custom_components/netvue_bridge/`.

| Participant | Files |
|---|---|
| Config flow | `config_flow.py`, `migration.py` |
| Bridge entry | `__init__.py`, `button.py` |
| Coordinator | `coordinator.py`, `rtsp.py` |
| Frigate link | `frigate.py` |
| Netvue bridge API | `bridge_api.py` (client), `internal/manager/http.go` (server) |
