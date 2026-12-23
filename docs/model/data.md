# Data model

This UML class diagram shows the data that outlives a restart, with the
field names of the files: the bridge's data volume, the Home Assistant OS
app's options and the integration's config entry.

```mermaid
classDiagram
    direction LR
    %% sync: data
    namespace bridge_data_volume {
        class SavedCamera {
            <<NETVUE_CAMERAS_FILE>>
            host: IPv4 or relay-serial string #123;PK#125;
            stream_name: string #123;unique#125;
            quality: hd | sd [0..1]
            relay_quality: hd | sd [0..1]
            name: string [0..1]
            serial_number: string [0..1]
        }
        class NetvueAccount {
            <<cloud.json>>
            email: string
            password_md5: 32 hex characters
            udid: 32 hex characters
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
| Ignored cameras | JSON array of serial numbers in `ignored.json`, next to the cameras file | the bridge, when a camera with a known serial is deleted or added again (`setIgnored`) | the bridge at startup, so that it does not add them again from its Netvue accounts |
| `BridgeIdentity` | `bridge_id`, next to the cameras file | the bridge, once, at the first start (`loadInstanceID`) | the bridge, which reports it as `instance_id` in its status |
| `AdminPassword` | `admin.json`, next to the cameras file | the bridge, when the web password is set or changed (PBKDF2-SHA256) | the bridge at each web login |
| `NetvueAccount` | JSON array in `cloud.json`, next to the cameras file, mode 0600, in the order added (a single object written by 1.10 or before is still read) | the bridge, whole and synced, once the Netvue cloud accepts a login (`PUT /api/v1/cloud/accounts`, from the web page or the integration) and at each removal (`DELETE /api/v1/cloud/accounts/{email}`) | the bridge at startup, to read the cloud |
| `AppOptions` | `/data/options.json` of the Home Assistant OS app | the Home Assistant Supervisor, from the app's options | `run.sh`, which turns them into the bridge's variables |
| `BridgeEntry`, `CameraSubentry` | Home Assistant's config entries (`.storage/core.config_entries`) | the integration's flows, coordinator and Frigate link, through Home Assistant | the integration at each load |

- Without `NETVUE_CAMERAS_FILE`, the bridge writes nothing: it forgets its
  cameras at each restart and has no web interface.
- `CameraSubentry` follows `SavedCamera` by `stream_name`, which never
  changes; `BridgeEntry.bridge_id` names the bridge whose list it follows
  ([life cycle](./home-assistant-cycle.md#cameras)).
- No camera key is stored: read in each discovery, it stays in memory, like
  the web sessions, the health of each camera and what the Netvue cloud
  last gave about it. The API token is only read (`NETVUE_API_TOKEN_FILE`).
- Home Assistant keeps only the e-mail of each Netvue account, in its device:
  its form sends the password to the bridge. A camera's `serial_number`,
  learnt at discovery, finds it in the Netvue cloud.
