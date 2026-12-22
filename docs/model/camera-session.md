# Camera session

These UML sequence diagrams show one camera session of the Go bridge. The
first covers who starts the session, discovery, login, the LIVE request and
supervision with reconnection. The next three cover what happens while the
session runs: command and audio reception, video reception, then RTSP
serving to readers and the microphone backchannel to the camera. The states
these steps lead to are in [Camera states](./camera-states.md).

Q is a Netvue request and A its answer, with version V, result C and
parameters P ([protocol](../netvue-protocol.md)). Solid arrows are calls
or packets sent, dashed arrows are replies, open arrows are callbacks.

## Connection and supervision

```mermaid
sequenceDiagram
    autonumber
    actor Caller as Manager (serve)<br/>or CLI run, test
    participant Sup as Supervisor
    participant Ses as Camera session
    participant Cam as Netvue camera

    Caller->>Sup: RunContinuousObserved
    Note over Caller,Sup: serve, hd quality: RunSubStream also<br/>serves /#lt;name#gt;_sd, SD video only,<br/>unless NETVUE_SUB_STREAM=0.<br/>sd quality: one SD session<br/>also serves /#lt;name#gt;_sd.<br/>test: RunSession, no Supervisor.
    loop until canceled or a fatal error
        Sup->>Ses: runSessionWithCachedCamera
        Ses->>Ses: validateSessionDuration,<br/>validateSessionAddresses
        Note over Ses,Cam: connectCamera first logs in with<br/>the camera cached by the previous session.
        opt no cached camera, or its login<br/>refused or failed on the network
            %% Resent because Wi-Fi links can drop the request or its response.
            Ses->>Cam: discover: UDP 36868, Q=8 V=2 P=[]<br/>every 500 ms, for 2 s at most
            Cam-->>Ses: A=8 V=2 P=[serial, firmware,<br/>host, port, key, capabilities]
            Ses->>Ses: parseDiscovery
            Note over Ses: sender and host are the target,<br/>valid port, key not empty.<br/>C not 0: ErrProtocol.
            Ses-)Caller: onDiscovery(DiscoveryResult)
        end
        Ses->>Cam: TCP connect to the discovered<br/>host and port, 2 s
        Ses->>Cam: authenticate: Q=1 V=1<br/>P=[key, nonce, localUser, host, port]
        Cam-->>Ses: A=1 V=1 or 2, C, within 4 s
        break C missing, or not 0 after a discovery
            Ses-->>Sup: ErrAuthenticationRejected<br/>or ErrProtocol
        end
        Ses->>Cam: LIVE: Q=3 V=2<br/>P=[1, channels, [now, now + 1 year]]
        Note over Ses,Cam: video [1, quality], and audio [2, 0]<br/>if discovery announces audio, except<br/>in the RunSubStream session.<br/>Quality: 1 HD or 3 SD, 0 AUTO in run, test.
        Ses->>Ses: receive the LIVE stream<br/>(next diagrams)
        Ses->>Ses: detach, conn.Close. The supervisor's<br/>publisher stays published, except after<br/>a session without an image: path closed
        Ses-->>Sup: session error
        alt retryableSessionError
            Note over Sup: network, discovery timeout, A=11,<br/>stream interrupted: no video 15 s<br/>after start, none for 30 s, frozen<br/>timestamp, LIVE re-selection refused
            Sup-)Caller: observe: error
            Sup->>Sup: waitForRetry: 2, 4, 8, 16, 30 s
            Note over Sup: minus up to 25 %. Back to 2 s<br/>after a session with 30 s of video.
        else fatal error
            Note over Sup: login refused, ErrProtocol (LIVE<br/>refused, media before the LIVE<br/>answer), ErrMediaFrame, ErrVideoFatal,<br/>*url.Error (invalid RTSP URL)
            Sup-->>Caller: error
        end
    end
    Note over Caller,Sup: serve: a fatal main session marks the camera<br/>failed and restarts both sessions after 1 min.<br/>The _sd session is retried alone after 1 min.<br/>run and test exit.
```

## LIVE reception: commands and audio

`receiveLiveObserved` reads the camera's packets in one loop. This diagram
covers the commands and the audio frames, the next one the video frames;
readers and the microphone run at the same time
([below](#rtsp-readers-and-microphone)).

```mermaid
sequenceDiagram
    autonumber
    participant Cam as Netvue camera
    participant Ses as Camera session
    participant Talk as Microphone<br/>backchannel
    participant Pub as videoPublisher
    participant Srv as RTSP server

    loop each packet of receiveLiveObserved
        Cam-->>Ses: command (type 200)<br/>or audio media (type 201)
        alt A=3 V=1 or 2, C=0
            Ses->>Ses: parseAudioParameters
            opt audio selected, first time
                Ses->>Cam: audio direction: Q=5 V=1 P=[1]
                Ses->>Pub: ExpectAudio
            end
        else A=3, C not 0, first refusal with audio
            Ses->>Cam: LIVE again, video only
        else A=3, C not 0, otherwise
            Note over Ses: ErrProtocol, fatal.<br/>After a re-selection:<br/>ErrStreamInterrupted.
        else A=5, C not 0
            Ses->>Talk: detach: talkback off<br/>until the session ends
        else audio frame, audio selected
            Ses->>Pub: PushAudio(audioFrame,<br/>audioParameters)
            alt same audio format
                Pub->>Srv: WritePacketRTP, AAC or L16
            else new audio format
                Pub->>Srv: unpublish if published,<br/>republish at the next IDR
            else invalid audio
                Pub-->>Ses: ErrAudioFrame
                Ses->>Ses: disableAudio, video goes on
            end
        end
    end
```

## LIVE reception: video

```mermaid
sequenceDiagram
    autonumber
    participant Cam as Netvue camera
    participant Ses as Camera session
    participant Talk as Microphone<br/>backchannel
    participant Pub as videoPublisher
    participant Srv as RTSP server

    loop each video frame (media type 201)
        Cam-->>Ses: video frame
        Ses->>Pub: Push(accessUnit, timestamp)
        Pub->>Pub: Annex B, inspectH264AccessUnit
        %% Publishing before the audio format is known would force
        %% a republication, which drops go2rtc and Frigate.
        opt first IDR
            Note over Pub,Srv: needs SPS and PPS. Waits up to 1 s<br/>for the first audio frame if expected.<br/>Backchannel only in serve, with audio.
            Pub->>Srv: publish: H.264, audio if any,<br/>Opus backchannel
        end
        opt new SPS or PPS
            Pub->>Srv: ReloadDesc at the next IDR
        end
        Pub->>Srv: WritePacketRTP, H.264
        %% After congestion the camera sends only IDRs
        %% until it receives a new LIVE request.
        opt keyframes only
            Ses->>Cam: 3 IDRs over 2 s:<br/>same LIVE again, at most twice
        end
        Note over Ses: observe(SessionEvent) to the<br/>Supervisor, at most once a second
        %% Talkback needs the audio channel selected by this session.
        opt talkback ready
            Ses->>Talk: attachIfAbsent(sessionWriter,<br/>audioParameters)
        end
    end
```

## RTSP readers and microphone

The readers and the microphone of the main stream, in parallel with the LIVE
reception.

```mermaid
sequenceDiagram
    autonumber
    participant Rdr as RTSP readers<br/>go2rtc, Frigate
    participant Srv as RTSP server
    participant Talk as Microphone<br/>backchannel
    participant Cam as Netvue camera

    par RTSP readers
        Rdr->>Srv: RTSP over TCP, :8554<br/>/#lt;name#gt; or /#lt;name#gt;_sd:<br/>DESCRIBE, SETUP, PLAY
        %% The 404 is delayed to slow down readers that retry at once,
        %% such as a failed Frigate FFmpeg.
        alt unpublished
            Srv-->>Rdr: 404 after 3 s
        else published
            Srv-->>Rdr: 200, then RTP
        end
        Note over Rdr,Srv: off the loopback, readers need<br/>credentials when an API token is set
    and Microphone, serve main stream
        Rdr->>Srv: Opus over the ONVIF backchannel
        Srv-)Talk: deliver(session, packet)
        %% Identical frames count as silence: a muted browser
        %% microphone keeps sending the same frame.
        Talk->>Cam: Open after 10 distinct frames:<br/>talkback direction Q=5 V=1 P=[3]
        loop each AAC-LC frame from FFmpeg
            Talk->>Cam: WriteADTS: media type 201
        end
        Talk->>Cam: Close after 1 s of silence or 60 s (default):<br/>audio direction Q=5 V=1 P=[1]
        Note over Talk,Cam: written on the session connection<br/>(sessionWriter), never a second one
    end
```

## Where in the code

| Participant | Files |
|---|---|
| Supervisor | `internal/netvue/supervisor.go` |
| Camera session | `internal/netvue/session.go`, `live_receiver.go`, `discovery.go`, `authentication.go` |
| Microphone backchannel | `internal/manager/backchannel.go`, `opus_aac.go`, `internal/netvue/live_talkback.go` |
| videoPublisher | `internal/netvue/video.go`, `audio.go` |
| RTSP server | `internal/netvue/rtsp_server.go` |
| Manager | `internal/manager/manager.go` |
