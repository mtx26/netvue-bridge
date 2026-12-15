# Compatibilité : lecteurs, domotique et enregistreurs

Ticket [#18](https://github.com/mtx26/netvue-bridge/issues/18). Le pont sert
chaque caméra comme une caméra IP RTSP standard :

| Flux | Contenu |
|---|---|
| `rtsp://<hôte>:8554/<nom>` | H.264 (résolution de la caméra, 1080p), AAC à 8 kHz, backchannel ONVIF en Opus pour le micro |
| `…/<nom>_sd` | H.264 360p, sans son ni micro |

RTSP sur **TCP** seulement. Depuis une autre machine : `--rtsp-listen`, un
jeton et l'utilisateur `netvue` ([réseau et sécurité](./reseau-et-securite.md#lecteurs-et-enregistreurs-sur-une-autre-machine)).
Réglages éprouvés par logiciel : [Enregistreurs et autres logiciels](./enregistreurs.md).

## Niveaux de preuve

| Niveau | Sens |
|---|---|
| `réel` | Validé sur caméra réelle (rapport ou issue cité) |
| `isolé` | Essai en conteneur, réseau Docker interne, contre le simulateur (64×64 ou 1080p rejoué) |
| `auto` | Couvert par un test automatique du dépôt |
| `doc` | D'après la documentation du logiciel seulement |
| `partiel` | Une partie marche, l'autre non (voir « Limites ») |
| `incompatible` | Ne marche pas avec le pont, quelle qu'en soit la cause |
| `non testé` | Aucune preuve |
| — | Sans objet : le logiciel n'a pas cette fonction (un lecteur n'enregistre pas) |

Colonnes : **HD** et **SD** = flux `/<nom>` et `/<nom>_sd` ; **Micro** = voix
envoyée à la caméra ; **Reprise** = retour des images après une coupure de
la caméra ou du pont ; **Simultané** = lu en même temps que d'autres
lecteurs. Une case `isolé` ne prouve ni la compatibilité réelle ni la
stabilité prolongée. Lire le flux avec FFmpeg ne vaut pas compatibilité
pour le micro ni la relecture.

Renvois : [rm] roadmap (déploiement du 08/12, micro réel du 09/12), [77]
rapport de phase 77, [53] issue #53 ; [R],
[N], [E], [H] et [A] lots `rtsp`, `nvr`, `écosystèmes`, `ha-frigate` et
`architecture` du rapport de phase 78 (versions, commandes, mesures) ; les
autres renvois mènent à la documentation du logiciel.

## Pont seul et API

| Logiciel | HD | SD | Audio | Micro | Enregistrement | Relecture | Reprise | Simultané | Limites |
|---|---|---|---|---|---|---|---|---|---|
| Pont 0.25, serveur RTSP | réel [rm] | réel [rm] | réel [rm] | réel [rm] | — | — | isolé [R] | réel [rm] | Reprise en 3 s après une coupure isolée, 27 à 29 s quand les coupures se suivent à moins de 5 min [R] ; une session caméra par flux, quel que soit le nombre de lecteurs [A] |
| Interface web du pont (direct MP4, Chromium) | partiel [77] | partiel [77] | non testé | — | — | — | non testé | isolé [A] | MP4 reçu, image non décodée (Chromium sans H.264) ; Chrome et Safari non testés ; 4 directs au plus |

Accès et droits, sans colonne média :

- Identifiants hors boucle locale : 401 sans identifiants ou avec un mauvais
  mot de passe, Basic et Digest MD5 acceptés : `isolé` [R], `auto`
  (`TestRTSPServerAsksReadersOffTheLoopbackForCredentials`).
- Le mot de passe RTSP n'ouvre pas l'API (401) : `isolé` [R]. Celui de
  `netvue` ouvre **la lecture et le micro** (`/<nom>` seulement) : `isolé`
  [A]. Celui de `netvue-view` ne lit que : backchannel absent du SDP même
  demandé, paquets forcés ignorés : `auto`
  (`TestRTSPServerViewerCannotTalk`) ; FFmpeg et go2rtc 1.10.0 lisent :
  `isolé` (`scripts/remote-rtsp-check.sh`).
  Sur la boucle locale de l'hôte, tout est ouvert sans identifiants (choix
  documenté dans [bridge.md](./bridge.md)).
- Aucune publication RTSP possible : `auto` (`TestRTSPServerRejectsPublishers`).
- API : jeton exigé hors boucle locale : `isolé` [A] ; `Host` vérifié et
  CSRF : `auto` (`web_test.go`).
- Application HA OS : Supervisor simulé seulement, `partiel`
  ([installation](./installation.md#variante--home-assistant-os-application)).

## Lecteurs

| Logiciel | HD | SD | Audio | Micro | Enregistrement | Relecture | Reprise | Simultané | Limites |
|---|---|---|---|---|---|---|---|---|---|
| FFmpeg, ffprobe 7.1 et 8.1 | isolé [R] | isolé [R] | isolé [R] | incompatible [E] | non testé | — | incompatible [R] | isolé [R] | Repli seul en TCP après le 461 ; ne se reconnecte pas ; ne sait pas ouvrir le backchannel |
| VLC 3.0.21 (live555) | isolé [R] | isolé [R] | isolé [R] | incompatible [R] | isolé [R] | — | incompatible [R] | non testé | Image figée après une coupure ; le VLC de Debian 13 n'a pas live555 et ne lit pas le RTSP |
| OBS Studio | non testé | non testé | non testé | — | non testé | — | non testé | non testé | Source média par libavformat, comme FFmpeg (forum seulement) |

## Relais

| Logiciel | HD | SD | Audio | Micro | Enregistrement | Relecture | Reprise | Simultané | Limites |
|---|---|---|---|---|---|---|---|---|---|
| go2rtc 1.10.0 autonome | isolé [R] | isolé [R] | isolé [R] | partiel [E] | — | — | isolé [R] | isolé [E] | Micro poussé par son API : passe ; réoffert à un client RTSP (`?backchannel=1`) : au troisième client sur un flux resté lu, go2rtc configure deux fois le backchannel, le pont refuse (400) et go2rtc se reconnecte sans délai jusqu'à son redémarrage. Depuis 0.25.1, le pont retient 1 s chaque 400 : 1 reconnexion par seconde au lieu de 400 à 860 (`TestRTSPServerDelaysABadRequest`). Défaut de go2rtc, signalé en amont ([go2rtc#2860](https://github.com/AlexxIT/go2rtc/issues/2860), [#62](https://github.com/mtx26/netvue-bridge/issues/62)) ; son WebRTC et MJPEG à transcoder |
| MediaMTX 1.22.1 | isolé [R] | isolé [R] | isolé [R] | incompatible [R] | isolé [R] | isolé [R] | partiel [R] | isolé [R] | Pas de backchannel ; `alwaysAvailable` refusé sur la HD (AAC à 8 kHz) ; seul relais testé qui sert l'UDP |

## Home Assistant

| Logiciel | HD | SD | Audio | Micro | Enregistrement | Relecture | Reprise | Simultané | Limites |
|---|---|---|---|---|---|---|---|---|---|
| HA 2026.11, go2rtc intégré, même machine | réel [rm] | auto [H] | réel [rm] | réel [rm] | — | — | non testé | réel [rm] | Micro : lecteur natif (Labs, HTTPS) ; SD = miniatures, prises par le FFmpeg de HA. HA 2026.12 (go2rtc 1.10) : direct en production [H], micro en isolé seulement [E] |
| HA, pont sur une autre machine ([#13](https://github.com/mtx26/netvue-bridge/issues/13)) | auto [H] | auto [H] | non testé | partiel [H] | — | — | non testé | non testé | URL, jeton et sonde testés avec un faux pont ; entre conteneurs, seul le FFmpeg de l'image HA a lu le flux [77] ; micro prouvé par le go2rtc de Frigate, pas par celui de HA |
| Accès distant 4G, WebRTC, Cloudflare TURN dans HA | partiel [53] | — | non testé | partiel [53] | — | — | non testé | non testé | Direct réel en 0,5 s par le go2rtc de Frigate (`stun:8555`), relais jamais utilisé ; go2rtc de HA non revalidé depuis le retrait du TURN du pont |
| Advanced Camera Card (fork, #33) | non testé | non testé | non testé | non testé | — | auto [H] | non testé | non testé | Une vidéo par revue Frigate, testée dans le fork seulement |

## Frigate

| Logiciel | HD | SD | Audio | Micro | Enregistrement | Relecture | Reprise | Simultané | Limites |
|---|---|---|---|---|---|---|---|---|---|
| Frigate 0.18.4, même machine | réel [H] | réel [H] | réel [H] | réel [53] | réel [H] | partiel [H] | isolé [H] | réel [H] | Relecture : revues exploitées en réel, lecture vidéo seulement en isolé ; reprise mesurée avec Frigate sur une autre machine ; micro par la page Caméras (go2rtc 1.9.14) |
| Frigate 0.18.4, autre machine | isolé [H] | isolé [H] | isolé [H] | isolé [H] | isolé [H] | isolé [H] | isolé [H] | isolé [H] | Environ 6 s perdues à l'enregistrement pendant une coupure ; ajout par HA testé hors ligne seulement |

## NVR et NAS

| Logiciel | HD | SD | Audio | Micro | Enregistrement | Relecture | Reprise | Simultané | Limites |
|---|---|---|---|---|---|---|---|---|---|
| Agent DVR 7.0 et 8.4.2 | isolé [N] | isolé [N] | partiel [N] | isolé [N] | isolé [N] | isolé [N] | isolé [N] | isolé [N] | Son enregistré en 7.0, absent en 8.4.2 après un ajout par API ; micro (8.4.2) par le modèle « go2rtc » avec le live sur `/<nom>` |
| ZoneMinder 1.38.6 | isolé [N] | isolé [N] | isolé [N] | incompatible [N] | isolé [N] | isolé [N] | isolé [N] | isolé [N] | MP4 et son seulement avec `VideoWriter` en passthrough et `RecordAudio` ; pas de micro dans ZM |
| Shinobi (dev, 2026-12) | isolé [N] | isolé [N] | isolé [N] | incompatible [N] | isolé [N] | isolé [N] | partiel [N] | isolé [N] | Reprise jusqu'à 10 min après 3 échecs (Shinobi) ; micro G.711 seulement, branche non publiée |
| motionEye edge (motion 4.7.1) | isolé [N] | isolé [N] | incompatible [N] | incompatible [N] | isolé [N] | isolé [N] | isolé [N] | isolé [N] | motion n'enregistre pas le son |
| Synology Surveillance Station 9 | doc [syno] | doc [syno] | non testé | incompatible [N] | doc [syno] | non testé | non testé | non testé | « User Define » ; AAC absent des codecs listés ; micro par intégration constructeur seulement (doc) |
| QNAP QVR Pro, Elite | doc [qnap] | doc [qnap] | non testé | non testé | non testé | non testé | non testé | non testé | « Generic RTSP » ; l'audio pourrait dépendre d'ONVIF |
| Blue Iris 5 et 6 | doc [bi] | doc [bi] | doc [bi] | non testé | non testé | non testé | non testé | non testé | AAC parfois muet sans le décodeur « alternate AAC » (forum) ; micro probablement en PCMU seulement (forum) |
| Nx Witness | doc [N] | doc [N] | non testé | incompatible [N] | non testé | non testé | non testé | non testé | Micro par ONVIF seulement (doc) |
| Milestone XProtect | non testé | non testé | non testé | incompatible [ms] | non testé | non testé | non testé | non testé | Audio entrée et sortie par le driver ONVIF (doc) |
| UniFi Protect | incompatible [unifi] | incompatible [unifi] | non testé | non testé | non testé | non testé | non testé | non testé | Caméras tierces par ONVIF seulement (doc) ; par l'ONVIF de go2rtc : non testé |
| Viseron | doc [viseron] | doc [viseron] | doc [viseron] | — | doc [viseron] | non testé | non testé | non testé | Configuration YAML |
| Kerberos Agent | doc [kerberos] | doc [kerberos] | doc [kerberos] | incompatible [kerberos] | doc [kerberos] | non testé | non testé | non testé | Micro en PCMU seulement (doc) |
| Moonfire NVR | doc [moonfire] | doc [moonfire] | non testé | — | doc [moonfire] | non testé | non testé | non testé | Audio non documenté |

## Écosystèmes

| Logiciel | HD | SD | Audio | Micro | Enregistrement | Relecture | Reprise | Simultané | Limites |
|---|---|---|---|---|---|---|---|---|---|
| Scrypted 0.150 (plugins RTSP, Rebroadcast, Snapshot) | isolé [E] | isolé [E] | isolé [E] | incompatible [E] | non testé | non testé | isolé [E] | isolé [E] | Le plugin RTSP n'a pas d'interphone ; le plugin ONVIF refuse le pont ; micro prouvé seulement par une façade ONVIF jetable [E] |
| HomeKit par le HomeKit Bridge de HA | doc [hk] | — | doc [hk] | incompatible [hk] | doc [hk] | doc [hk] | non testé | non testé | Pas de micro (doc) ; HKSV en mode accessoire ; GOP du flux HD à mesurer (4 s au plus) |
| HomeKit et HKSV par Scrypted | doc [scry-hk] | — | doc [scry-hk] | incompatible [E] | doc [scry-hk] | doc [scry-hk] | non testé | non testé | HomePod ou Apple TV ; Docker en réseau `host` ; micro faute d'interphone |
| Homebridge 2.5.1, camera-ffmpeg 3.1.4 | partiel [E] | partiel [E] | partiel [E] | incompatible [E] | — | — | non testé | non testé | Accessoire publié, flux et capture produits ; affichage dans Maison non testé ; `returnAudioTarget` : 501 |
| Google Home, Nest Hub, Cast par HA | doc [google] | — | doc [google] | incompatible [google] | — | — | non testé | non testé | Pas de micro (doc) ; HA joignable de l'extérieur ; par Scrypted : compte Scrypted Cloud |
| Alexa, Echo Show par HA | doc [alexa] | — | non testé | incompatible [alexa] | — | — | non testé | non testé | Pas de micro (doc) ; HTTPS public sur 443, ou WebRTC par go2rtc ; par Scrypted : compte Scrypted Cloud |
| Jeedom (plugin `camera`) | doc [jeedom] | doc [jeedom] | non testé | incompatible [jeedom] | non testé | non testé | non testé | non testé | Pas de micro (doc) ; capture par FFmpeg |
| openHAB (`ipcamera`, `generic`) | doc [openhab] | doc [openhab] | non testé | incompatible [openhab] | non testé | non testé | non testé | non testé | Pas de micro (doc) ; HLS et capture par FFmpeg |
| Node-RED | doc [nodered] | doc [nodered] | non testé | incompatible [nodered] | non testé | non testé | non testé | non testé | Pas de micro (doc) ; pas de nœud natif : FFmpeg (exec) ou `node-red-mp4frag` |

## Protocoles

| Protocole | HD | SD | Audio | Micro | Enregistrement | Relecture | Reprise | Simultané | Limites |
|---|---|---|---|---|---|---|---|---|---|
| RTSP/UDP, pont direct | incompatible [R] | incompatible [R] | incompatible [R] | incompatible [R] | — | — | — | — | Réponse `461 Unsupported Transport` ; passer par MediaMTX |
| ONVIF, sortie de go2rtc 1.10 (sans WS-Discovery) | isolé [E] | partiel [E] | isolé [E] | incompatible [E] | — | — | non testé | non testé | Profils et URI de flux ; aucune découverte WS-Discovery (ni pont, ni go2rtc, ni MediaMTX) ; profil SD annoncé en 1920×1080 ; ni `AudioOutput` ni URL de backchannel ; ouverte sans identifiants par défaut |
| HLS (go2rtc, MediaMTX) | isolé [R] | non testé | isolé [R] | — | — | — | non testé | non testé | Avertissements « non-existing PPS » au début de chaque lecture par go2rtc |
| MJPEG (go2rtc) | partiel [R] | non testé | — | — | — | — | non testé | non testé | Seulement avec un transcodage `#video=mjpeg` |
| Captures JPEG (go2rtc, Scrypted, HA) | isolé [R] | auto [H] | — | — | — | — | non testé | non testé | Le pont n'en produit pas ; HA prend les miniatures sur `_sd` |
| WebRTC (go2rtc de HA ou de Frigate) | réel [rm] | — | réel [rm] | réel [rm] | — | — | non testé | non testé | L'AAC n'existe pas en WebRTC : go2rtc le transcode en Opus (`#audio=opus` en autonome) |

MQTT : le pont n'en publie pas. Les événements viennent de Frigate (réel,
[frigate.md](./frigate.md)).

## Choisir un chemin

| Besoin | Chemin conseillé |
|---|---|
| Direct, son et micro dans HA | Intégration Netvue Bridge, go2rtc de HA ([home-assistant.md](./home-assistant.md)) |
| Détection, enregistrement, relecture | Frigate, ajouté par l'intégration ([frigate.md](./frigate.md)) |
| Un autre enregistreur | RTSP/TCP avec identifiants ; micro seulement dans Agent DVR ([guide](./enregistreurs.md)) |
| Apple Maison, HomeKit, HKSV | HomeKit Bridge de HA, ou Scrypted (sans micro dans les deux cas aujourd'hui) |
| Google Home, Alexa | Par HA exposé à l'extérieur ; Scrypted exige son compte cloud |
| HLS, MJPEG, captures JPEG, WebRTC hors HA | go2rtc ou MediaMTX devant le pont |
| Lecteur qui impose RTSP/UDP | MediaMTX devant le pont |
| Logiciel qui exige ONVIF | Sortie `onvif` d'un go2rtc qui lit le pont (voir ci-dessous) |

## ONVIF ([#20](https://github.com/mtx26/netvue-bridge/issues/20))

**Décision : pas de serveur ONVIF dans le pont pour l'instant.** Aucun NVR
essayé n'en a besoin pour la vidéo, le son ou l'enregistrement, et le micro
d'Agent DVR passe sans lui [N].

L'alternative est la sortie `onvif` de go2rtc ([README](https://github.com/AlexxIT/go2rtc/blob/master/internal/onvif/README.md)),
sur une instance qui lit `rtsp://…:8554/<nom>`. Mesurée en isolé [E] :

- `GetProfiles`, `GetStreamUri` et `GetSnapshotUri` répondent : un profil par
  flux ;
- ni `GetAudioOutputs` ni URL de backchannel : pas de micro par ce chemin ;
- pas de WS-Discovery : l'adresse se saisit à la main ;
- ouverte sans identifiants tant que go2rtc n'en a pas pour son RTSP et son
  API ;
- profil de `_sd` annoncé en 1920×1080.

Cas qui justifieraient de rouvrir la question :

- **Nx Witness** et **Milestone XProtect** : micro, et son chez Milestone,
  par ONVIF seulement (doc) ;
- **UniFi Protect** : n'adopte une caméra tierce que par ONVIF (doc) ; la
  sortie de go2rtc n'a pas été essayée avec lui ;
- **micro de Scrypted**, et par lui ceux de HomeKit et d'Alexa : son
  interphone lit l'URL du backchannel dans les profils ONVIF. Une façade
  `GetProfiles`/`GetStreamUri` jetable qui renvoie l'URL du pont suffit
  (`talk_frames` 0 → 39) [E]. Une contribution à Scrypted (utiliser l'URL
  RTSP saisie) ou à go2rtc (URL avec backchannel) coûterait moins qu'un
  serveur ONVIF dans le pont.

Un serveur dans le pont se limiterait alors à `GetSystemDateAndTime`,
`GetCapabilities`, `GetDeviceInformation`, `GetProfiles` et `GetStreamUri`,
authentifiés, sans WS-Discovery. À rouvrir seulement sur une demande
d'utilisateur réelle et après un essai par go2rtc.

## Reproduire un essai

`scripts/remote-rtsp-check.sh` rejoue l'essai FFmpeg entre conteneurs, et
la lecture par go2rtc avec `netvue-view`. Pour
un autre logiciel, suivre le banc du [rapport de phase 78](../findings/phase78-audit-connexions.md#méthode) : réseau Docker
`--internal`, simulateur `netvue-sim -audio`, pont avec
`--rtsp-listen 0.0.0.0:8554` et un jeton, puis le logiciel. Le micro se
vérifie par le compteur `talk_frames` du simulateur (`GET :5556/status`).
Noter la version, la fonction, la commande et le résultat.

[rm]: ./roadmap.md
[77]: ../findings/phase77-feuille-de-route-32.md
[53]: https://github.com/mtx26/netvue-bridge/issues/53
[R]: ../findings/phase78-audit-connexions.md#lot-rtsp
[N]: ../findings/phase78-audit-connexions.md#lot-nvr
[E]: ../findings/phase78-audit-connexions.md#lot-écosystèmes
[H]: ../findings/phase78-audit-connexions.md#lot-ha-frigate
[A]: ../findings/phase78-audit-connexions.md#lot-architecture
[syno]: https://kb.synology.com/en-my/SurveillanceStation/help/SurveillanceStation/Tutorial/generic_camera_setup
[qnap]: https://www.qnap.com/en/how-to/faq/article/i-bought-a-new-camera-but-cannot-find-the-camera-model-in-qnap
[bi]: https://blueirissoftware.com/BlueIris.pdf
[ms]: https://doc.milestonesys.com/latest/en-US/onvifdriver/audio_in_out.htm
[unifi]: https://help.ui.com/hc/en-us/articles/26301104828439
[viseron]: https://viseron.netlify.app/components-explorer/components/ffmpeg
[kerberos]: https://github.com/kerberos-io/agent
[moonfire]: https://github.com/scottlamb/moonfire-nvr
[hk]: https://www.home-assistant.io/integrations/homekit/
[scry-hk]: https://docs.scrypted.app/homekit.html
[google]: https://www.home-assistant.io/integrations/google_assistant/
[alexa]: https://www.home-assistant.io/integrations/alexa.smart_home/
[jeedom]: https://github.com/jeedom/plugin-camera/blob/master/docs/fr_FR/index.md
[openhab]: https://github.com/openhab/openhab-addons/blob/main/bundles/org.openhab.binding.ipcamera/README.md
[nodered]: https://flows.nodered.org/node/@kevingodell/node-red-mp4frag
