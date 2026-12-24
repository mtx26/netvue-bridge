# Home Assistant integration life cycle

These UML sequence diagrams show the Netvue Bridge integration in Home
Assistant. The bridge holds the camera list; Home Assistant follows it and
changes it. The first diagram covers the bridge entry, the second the cameras.

The bridge's API paths start with `/api/v1` (`GET /status` is
`GET /api/v1/status`).

## Bridge entry

```mermaid
%%{init: {"sequence": {"actorMargin": 30, "width": 130}}}%%
sequenceDiagram
    actor User
    participant Flow as Config flow
    participant Entry as Bridge entry
    participant Coord as Coordinator
    participant Bridge as Netvue bridge<br/>API, RTSP

    Note over User,Bridge: Add the bridge entry
    User->>Flow: URL (empty: bridge<br/>on this host), token
    Flow->>Bridge: GET /status
    alt invalid, 401, unreachable
        Flow-->>User: form error
    else accepted
        Flow->>Entry: entry created
    end
    Note over User,Bridge: Load the entry, also at each reload
    Entry->>Bridge: GET /status
    alt 401
        Entry-->>User: reauthentication (below),<br/>loading stops
    else unreachable
        Entry-->>User: not ready, retried later
    else bridge answers
        Entry->>Coord: first update
    end
    Note over Entry,Bridge: Unloading or deleting the entry<br/>stops no bridge session:<br/>their readers keep reading them.
    Note over User,Bridge: Reconfigure or reauthenticate
    alt Reconfigure
        User->>Flow: URL, token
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
    Note over Coord,Bridge: The stream name never changes:<br/>its readers keep reading the camera.
    Note over User,Bridge: Add a camera in HA
    User->>Flow: Add camera → Camera already installed
    Flow->>Bridge: POST /discovery (starts no session)
    Bridge-->>Flow: addresses and serial numbers
    User->>Flow: address, name, quality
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
        User->>Flow: name, address, quality
        Flow->>Bridge: PATCH /cameras/{host} {host, quality, name}
        Flow->>Entry: same subentry<br/>and stream, reload
    else rename on the device page
        User->>Entry: renames the device<br/>(device registry event)
        Entry->>Coord: send the name
        Coord->>Bridge: PATCH /cameras/{host} {name}
    else delete in HA
        User->>Entry: deletes the camera
        Entry->>Bridge: DELETE /cameras/{host}, then reload
    else add, change or delete in the bridge web page
        User->>Bridge: POST, PATCH or DELETE
        Note over Coord,Bridge: HA copies it at<br/>the next update.
    else Restart bridge session button
        User->>Entry: presses the button
        Entry->>Bridge: POST /cameras/{host}/stop<br/>unless stopped, then /start
        Entry->>Coord: refresh now
    end
```

## Where in the code

All files are in `custom_components/netvue_bridge/`.

| Participant | Files |
|---|---|
| Config flow | `config_flow.py` (bridge entry), `account_flow.py`, `camera_flow.py` (subentry flows) |
| Bridge entry | `__init__.py`, `button.py` |
| Coordinator | `coordinator.py`, `rtsp.py` |
| Netvue bridge API | `bridge_api.py` (client), `internal/manager/http.go` (server) |
