# Data model

This UML class diagram shows the data that outlives a restart: what the
bridge writes in its data volume, the options of the Home Assistant OS app,
and the config entry of the integration in Home Assistant. Each class is a
stored record, with its fields as they are named in the files.

```mermaid
classDiagram
    direction LR
    namespace bridge_data_volume {
        class SavedCamera {
            <<NETVUE_CAMERAS_FILE>>
            host: IPv4 string #123;PK#125;
            stream_name: string #123;unique#125;
            quality: hd | sd [0..1]
            name: string [0..1]
        }
        class BridgeIdentity {
            <<bridge_id>>
            id: 32 hex characters
        }
        class AdminPassword {
            <<admin.json>>
            salt: string
            hash: string
            iterations: int
        }
    }
    namespace home_assistant_os_app {
        class AppOptions {
            <<options.json>>
            source: IPv4 string
            rtsp_port: int
            sub_stream: bool
            listen_lan: bool
            api_token: string [0..1]
        }
    }
    namespace home_assistant_storage {
        class BridgeEntry {
            <<config entry netvue_bridge>>
            entry_id: string #123;PK#125;
            url: string [0..1]
            api_token: string [0..1]
            frigate_entry: string
            bridge_id: string [0..1]
            followed_streams: string[0..*]
            deleted_streams: string[0..*]
            rtsp_port: int [0..1]
        }
        class CameraSubentry {
            <<config subentry camera>>
            subentry_id: string #123;PK#125;
            unique_id = stream_name #123;unique#125;
            title: string
            host: IPv4 string
            stream_name: string
            quality: hd | sd
            serial_number: string [0..1]
            frigate: bool [0..1]
            frigate_offered: bool [0..1]
            frigate_camera: string [0..1]
        }
    }

    BridgeEntry "1" *-- "0..*" CameraSubentry : subentries
    CameraSubentry "0..1" .. "0..1" SavedCamera : same stream_name
    BridgeEntry "0..1" .. "0..1" BridgeIdentity : bridge_id = id
```

| Record | Where | Written by | Read by |
|---|---|---|---|
| `SavedCamera` | JSON array in `NETVUE_CAMERAS_FILE` (`/data/cameras.json` in the provided deployments) | the bridge, whole and synced, at each add, change or deletion (`saveCameras`) | the bridge at startup (`restoreCameras`) |
| `BridgeIdentity` | `bridge_id`, next to the cameras file | the bridge, once, at the first start (`loadInstanceID`) | the bridge, which reports it as `instance_id` in its status |
| `AdminPassword` | `admin.json`, next to the cameras file | the bridge, when the web password is set or changed (PBKDF2-SHA256) | the bridge at each web login |
| `AppOptions` | `/data/options.json` of the Home Assistant OS app | the Home Assistant Supervisor, from the app's options | `run.sh`, which turns them into the bridge's variables |
| `BridgeEntry`, `CameraSubentry` | Home Assistant's config entries (`.storage/core.config_entries`) | the integration's flows, coordinator and Frigate link, through Home Assistant | the integration at each load |

- Without `NETVUE_CAMERAS_FILE`, the bridge writes nothing: it forgets its
  cameras at each restart, takes a new identity and has no web interface.
- An unreadable `cameras.json` or `bridge_id` stops the bridge from starting
  ([why](../bridge.md#http-api-serve)).
- `CameraSubentry` follows `SavedCamera` by `stream_name`, which never
  changes; `BridgeEntry.bridge_id` is the identity of the bridge whose list
  it follows ([life cycle](./home-assistant-cycle.md#cameras)).
- `followed_streams` are the streams as last followed; `deleted_streams`
  those removed in Home Assistant that the bridge has not deleted yet.
- No secret of a camera is stored: its key, read in each discovery, stays in
  memory. The bridge also keeps in memory only its web sessions, its last
  LAN search and the health of each camera. Its API token is read from
  `NETVUE_API_TOKEN_FILE` and never written.
- The cameras that the integration adds to Frigate are written in Frigate's
  own configuration, which belongs to Frigate ([Frigate](../frigate.md)).
