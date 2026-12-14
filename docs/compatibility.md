# Compatibilité : lecteurs, domotique et enregistreurs

Ticket [#18](https://github.com/mtx26/netvue-bridge/issues/18). Le pont sert
chaque caméra comme une caméra IP RTSP standard.

| Flux | Contenu |
|---|---|
| `rtsp://<hôte>:8554/<nom>` | H.264 1080p, AAC, backchannel ONVIF Opus pour le micro |
| `…/<nom>_sd` | H.264 360p, sans son |

Le transport est RTSP sur **TCP** seulement. Depuis une autre machine, il
faut `--rtsp-listen` et des identifiants ([installation](./installation.md)).

Preuves :

- **réel** : essai sur caméra réelle, avec la date et le rapport ;
- **CI** : test d'intégration automatique, sans `SKIP` en CI ;
- **synthétique** : essai local avec le simulateur ;
- **doc tierce** : documentation du logiciel, sans essai ;
- **non testé**.

| Logiciel (version) | Fonction | Chemin | Résultat | Preuve |
|---|---|---|---|---|
| Home Assistant 2026.11 (go2rtc intégré) | Direct, son | `stream_source` de Netvue Bridge | Fonctionne | Réel, 08/12 ([phase 73](../findings/phase73-nouvelle-architecture.md)) |
| Home Assistant 2026.11 Labs, HTTPS | Micro (backchannel) | Lecteur natif → go2rtc → backchannel RTSP | Fonctionne sur le LAN et en 4G par le TURN du pont (retiré en 0.24.0, relais de HA à revalider) | Réel, 09/12 ([phase 73](../findings/phase73-nouvelle-architecture.md)) |
| Home Assistant (go2rtc), pont sur une autre machine | Direct, micro | `rtsp://netvue:…@hôte:8554/…` | Authentification testée avec le client gortsplib seulement | Synthétique (#13) ; micro non testé |
| Frigate 0.18.4 | Détection | `…_sd` | Fonctionne en production | Réel depuis le 08/12 ; validation prolongée en cours |
| Frigate 0.18.4 | Enregistrement, relecture | Flux principal | Fonctionne en production | Réel depuis le 08/12 ; validation prolongée en cours |
| Frigate 0.18.4 (go2rtc 1.9.14) | Direct WebRTC et micro | Page Caméras de Frigate, candidat `stun:8555` | Fonctionne en 4G, démarrage en environ 0,5 s, chemin direct | Réel, 14/12 (#53) |
| Frigate 0.18.4, autre machine | Détection, enregistrement, export, relecture, micro, reconnexion | `rtsp://netvue:…@hôte:8554/…` | Fonctionne | Isolé, réseau Docker interne, simulateur, 14/12 ([phase 77](../findings/phase77-feuille-de-route-32.md)) |
| FFmpeg 8.1.3 (image HA 2026.12.2) | Lecture HD et SD, Digest/Basic | `--rtsp-listen`, autre conteneur | H.264 + AAC (HD), H.264 (SD), 401 sans identifiants, deux lecteurs simultanés | Synthétique, réseau Docker interne (#14) |
| FFmpeg (image HA de la CI) | Lecture, backchannel, audio | Boucle locale | Fonctionne | CI (`integration`) |
| VLC (live555) | Lecture | RTSP/TCP | — | Non testé |
| OBS Studio | Source média | RTSP/TCP | — | Non testé |
| NAS (Synology, QNAP…) | Enregistrement | RTSP/TCP avec identifiants | — | Non testé |
| Chromium (Playwright 1.49) | Interface web : compte, caméras, direct | `http://<pont>:8765/` | Parcours complet ; réponse MP4 fragmenté reçue, image non décodée (Chromium libre sans H.264) | Synthétique, réseau Docker interne (#23) |
| Chrome, Edge, Firefox | Direct de l'interface web | MP4 fragmenté continu | Attendu | Non testé |
| Safari, iOS | Direct de l'interface web | MP4 fragmenté continu, sans `Range` | Probablement refusé | Non testé |
| Home Assistant OS (Supervisor) | Application du pont | Construction locale, réseau de l'hôte | Pont sous son propre utilisateur, caméra gardée au redémarrage | Supervisor simulé (`scripts/ha-app-check.sh`, #17) ; vrai HA OS non testé |
| Blueprints BP1 et BP2 ([`mtx26/ha-blueprints`](https://github.com/mtx26/ha-blueprints)) | Faux positifs et alertes Frigate sur les téléphones (Netvue Bridge n'en envoie plus depuis 0.23.0) | MQTT et API de Frigate | Toute caméra de Frigate, sans lien avec Netvue Bridge | Tests du dépôt `ha-blueprints` ; non essayé ici |
| Clients qui exigent ONVIF | Profils ONVIF | Sortie `onvif` d'un go2rtc qui lit le pont | Possible, sans micro ni découverte automatique (voir plus bas) | Doc tierce |

## Reproduire un essai

`scripts/remote-rtsp-check.sh` rejoue l'essai FFmpeg ci-dessus. Pour un autre
logiciel :

1. Lancer le pont, avec `--rtsp-listen 0.0.0.0:8554` et un jeton pour un
   client distant.
2. Lire le flux en TCP. Exemple avec FFmpeg :

   ```bash
   ffprobe -rtsp_transport tcp -show_entries stream=codec_name,width,height -of csv=p=0 \
     "rtsp://netvue:<mot de passe>@<hôte>:8554/<nom>"
   ```

3. Noter le logiciel, sa version, la fonction essayée et le résultat :
   - **première image** : le flux s'ouvre ;
   - **lecture stable** : plusieurs minutes sans coupure.

Seuls le RTSP direct et le backchannel sont couverts. Le pont ne sert ni HLS
ni JPEG, et son MP4 fragmenté ne sert qu'à son interface web : ces sorties
viennent du go2rtc de HA ou de Frigate, et leurs défauts relèvent de ces
logiciels.

## ONVIF ([#20](https://github.com/mtx26/netvue-bridge/issues/20))

**Décision : pas de serveur ONVIF dans le pont.** Un logiciel qui n'accepte
qu'une caméra ONVIF passe par go2rtc. Sa
[sortie `onvif`](https://github.com/AlexxIT/go2rtc/blob/master/internal/onvif/README.md)
publie un profil par flux, avec les identifiants de son module RTSP. Il peut
s'agir du go2rtc de Frigate ou d'une instance dédiée, qui lit
`rtsp://…:8554/<nom>`.

La documentation de go2rtc n'en annonce pas plus :

- aucune découverte WS-Discovery : l'adresse se saisit à la main ;
- aucune voie retour audio, donc pas de micro par ONVIF ;
- ni PTZ ni événements ;
- RTSP sur TCP seulement.

Clients cités par go2rtc : ONVIF Device Manager, l'intégration ONVIF de HA,
Happytime, Onvier.

À rouvrir seulement si un logiciel de la matrice reste bloqué après un essai
réel par go2rtc.
