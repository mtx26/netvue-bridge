# Enregistreurs et autres logiciels

Réglages éprouvés en conteneur pour lire le pont avec un enregistreur, un
relais ou un lecteur, hors Home Assistant et Frigate. Niveau de preuve de
chaque fonction : [matrice de compatibilité](./compatibility.md). Essais
isolés (simulateur, réseau Docker interne), pas sur caméra réelle :
[rapport de phase 78](../findings/phase78-audit-connexions.md).

## Commun à tous

Pour une caméra dont le flux s'appelle `front`, le pont lancé avec
`--rtsp-listen 0.0.0.0:8554` et un jeton
([réseau et sécurité](./reseau-et-securite.md#lecteurs-et-enregistreurs-sur-une-autre-machine)) :

| Flux | URL |
|---|---|
| HD, son | `rtsp://netvue-view:<mot de passe>@<pont>:8554/front` |
| HD, son, micro | `rtsp://netvue:<mot de passe>@<pont>:8554/front` |
| SD, sans son | `rtsp://netvue-view:<mot de passe>@<pont>:8554/front_sd` |

- **TCP obligatoire.** Le pont répond `461 Unsupported Transport` en UDP.
  FFmpeg et VLC repassent seuls en TCP ; un logiciel qui impose l'UDP passe
  par [MediaMTX](#mediamtx).
- **Micro en Opus seulement**, sur le flux HD seulement. Shinobi, Kerberos
  et probablement Blue Iris n'envoient que du G.711 : pas de micro chez eux.
- **Deux utilisateurs.** `netvue-view` lit sans jamais pouvoir parler par
  la caméra ; `netvue` ouvre aussi le micro. Chacun a son mot de passe
  ([réseau et sécurité](./reseau-et-securite.md#lecteurs-et-enregistreurs-sur-une-autre-machine)).
  Les essais ci-dessous ont été faits avec `netvue` ; `netvue-view` est
  essayé avec FFmpeg et go2rtc 1.10.0 (`scripts/remote-rtsp-check.sh`) :
  le préférer partout où le micro n'est pas utilisé.
- **Reprise.** Le pont republie le flux environ 3 s après une coupure
  isolée, mais jusqu'à 30 s quand les coupures se suivent à moins de 5 min.
  Le logiciel doit ensuite se reconnecter de lui-même.

## Agent DVR

Essayé en 7.0 et 8.4.2, ajout par l'API (URL encodées). `mainstream` sert
à l'enregistrement, `substream` au live :

```bash
curl "http://<agent>/command/addCamera?name=Entree&raw=1\
&mainstream=rtsp://<pont>:8554/front&substream=rtsp://<pont>:8554/front_sd\
&username=netvue&password=<mot de passe>"
```

- Enregistrement, relecture et reprise (9 s) fonctionnent ; TCP choisi seul.
- **Micro (8.4.2)** : le live doit être sur `/front`, donc
  `substream=rtsp://<pont>:8554/front`, puis *Edit camera → Talk*, modèle
  **go2rtc**. Avec `substream` sur `/front_sd`, Agent répond « SDP contains
  no audio tracks ». Le modèle « ONVIF » échoue faute de service ONVIF.
- **Son en 8.x** : un ajout par l'API ne crée pas de micro associé
  (`micpair`), donc l'enregistrement n'a pas de piste audio. L'ajout par
  l'interface n'a pas été essayé. En 7.0, le son est enregistré.
- Modifier une caméra par `addCamera` remet à vide les paramètres omis,
  `substream` compris.

## ZoneMinder

Essayé en 1.38.6. Moniteur de type **Ffmpeg**, méthode **RTP/RTSP**,
utilisateur `netvue` et mot de passe :

- **Stockage** : `Video Writer` = *Camera Passthrough* et `Record Audio`
  coché. Sans eux, pas de MP4 ni de son.
- Par l'API : `POST /zm/api/monitors.json` avec `Monitor[Type]=Ffmpeg`,
  `Monitor[Method]=rtpRtsp`, `Monitor[User]`, `Monitor[Pass]`,
  `Monitor[VideoWriter]=2`, `Monitor[RecordAudio]=1` ; la validation exige
  aussi un `Monitor[Device]` (`/dev/video0`).
- Reprise en 20 s au plus. ZoneMinder n'a pas de micro.

## Shinobi

Essayé sur l'image `dev` (décembre 2026). Moniteur RTSP, transport **TCP**,
enregistrement en copie : segments MP4 d'une minute, son compris sur la HD.

- **Reprise lente** : Shinobi réessaie à 5 s, puis toutes les **10 min** dès
  le troisième échec. Après une longue coupure, relancer le moniteur au lieu
  d'attendre (conseil, non essayé).
- Pas de micro : sa voie retour, sur une branche non publiée, n'accepte que
  le G.711.

## motionEye

Essayé en `edge` (motion 4.7.1), par l'API : `POST /config/add/` avec
`"proto": "netcam"`, `"scheme": "rtsp"`, l'hôte, le port 8554, le chemin
`/front`, l'utilisateur `netvue` et le transport TCP ; mode d'enregistrement
continu avec *passthrough* pour ne pas réencoder. Dans l'interface,
l'équivalent est une caméra réseau RTSP (non essayé).

- **Pas de son** : motion n'enregistre que la vidéo, même si le flux a de
  l'AAC. Pas de micro.
- Reprise en 46 s.

## Scrypted

Essayé avec le serveur 0.150. Plugin **RTSP Camera** : deux URL (HD puis
SD), utilisateur `netvue` et mot de passe.

- **Rebroadcast** ne met en pré-tampon que le premier flux : activer aussi le
  SD si un usage le lit.
- Installer le plugin **Snapshot** : le plugin RTSP seul refuse les
  captures.
- Reprise : Rebroadcast relance la session 5 s après la coupure.
- **Pas de micro** : le plugin RTSP n'a pas d'interphone, et le plugin ONVIF
  refuse le pont (il n'a pas de service ONVIF). Voir
  [ONVIF](./compatibility.md#onvif-20).
- HomeKit par Scrypted demande Docker en réseau `host` (documentation de
  Scrypted).

## go2rtc

Essayé en 1.10.0, la version de Home Assistant 2026.12, avec un flux par
ligne :

```yaml
streams:
  front: rtsp://netvue:<mot de passe>@<pont>:8554/front
  front_sd: rtsp://netvue:<mot de passe>@<pont>:8554/front_sd
  front_opus: ffmpeg:front#audio=opus     # son en WebRTC : l'AAC n'y existe pas
  front_mjpeg: ffmpeg:front#video=mjpeg   # MJPEG, au prix d'un transcodage
```

Pour un flux unique avec direct, son WebRTC et micro, l'intégration écrit
dans le go2rtc 1.9.14 de Frigate trois sources (validé en réel) :
`rtsp://…/front#backchannel=0`, `rtsp://…/front` et
`ffmpeg:front#audio=opus` ; ce go2rtc n'ajoute pas la voie retour à une
connexion déjà ouverte.

- Sorties mesurées : RTSP (`rtsp://<go2rtc>:8554/front`, TCP seulement),
  `api/frame.jpeg?src=front`, `api/stream.m3u8?src=front`,
  `api/stream.mp4?src=front`,
  `api/stream.mjpeg?src=front_mjpeg`, WebRTC.
- **Micro** : pousser le son dans un flux déjà lu passe, comme le fait HA :
  `POST /api/streams?dst=front&src=ffmpeg:/chemin/son.wav#input=file#audio=opus`.
  Réoffrir le backchannel à un autre client RTSP (`?backchannel=1`) a
  échoué, et une fois provoqué une boucle de reconnexion.
- Reprise : les lecteurs restent connectés et les images reviennent quand le
  pont republie.
- La sortie `onvif` sert un profil par flux, sans micro ni découverte. Elle
  est ouverte tant que go2rtc n'a pas d'identifiants `api` et `rtsp`
  (d'après son code ; protection non essayée).

## MediaMTX

Essayé en 1.22.1. C'est le seul relais essayé qui sert l'UDP, et il enregistre
et relit :

```yaml
playback: yes
paths:
  front:
    source: rtsp://netvue:<mot de passe>@<pont>:8554/front
    record: yes
  front_sd:
    source: rtsp://netvue:<mot de passe>@<pont>:8554/front_sd
    alwaysAvailable: yes
```

- Sorties mesurées : RTSP en TCP et UDP, HLS
  (`http://<mediamtx>:8888/front/index.m3u8`), relecture (`/list`, `/get`).
- **Audio à 8 kHz** : `alwaysAvailable` est refusé sur la HD
  (`sampleRate must be >= 22050 for MPEG4Audio`), car la caméra envoie de
  l'AAC à 8 kHz. Le garder sur `_sd`, qui n'a pas de son.
- Pas de micro : MediaMTX ne relaie pas le backchannel.
- Reprise : les lecteurs sont déconnectés à la coupure ; la source revient
  environ 5 s après le pont. Le message `RTP packets are too big` est bénin.

## VLC

Essayé en 3.0.21 avec live555 :

```bash
vlc --rtsp-tcp "rtsp://netvue:<mot de passe>@<pont>:8554/front"
```

- Sans `--rtsp-tcp`, VLC repasse seul en TCP après le 461.
- Le VLC de Debian 13 n'a pas le module live555 et ne lit pas le RTSP.
- Pas de micro. Après une coupure, l'image reste figée : relancer la
  lecture.

## Voir aussi

- [Home Assistant](./home-assistant.md) et [Frigate](./frigate.md), les deux
  chemins principaux
- [Dépannage](./depannage.md) : connexions refusées (401, 421)
- [English version](./en/recorders.md)
