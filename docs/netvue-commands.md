# Commandes matérielles et événements LAN Netvue

Ce document répond au ticket [#19](https://github.com/mtx26/netvue-bridge/issues/19).
Il fait l'inventaire, fonction par fonction, de ce que propose l'application
officielle. L'affichage de ces fonctions dans les interfaces relève de
[#30](https://github.com/mtx26/netvue-bridge/issues/30).

## Index des codes

Nom APK : seulement quand il a été relevé dans l'APK ; le détail et les
preuves sont dans les tableaux ci-dessous.

| Code | Nom APK | Fonction | Pont |
|---|---|---|---|
| `Q=1` | — | Connexion (login LAN) | Oui |
| `Q=2` | — | Liste des canaux | Non |
| `Q=3` | — | Sélection LIVE (tâche `1`) ou relecture (tâche `REPLAY`) | LIVE seulement |
| `Q=4` | `UpdateReplayTime` | Relecture SD | Non |
| `Q=5` | — | Direction audio (réception, talkback) | Oui |
| `Q=6` | `ListPluginInfo` | Lecture des plugins, `V=1` seulement | Non |
| `Q=7` | `SetPluginInfo` | Réglage des plugins (dont `audioOn`), `V=1` seulement | Non |
| `Q=8` | — | Découverte UDP | Oui |
| `Q=9` | — | Fin de configuration Wi-Fi, émis par la caméra en UDP/36869 ; jamais écouté par l'application (indice) | Non |
| `Q=12` | — | Requête `{key, action, value}` sans appelant (indice) | Non |
| `Q=10` | — | Téléchargement, tâche `DOWNLOAD` (indice) | Non |
| `Q=13` | `CloseChannel` | Fermeture | Non : le pont ferme la socket |
| `Q=14` | `FaceDetect` | Détection de visage (indice) | Non |
| `Q=15` | — | Heartbeat émis par la caméra | Reçu, sans réponse |
| `A=11` | `ENvCameraCMDError` | Erreur de la caméra, code dans `P[0]` | Oui : fin de session avant l'ACK LIVE |

## Niveaux de preuve

Les niveaux sont ceux de la [page protocole](./netvue-protocol.md) :

- **APK** : analyse de l'APK ;
- **Réel** : caméra réelle ;
- **Go** : choix de l'implémentation Go ;
- **Hypothèse** : interprétation vérifiée ni dans l'APK ni sur caméra ;
- **Cloud seulement** : l'APK ne passe que par le cloud.

Un **indice** est un nom de classe ou d'énumération trouvé dans l'APK, sans
échange observé.

Les noms de plugins et de commandes viennent du rapport de la
[phase 71](../findings/phase71-exploration-possibilites.md) ; leur format, de
l'APK 5.27.0 décompilée (jadx, 15/12, [#58](https://github.com/mtx26/netvue-bridge/issues/58)).

## Plugins `Q6`/`Q7` et transport des réglages

Format (APK, jamais observé en réel) :

- lecture : `{"Q":6,"V":1,"P":[[ids…],[types…]]}` ; réponse
  `{"A":6,"V":1,"C":0,"P":[[id, type, [params]], …]}` ;
- écriture : `{"Q":7,"V":1,"P":[[0, type, [params]], …]}` ; réponse `A=7`,
  `P=[]`, qu'aucun code de l'application ne lit ;
- `[params]` : `AUDIO` (1) `[on]`, `FLIP` (2) `[on]`, `LIGHT` (3) `[on]`,
  `SDCARD` (4) `[on]`, `WIFI` (5) `[ssid, 0, false, motdepasse, 100]`
  (mot de passe en clair), `TH` (6) `[t, h]`, `WIFILIST` (9), `SYNCTIME` (10)
  `[auto, ms]`, `TIMEZONE` (11) `[zone]`, `LOCK` (12) `[on]`, `VOLUME` (13)
  `[volume]`, `DYNAMIC_EXPOSURE` (14) `[w, h]`.

Après le login, l'application envoie un seul paquet : `Q7 [[0,1,[true]]]`,
le `Q3` du LIVE, `Q6 [[],[]]` et, en LIVE, `Q6 [[],[3]]`. Elle ajoute à ce
`Q7` des valeurs d'usine (`[0,13,[100]]`, `[0,2,[false]]`) seulement pour une
caméra **sans** réglage du volume ou du retournement. Elle ne fait que
journaliser la réponse `Q6`.

**Une caméra dont `clientVersion` (`P[7]`) vaut 100 ou plus est « IoT »**
(APK) : l'application lui envoie ses commandes par AWS IoT et écrit ses
préférences dans le shadow cloud, relu ensuite comme confirmation. Les
caméras observées annoncent 104 (Réel) : pour elles, **les réglages passent
par le cloud**, `Q7` n'y sert qu'aux valeurs d'usine. Sur une Vigil (15/12), `Q6`
reste sans réponse, seul ou groupé comme dans l'application (Réel) : aucun
réglage n'est lisible en LAN. Un `Q7` serait appliqué à l'aveugle, sans
relecture possible ; il n'est pas essayé.

Capacités : masques de `ability` (`P[6]`, puis REST, puis shadow) :
retournement `VI & 32`, volume `CN2 & 1024`, veille `CN2 & 2048`, vision
nocturne `CN2 & 8192`, bip `CN2 & 16384`, voyant `CN2 & 32768`, formatage SD
`CN2 & 262144` (APK). La liste des plugins ne sert jamais de capacité.

## Caméras observées

Les caméras 1 et 2 sont des Vigil avec le firmware `4203411735` ; leur
référence exacte n'est pas connue. Le firmware de la caméra 3 n'a pas été
relevé.

## Découverte, connexion et métadonnées

| Fonction | Commande ou message LAN | Dans le pont | Preuve | Observé sur | Test proposé |
|---|---|---|---|---|---|
| Découverte, série, firmware | UDP/36868 `Q=8,V=2,P=[]` → `A=8,V=2` ; `P[0]` série, `P[1]` firmware | Oui : `internal/netvue/discovery.go` ; firmware dans `sw_version` de HA | APK + Réel | Caméras 1 et 2 (`4203411735`) | Simulateur (`discovery_test.go`). Réel : relever le firmware de chaque caméra dans `/api/v1/status`, en lecture passive |
| Audio, retournement, lumière, carte SD | `P[5]` indices 0 à 3 (booléens) | Oui : `DeviceCapabilities`, attribut `capabilities` dans HA | APK (noms) + Réel (valeurs reçues) ; état, pas capacité : APK | Caméra 2 : audio et lumière vrais, retournement et carte SD faux | Simulateur (`Options.Flip/Light/SDCard`). Réel : relire `P[5]` après un retournement fait dans l'application officielle |
| Capacités détaillées | `P[6]` `ability`, masques `{CN, CN2, VI}` | Non | APK + Réel | Caméras 1 et 2 : `canTalk` sans `canTwoWay`, `canFlip`, `supportLight=false`, `canPTZ=false` | Test hors ligne du décodage des masques, si #30 en a besoin |
| Version du client, jeton hors ligne | `P[7]` `clientVersion` (≥ 100 : caméra IoT) ; `P[8]` `offlineToken`, jeton envoyé au cloud pour lier la caméra au compte | Non (pas exposés, volontairement) | APK + Réel | Caméras 1 et 2 | Aucun |
| SSID | `P[5][4]` | Oui : dans l'API locale seulement, jamais journalisé | APK + Réel | Caméras réelles | Simulateur (`Options.WiFiSSID`) |
| Signal Wi-Fi | `P[5][5]` `wifiSL` | Non : retiré en phase 75 | APK (nom) ; Réel : toujours 0 | Trois caméras réelles | À revoir sur un autre modèle |
| Connexion | TCP `Q=1,V=1` → `A=1` (`C=0` exigé) | Oui : `internal/netvue/authentication.go` | APK + Réel ; exigence `C=0` : Go | Caméras 1 et 2 (port 5555 annoncé, pas universel) | Simulateur (pannes `login`) |

## Direct, audio et parole

| Fonction | Commande ou message LAN | Dans le pont | Preuve | Observé sur | Test proposé |
|---|---|---|---|---|---|
| Direct HD | `Q=3,V=2,P=[1,[[1,1],…],[début,fin]]` → `A=3` | Oui : `internal/netvue/session.go` (flux principal) | APK + Réel (1920×1080, ~2 Mbit/s) + Go | Caméras 1 et 2 | Déjà validé en réel (phases 71 à 73) |
| Direct SD, BALANCE, AUTO | Même `Q3`, qualité 3, 2 ou 0 | Oui : SD pour `_sd`, AUTO pour `test`/`run` ; BALANCE non utilisé | APK + Réel (SD et BALANCE en 640×360) + Go | Caméras 1 et 2 | Simulateur (`Snapshot.Qualities`) |
| Rétablissement de la fluidité | Même `Q3`, renvoyé sur la session | Oui : `live_receiver.go` | Réel (remède) + Go (seuils) | Caméras 1 et 2 | Simulateur (`congestion_test.go`) |
| Audio reçu | Canal `[2,0]` dans `Q3`, puis `Q=5,V=1,P=[1]` ; média de type 201/2 | Oui ; vidéo seule si l'audio est refusé | APK + Réel (AAC-LC ADTS, 8 kHz mono) ; réponse `A=5` : inconnue | Caméras 1 et 2 | Simulateur (audio et `RejectAudioSelection`) |
| Activation audio de l'application | `Q=7,V=1,P=[[0,1,[true]]]` (`audioOn`) | Non (effet et persistance inconnus) | APK ; Réel : inutile pour recevoir l'audio | Caméra 2 | Aucun nécessaire |
| Parole (talkback) | `Q=5,V=1,P=[3]`, puis type 201 au premier octet `0x20`, AAC-LC ADTS | Oui : `live_talkback.go`, backchannel RTSP | APK + Réel (son entendu au haut-parleur via HA le 09/12) ; alternat : APK | Caméras de production | Simulateur (`TestLiveTalk*`, backchannel) |
| Volume du haut-parleur | Shadow cloud `speaker.volume` ; en LAN, `[0,13,[volume]]` n'est envoyé que comme valeur d'usine | Non | APK ; `canIPCSpeakerVolumeSet` vrai | — | Lecture `Q6` seule (voir Lacunes) |

## Réglages de la caméra

| Fonction | Commande ou message LAN | Dans le pont | Preuve | Observé sur | Test proposé |
|---|---|---|---|---|---|
| Lumière, projecteur | Caméra IoT : commande AWS IoT `light` ; LAN `[0,3,[on]]` pour les autres ; `Q6 [[],[3]]` en LIVE, réponse journalisée ; état dans `P[5][2]` | Non | APK | Caméra 2 | Réel borné : `Q6 LIGHT` en lecture pendant un LIVE, 20 s au plus |
| Sirène | Inconnue | Non | Aucune preuve | — | Aucun avant un indice dans l'APK |
| Retournement d'image | Caméra IoT : shadow `flip` ; LAN `[0,2,[on]]`, envoyé par l'application seulement comme valeur d'usine | Non | APK ; `canFlip` vrai | Caméras 1 et 2 | Essai réel réversible sur une caméra, autorisé (voir Lacunes) |
| Exposition dynamique | Caméra IoT : commande AWS IoT ; LAN `[0,14,[w,h]]` pour les autres | Non | APK | — | Comme le retournement |
| Luminosité | Aucune commande | Non | APK + Réel : `isBrightnessAdjustable=false` | Caméras 1 et 2 | Sans objet |
| Vision nocturne, voyant, bip de démarrage, veille | Shadow cloud (`nightVisionMode` 0 auto, 1 toujours, 2 jamais ; `statusLight` ; `startUpTone` ; `sleep`, `sleepTimer`) ; la veille LAN de l'application renvoie toujours un échec | Non | Cloud seulement (APK) ; capacités vraies | Caméras 1 et 2 | Sans objet en LAN |
| Réglages de détection | Pas en LAN : AWS IoT (`control`/`shadow`) | Non (détection par Frigate) | Cloud seulement | — | Sans objet en LAN |

## Événements

| Fonction | Commande ou message LAN | Dans le pont | Preuve | Observé sur | Test proposé |
|---|---|---|---|---|---|
| Mouvement, PIR | Pas en LAN : AWS IoT, notifications, REST | Non (Frigate) | Cloud seulement ; Réel : seuls TCP/5555 et UDP/36868 répondent | Caméras 1 et 2 | Réel passif borné : LIVE ouvert pendant un passage, en-têtes seulement |
| Détection de visage | `Q=14` `FaceDetect` | Non | Indice (sens et émetteur inconnus) | — | Le même essai passif |
| Sonnette | Pas en LAN | Non | Cloud seulement ; `isDoorBell=false` | Aucune sonnette | Sur une sonnette Netvue, si disponible |
| Batterie | Aucune commande LAN | Non | APK : `canBattery=false` | Aucun modèle à batterie | Sur un modèle à batterie |

## Carte SD, relecture et images

| Fonction | Commande ou message LAN | Dans le pont | Preuve | Observé sur | Test proposé |
|---|---|---|---|---|---|
| Carte SD (état, formatage) | État : shadow `extStorage` et `P[5][3]` ; formatage : AWS IoT `extFormat` (« Only for IoT device! » en LAN) | Non (seul l'indicateur de `P[5]`) | APK ; formatage : cloud seulement | Aucune carte | Avec carte : `Q6 SDCARD` en lecture ; jamais de formatage sans autorisation |
| Relecture SD | `Q3` tâche `REPLAY` (`P[0]=2`) ; `Q=4` `UpdateReplayTime` | Non | APK + Réel : `A=11 P=[2]` sans carte | Caméra 2, sans carte | Avec carte, 20 s au plus |
| Téléchargement | Tâche `DOWNLOAD` (3) ; `Q=10` | Non | Indice | — | Avec carte seulement |
| Instantané | Média `IMAGE` `[3,x]` | Non (image tirée du RTSP) | APK + Réel : ignoré | Caméra 2 | Sans objet |
| PTZ | Plugin `PTZ` (7) | Non | APK ; `canPTZ=false` | Caméras 1 et 2 | Sans objet |

## Canaux, système et maintenance

| Fonction | Commande ou message LAN | Dans le pont | Preuve | Observé sur | Test proposé |
|---|---|---|---|---|---|
| Liste des canaux | `Q=2` | Non | APK + Réel : pas de réponse | Caméra 2 | Réel : essayer `V=2` |
| Lecture des plugins | `Q=6,V=1`, `P=[[],[]]` ou `[[],[types]]` | Non | APK + Réel : aucune réponse `A=6` (15/12 : `[[],[3]]` seul, `[[],[]]` seul, puis groupé avec un LIVE SD comme l'application ; seuls `Q=15` et `A=3` reviennent) | Caméra 2 ; caméra « Jardin » le 15/12 (`clientVersion` 104) | Sans objet : le firmware ne sert pas `Q6` |
| Changement de Wi-Fi | Caméra IoT : AWS IoT `wifi {ssid, pwd}` ; LAN `Q7` `WIFI` (mot de passe en clair, sans confirmation) pour les autres ; caméra hors ligne : nouvelle mise en service | Non | APK + Réel (version 104) | — | Aucun : changement permanent, contient un secret |
| Heure, fuseau horaire | Shadow `timezone`, `summerTimeSwitch` ; `SYNCTIME`/`TIMEZONE` sans émetteur dans l'application | Non | APK (écriture) ; relecture inconnue | — | Lecture `Q6` seule |
| Redémarrage | AWS IoT `reboot`, propriétaire seulement ; exception en LAN | Non | Cloud seulement (APK) | — | Aucun |
| Réinitialisation d'usine | Aucune commande : bouton de la caméra | Non | Indice | — | Aucun |
| Mise à jour du firmware | AWS IoT `sysupgrade` ; la caméra télécharge elle-même ; exception en LAN ; version proposée par le cloud (`newestFirmware`) | Non | Cloud seulement (APK) | — | Aucun essai réel |
| Heartbeat | `Q=15,V=1`, émis par la caméra | Non (pas de réponse, comme l'APK) | APK + Réel + Go | Caméras 1 et 2 | Simulateur (rafale `Q15`) |
| Erreurs de la caméra | `A=11`, code dans `P[0]` (0 à 4) | Oui : `live_receiver.go` | APK + Réel (seul `P=[2]` observé) + Go | Caméra 2 | Simulateur (limite de sessions) |
| Fermeture | `Q=13` `CloseChannel` | Non : le pont ferme la socket | APK (incohérent entre V1 et V2) | — | Aucun |

## Mise en service

Parcours Vigil de l'application (APK) : QR de la caméra lu pour son numéro
de série, `getDeviceMac` (cloud), câble Ethernet ou Wi-Fi, découverte LAN,
liaison au compte (REST `addDeviceV2` avec `offlineToken` : indice fort, la
classe n'est pas décompilée), nom.

- **Wi-Fi sans cloud** : le téléphone affiche un QR `SSID\nMOTDEPASSE\nLANGUE\n`
  généré localement, que la caméra lit ; en même temps, SmartLink (Elian
  MediaTek, `libelianjni.so`) diffuse le SSID et le mot de passe en UDP. Ni
  jeton ni identifiant de compte (APK). Le point d'accès `192.168.4.1` ne
  concerne que les prises et ampoules ; `libaudiodetect` est un test audio,
  pas une mise en service.
- **Clé locale `P[4]`** : l'application la lit dans la découverte, le shadow
  (`localKey`) ou le REST (`key`) et ne l'envoie jamais à la caméra (APK).
  Son origine (firmware ou cloud) est inconnue.
- **Sans cloud ?** Le Wi-Fi, oui ; la liaison au compte, non. Une caméra
  jamais liée, ou privée d'Internet, sert-elle la découverte et le login LAN
  avec une clé non vide ? Inconnu : essai sur une caméra réinitialisée
  seulement.

## Lacunes et prochains essais réels

Ces essais sont à autoriser un par un.

- **Une seule famille de caméras observée.** Seules des Vigil ont été vues,
  sans sonnette, sans modèle à batterie ou à projecteur, et sans carte SD.
  Le firmware de la caméra 3 est à relever en lecture passive.
- **Réglages par `Q6`/`Q7`.** Le format est connu (APK) ; sur Vigil, `Q6`
  ne répond pas, même comme l'application (Réel, 15/12, une session de 15 s,
  aucun `Q7`). Les réglages de ces caméras passent par le cloud. Un `Q7`
  (retournement, réversible) ne se relirait que par l'image et `P[5][1]` :
  à n'essayer que sur une demande précise, autorisé à part.
- **Événements.** L'APK les fait passer par le cloud. Un essai passif, LIVE
  ouvert pendant un mouvement, confirmerait qu'aucun message n'arrive en LAN.
