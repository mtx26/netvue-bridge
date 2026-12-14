# Phase 78 — Audit des connexions

## Objectif

Savoir, fonction par fonction, quels logiciels lisent, enregistrent ou font
parler une caméra Netvue à travers le pont, avec un niveau de preuve par
case ([#18](https://github.com/mtx26/netvue-bridge/issues/18)) ; trancher
ONVIF ([#20](https://github.com/mtx26/netvue-bridge/issues/20)) ; publier
des réglages éprouvés ([#29](https://github.com/mtx26/netvue-bridge/issues/29)).
Contrainte : le pont reste générique, sans connecteur propre à un logiciel
sans besoin démontré qu'un standard ne couvre pas.

## Méthode

Cinq lots en parallèle, le 14/12, sur `origin/main` 7620521 (0.24.1,
révision 3), sans production ni caméra réelle :

- `netvue-bridge` et `netvue-sim` compilés depuis cette révision, posés sur
  l'image publiée pour son FFmpeg ;
- réseau Docker `--internal` par lot, trois conteneurs au plus, chacun
  limité à `--cpus 2 --memory 1g` : simulateur `netvue-sim -audio`, pont
  `serve --listen 0.0.0.0:8765 --rtsp-listen 0.0.0.0:8554` avec
  `NETVUE_API_TOKEN_FILE`, puis le logiciel essayé ;
- lecteurs distants authentifiés par `netvue` et le mot de passe dérivé du
  jeton ; micro vérifié par le compteur `talk_frames` du simulateur
  (`GET :5556/status`) ; coupures par `POST :5556/fail-next` ou
  `docker stop`/`start` du pont ;
- simulateur en 64×64 à 10 i/s et AAC 8 kHz, plus, pour le lot `rtsp`, une
  variante hors dépôt qui rejoue un H.264 1080p à 1,5 Mbit/s ;
- logiciels sans image libre (NAS, HomeKit, Google, Alexa) : documentation
  officielle seulement. Tout a été supprimé à la fin de chaque lot.

Les niveaux (`réel`, `isolé`, `auto`, `doc`, `partiel`, `incompatible`,
`non testé`) et la matrice sont dans
[compatibility.md](../docs/compatibility.md) ; les réglages dans
[enregistreurs.md](../docs/enregistreurs.md).

## Lot rtsp

Pont, FFmpeg 7.1.6, VLC 3.0.21 (Alpine, live555), go2rtc 1.10.0, MediaMTX
1.22.1.

- **Pont** : HD H.264 1080p + AAC, SD H.264 ; 5 min sans erreur sur chaque
  flux. 401 sans identifiants ou avec un mauvais mot de passe ; Basic et
  Digest MD5 ; le mot de passe RTSP n'ouvre pas l'API. UDP :
  `461 Unsupported Transport`, FFmpeg et VLC repassent seuls en TCP.
- **Charge** (1080p rejoué, HD et SD actifs) : 0,4 % d'un cœur et 8,8 Mio à
  vide, environ 0,4 % par lecteur, 2,3 % à 5 lecteurs ; RSS stable sur
  5 min.
- **Reprise** : flux republié 3 s après une première coupure ; **27 à 29 s**
  quand la session précédente a duré moins de 5 min (défaut D1 ci-dessous).
  Après `docker restart`, HD lisible en 5 s, SD en 8 s.
- **FFmpeg** et **VLC** : lecture, son, authentification ; ni micro ni
  reconnexion (VLC garde une image figée). VLC enregistre par `--sout`
  (15 s : 140 images H.264, 115 trames AAC). Le VLC de Debian 13 n'a pas
  live555.
- **go2rtc** : RTSP, `frame.jpeg`, HLS (avertissements « non-existing PPS »
  au début de chaque lecture), MP4 ; après une coupure, ses lecteurs restent
  connectés et les images reviennent avec le pont ; MJPEG seulement avec
  `ffmpeg:front#video=mjpeg` ; WebRTC sans son tant que l'AAC n'est pas
  transcodé (`#audio=opus`) ; micro poussé par
  `POST /api/streams?dst=front&src=ffmpeg:…#audio=opus` : `talk_frames`
  0 → 31 pour 4 s.
- **MediaMTX** : relais TCP et UDP, HLS, enregistrement et relecture
  (`/list`, `/get`) ; pas de backchannel ; `alwaysAvailable` refusé sur la
  HD (`sampleRate must be >= 22050 for MPEG4Audio`, AAC à 8 kHz), accepté
  sur `_sd`.
- **OBS** : non essayé (pas d'écran).

## Lot nvr

Agent DVR 7.0.0.0 et 8.4.2.0, ZoneMinder 1.38.6 (+ MariaDB 11), Shinobi
(`dev`, commit 2e794b1c), motionEye `edge` (motion 4.7.1).

| Logiciel | Ajout | Son enregistré | Relecture | Reprise après 30 s de pont arrêté | Micro |
|---|---|---|---|---|---|
| Agent DVR | API `addCamera` | 7.0 oui ; 8.4.2 non (pas de `micpair` par l'API) | `streamFile.cgi` | 9 s | 8.4.2, modèle « go2rtc », live sur `/front` : `talk_frames` 0 → 10 ; sur `_sd` ou modèle ONVIF : échec |
| ZoneMinder | API `monitors.json` | Oui avec `VideoWriter=2` et `RecordAudio=1` | `nph-zms` (JPEG) | 20 s au plus | Absent de ZM |
| Shinobi | API `configureMonitor` | Oui | MP4 par l'API | **≈ 9 min 50** (10 min après 3 échecs) | G.711 seulement, branche non publiée |
| motionEye | API `config/add` | Non (motion) | `movie/…/playback` | 46 s | Absent |

Lectures HD et SD simultanées pendant chaque essai ; pont vers 0,7 % et
8 Mio. Synology, QNAP, Blue Iris, Viseron, Kerberos, Moonfire, Nx Witness et
Milestone : documentation seulement (liens dans la matrice). Aucun défaut du
pont reproduit.

## Lot écosystèmes

Scrypted 0.150.0, go2rtc 1.10.0 (celui de HA 2026.12.2), Homebridge 2.5.1
avec homebridge-camera-ffmpeg 3.1.4.

- **Scrypted**, plugins RTSP, Rebroadcast et Snapshot : HD, SD, AAC,
  capture et reprise (5 s) ; deux caméras en pré-tampon et un FFmpeg en
  parallèle. Pas d'interphone dans le plugin RTSP ; le plugin ONVIF refuse
  le pont (`Wrong ONVIF SOAP response`).
- **Scrypted par l'ONVIF de go2rtc** : vidéo, son, capture ; micro en échec
  (`ONVIF audio backchannel not found`).
- **Façade ONVIF jetable** (`GetProfiles`, `GetStreamUri` réécrit vers le
  pont, hors dépôt) : Scrypted négocie `OPUS/48000/2`, `talk_frames`
  0 → 39. Le backchannel du pont convient tel quel ; seule l'URL manque.
- **go2rtc, sortie ONVIF** : `GetDeviceInformation`, `GetProfiles`,
  `GetStreamUri`, `GetSnapshotUri` (profil de `_sd` annoncé en 1920×1080) ;
  `GetAudioOutputs` non pris en charge ;
  ouverte sans identifiants par défaut ; pas de WS-Discovery.
- **go2rtc `?backchannel=1` relayé vers le pont** : échec (`wrong response
  on SETUP`) ; une fois sur trois, **boucle de reconnexion** (environ 860
  connexions/s, 86 % de CPU pour le pont, jusqu'au redémarrage de go2rtc).
  Cause probable côté go2rtc (SETUP après PLAY, Opus annoncé sur le type 0),
  non confirmée par une trace. Le chemin de HA (micro poussé dans un flux
  déjà lu) passe : `talk_frames` 0 → 39.
- **Homebridge** : accessoire publié, capture et transcodage HomeKit
  produits ; micro impossible : FFmpeg ne sait pas ouvrir un backchannel
  ONVIF et tente de publier (`ANNOUNCE failed: 501`). Affichage dans
  Maison non testé.
- HomeKit Bridge de HA, Scrypted HomeKit, Google, Alexa, Jeedom, openHAB,
  Node-RED, UniFi Protect : documentation seulement.

## Lot ha-frigate

Production lue en GET seulement (pont 0.24.0, Frigate 0.18.4) ; essai isolé
avec `frigate:stable` 0.18.4 sur une autre adresse que le pont.

- **Réel, production** : 3 caméras connectées, détection à 5 i/s, 16,5 ms
  par inférence, enregistrements continus, une caméra en « SD seulement »
  lue par Frigate ; direct WebRTC et micro en 4G par le go2rtc de Frigate
  avec `stun:8555` (≈ 0,5 s, [#53](https://github.com/mtx26/netvue-bridge/issues/53)).
- **Isolé, Frigate sur une autre machine** (`rtsp://netvue:…@<pont>`) :
  5 i/s, 13 segments contigus, export MP4 et relecture HLS H.264 + AAC,
  micro par go2rtc 1.9.14 (47 trames pour 6 s, sans nouvelle connexion
  caméra), reprise avec environ 6 s perdues à l'enregistrement. Pont 0,6 %
  et 9,7 Mio.
- **Auto** : miniatures HA sur `_sd`, serveurs ICE de HA donnés au go2rtc,
  diagnostics, liaison Frigate (`tests/ha/test_frigate.py`).
- Défauts relevés sur 0.24.1 et **traités par 0.25.0** (#15, PR #56) : URL
  écrite dans un Frigate distant, `stun:8555` absent de la stack, parcours
  Marketplace et documentation en retard. Reste : Frigate distant d'un pont
  lu par HA en boucle locale (`shortcut:` dans `frigate.py`), API
  authentifiée de Frigate (8971) non prise en charge.

## Lot architecture

- **Une session caméra par flux**, quel que soit le nombre de lecteurs :
  `login_count` reste à 2 par caméra avec 8 lecteurs RTSP et 2 directs web.
  Environ 0,05 % de CPU du pont par lecteur RTSP ; un direct web coûte un
  FFmpeg en copie (0,2 %, 4,5 Mo), 4 au plus. Aucun transcodage vidéo dans
  la chaîne ; seul l'audio est converti (Opus → AAC pendant la parole).
- **Droits** : un seul identifiant RTSP donne la lecture et le micro
  (`Require: www.onvif.org/ver20/backchannel` → `m=audio … sendonly opus`) ;
  la boucle locale est ouverte. Proposition : un utilisateur `netvue-view`
  en lecture seule.
- **Sécurité de l'interface** : PBKDF2 600 000 itérations, une
  vérification à la fois ; CSP avec `script-src 'unsafe-inline'`. Le journal
  des refus manquant est arrivé depuis (#57).
- **Connecteurs** : aucun besoin n'exige de code propre à un logiciel dans
  le pont ; les deux besoins transverses (lecture seule, backchannel ONVIF)
  relèvent de standards.

## Défauts du pont

| # | Défaut | Reproduction | Suite |
|---|---|---|---|
| D1 | Reprise en 27 à 29 s après une coupure, si la session précédente a duré moins de 5 min : `superviseObserved` ne remet l'attente à 2 s qu'après 5 min | Ajouter la caméra simulée, provoquer une coupure, laisser 60 à 120 s de flux, refaire `POST /fail-next` : `delay≈25–30s` dans les journaux | Issue proposée |
| D2 | Le mot de passe de lecture ouvre aussi le micro | `DESCRIBE` avec `netvue:<mdp>` et `Require: …backchannel` | Issue proposée (`netvue-view`) |
| D3 | Boucle de reconnexion go2rtc 1.10 ↔ pont, une fois sur trois | Voir le lot écosystèmes | Trace à faire ; défaut probable de go2rtc |

## Décisions

- **Pas de serveur ONVIF dans le pont pour l'instant** (#20). Sortie `onvif`
  de go2rtc pour les clients qui l'exigent, sans micro ni découverte. À
  rouvrir pour Nx Witness, Milestone, UniFi Protect ou le micro de Scrypted,
  sur une demande réelle, après un essai par go2rtc et une proposition à
  Scrypted ou go2rtc.
- **Pas de connecteur ni d'architecture de connecteurs** : RTSP/TCP et le
  backchannel ONVIF, avec go2rtc ou MediaMTX devant pour HLS, MJPEG, JPEG,
  WebRTC et UDP.
- **Pas de backchannel G.711** tant qu'aucun utilisateur ne le demande
  (Shinobi, Kerberos, Blue Iris).
- Matrice de `compatibility.md` refaite par famille et par fonction ; guide
  [enregistreurs.md](../docs/enregistreurs.md) et sa
  [version anglaise](../docs/en/recorders.md) ; schéma 01 étendu à toutes
  les connexions, schéma 03 complété par la liaison Frigate.

## Limites

- Aucun essai réel : NAS, HomeKit, HKSV, Google, Alexa, UniFi, OBS, Jeedom,
  openHAB et Node-RED restent `doc` ou `non testé`.
- Simulateur à bas débit : la charge 1080p n'est mesurée que sur une vidéo
  rejouée ; FFmpeg décode l'AAC simulé en stéréo alors que le SDP annonce du
  mono (cause non vérifiée).
- Interfaces web des NVR non pilotées (ajout dans Agent DVR 8.x, MP4 de
  ZoneMinder).
- La boucle go2rtc n'a été vue qu'une fois ; la façade ONVIF est un prototype
  jetable, pas une proposition de code.
- Les commandes et scripts des lots sont restés hors dépôt ; un script de
  rejeu par famille est proposé.
