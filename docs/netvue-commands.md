# Commandes matérielles et événements LAN Netvue

Ce document répond au ticket [#19](https://github.com/mtx26/netvue-bridge/issues/19).
Il fait l'inventaire, fonction par fonction, de ce que propose l'application
officielle. L'affichage de ces fonctions dans les interfaces relève de
[#30](https://github.com/mtx26/netvue-bridge/issues/30).

## Niveaux de preuve

Les niveaux suivent [AGENTS.md](../AGENTS.md) :

- **1** : analyse de l'APK ;
- **2** : caméra réelle ;
- **3** : choix de l'implémentation Go ;
- **4** : hypothèse ;
- **cloud seulement** : l'APK ne passe que par le cloud.

Un **indice** est un nom de classe ou d'énumération trouvé dans l'APK, sans
échange observé.

Les commandes `Q6`/`Q7` portent des « plugins » dont le format de `P` n'est
pas établi : aucun format n'est donné ici. Les noms de plugins et de commandes
viennent du rapport de la [phase 71](../findings/phase71-exploration-possibilites.md).

## Caméras observées

Les caméras 1 et 2 sont des Vigil avec le firmware `4203411735` ; leur
référence exacte n'est pas connue. Le firmware de la caméra 3 n'a pas été
relevé.

## Découverte, connexion et métadonnées

| Fonction | Commande ou message LAN | Dans le pont | Preuve | Observé sur | Test proposé |
|---|---|---|---|---|---|
| Découverte, série, firmware | UDP/36868 `Q=8,V=2,P=[]` → `A=8,V=2` ; `P[0]` série, `P[1]` firmware | Oui : `internal/netvue/discovery.go` ; firmware dans `sw_version` de HA | 1 + 2 | Caméras 1 et 2 (`4203411735`) | Simulateur (`discovery_test.go`). Réel : relever le firmware de chaque caméra dans `/api/v1/status`, en lecture passive |
| Audio, retournement, lumière, carte SD | `P[5]` indices 0 à 3 (booléens) | Oui : `DeviceCapabilities`, attribut `capabilities` dans HA | 1 (noms) + 2 (valeurs reçues) ; capacité ou état : 4 | Caméra 2 : audio et lumière vrais, retournement et carte SD faux | Simulateur (`Options.Flip/Light/SDCard`). Réel : relire `P[5]` après un retournement fait dans l'application officielle |
| Capacités détaillées | `P[6]` `ability`, masques `{CN, CN2, VI}` | Non | 1 + 2 | Caméras 1 et 2 : `canTalk` sans `canTwoWay`, `canFlip`, `supportLight=false`, `canPTZ=false` | Test hors ligne du décodage des masques, si #30 en a besoin |
| Version du client, jeton hors ligne | `P[7]` `clientVersion`, `P[8]` `offlineToken` | Non (pas exposés, volontairement) | 1 + 2 | Caméras 1 et 2 | Aucun |
| SSID | `P[5][4]` | Oui : dans l'API locale seulement, jamais journalisé | 1 + 2 | Caméras réelles | Simulateur (`Options.WiFiSSID`) |
| Signal Wi-Fi | `P[5][5]` `wifiSL` | Non : retiré en phase 75 | 1 (nom) ; 2 : toujours 0 | Trois caméras réelles | À revoir sur un autre modèle |
| Connexion | TCP `Q=1,V=1` → `A=1` (`C=0` exigé) | Oui : `internal/netvue/authentication.go` | 1 + 2 ; exigence `C=0` : 3 | Caméra 2 (port 5555 annoncé, pas universel) | Simulateur (pannes `login`) |

## Direct, audio et parole

| Fonction | Commande ou message LAN | Dans le pont | Preuve | Observé sur | Test proposé |
|---|---|---|---|---|---|
| Direct HD | `Q=3,V=2,P=[1,[[1,1],…],[début,fin]]` → `A=3` | Oui : `internal/netvue/session.go` (flux principal) | 1 + 2 (1920×1080, ~2 Mbit/s) + 3 | Caméras 1 et 2 | Déjà validé en réel (phases 71 à 73) |
| Direct SD, BALANCE, AUTO | Même `Q3`, qualité 3, 2 ou 0 | Oui : SD pour `_sd`, AUTO pour `test`/`run` ; BALANCE non utilisé | 1 + 2 (SD et BALANCE en 640×360) + 3 | Caméras 1 et 2 | Simulateur (`Snapshot.Qualities`) |
| Rétablissement de la fluidité | Même `Q3`, renvoyé sur la session | Oui : `live_receiver.go` | 2 (remède) + 3 (seuils) | Caméras 1 et 2 | Simulateur (`congestion_test.go`) |
| Audio reçu | Canal `[2,0]` dans `Q3`, puis `Q=5,V=1,P=[1]` ; média de type 201/2 | Oui ; vidéo seule si l'audio est refusé | 1 + 2 (AAC-LC ADTS, 8 kHz mono) ; réponse `A=5` : inconnue | Caméras 1 et 2 | Simulateur (audio et `RejectAudioSelection`) |
| Activation audio de l'application | `Q=7,V=1,P=[[0,1,[true]]]` (`audioOn`) | Non (effet et persistance inconnus) | 1 ; 2 : inutile pour recevoir l'audio | Caméra 2 | Aucun nécessaire |
| Parole (talkback) | `Q=5,V=1,P=[3]`, puis type 201 au premier octet `0x20`, AAC-LC ADTS | Oui : `live_talkback.go`, backchannel RTSP | 1 + 2 (son entendu au haut-parleur via HA le 09/12) ; alternat : 1 | Caméras de production | Simulateur (`TestLiveTalk*`, backchannel) |
| Volume du haut-parleur | Plugin `VOLUME` (13), par `Q6`/`Q7`, format inconnu | Non | Indice ; `canIPCSpeakerVolumeSet` vrai | — | Lecture `Q6` seule, une fois le format décompilé |

## Réglages de la caméra

| Fonction | Commande ou message LAN | Dans le pont | Preuve | Observé sur | Test proposé |
|---|---|---|---|---|---|
| Lumière, projecteur | Plugin `LIGHT` (3) ; `Q6 LIGHT` en direct dans l'application | Non | Indice ; contradiction entre `ability` et `P[5]` (4) | Caméra 2 | Réel borné : `Q6 LIGHT` en lecture pendant un LIVE, 20 s au plus |
| Sirène | Inconnue | Non | Aucune preuve | — | Aucun avant un indice dans l'APK |
| Retournement d'image | Plugin `FLIP` (2), par `Q7` | Non | Indice ; `canFlip` vrai | Caméras 1 et 2 | 1) décompiler le format ; 2) essai réel réversible sur une caméra, autorisé |
| Exposition dynamique | Plugin `DYNAMIC_EXPOSURE` (14), par `Q7` | Non | Indice | — | Comme le retournement |
| Luminosité | Aucune commande | Non | 1 + 2 : `isBrightnessAdjustable=false` | Caméras 1 et 2 | Sans objet |
| Vision nocturne, voyant, bip de démarrage, veille | Aucune commande LAN trouvée | Non | 4 (cloud probable) ; capacités vraies | Caméras 1 et 2 | Décompiler l'émetteur (LAN ou AWS IoT) |
| Réglages de détection | Pas en LAN : AWS IoT (`control`/`shadow`) | Non (détection par Frigate) | Cloud seulement | — | Sans objet en LAN |

## Événements

| Fonction | Commande ou message LAN | Dans le pont | Preuve | Observé sur | Test proposé |
|---|---|---|---|---|---|
| Mouvement, PIR | Pas en LAN : AWS IoT, notifications, REST | Non (Frigate) | Cloud seulement ; 2 : seuls TCP/5555 et UDP/36868 répondent | Caméras 1 et 2 | Réel passif borné : LIVE ouvert pendant un passage, en-têtes seulement |
| Détection de visage | `Q=14` `FaceDetect` | Non | Indice (sens et émetteur inconnus) | — | Le même essai passif |
| Sonnette | Pas en LAN | Non | Cloud seulement ; `isDoorBell=false` | Aucune sonnette | Sur une sonnette Netvue, si disponible |
| Batterie | Aucune commande LAN | Non | 1 : `canBattery=false` | Aucun modèle à batterie | Sur un modèle à batterie |

## Carte SD, relecture et images

| Fonction | Commande ou message LAN | Dans le pont | Preuve | Observé sur | Test proposé |
|---|---|---|---|---|---|
| Carte SD (état, formatage) | Plugin `SDCARD` (4) ; `supportRemoteTFFormat` | Non (seul l'indicateur de `P[5]`) | Indice | Aucune carte | Avec carte : `Q6 SDCARD` en lecture ; jamais de formatage sans autorisation |
| Relecture SD | `Q3` tâche `REPLAY` (`P[0]=2`) ; `Q=4` `UpdateReplayTime` | Non | 1 + 2 : `A=11 P=[2]` sans carte | Caméra 2, sans carte | Avec carte, 20 s au plus |
| Téléchargement | Tâche `DOWNLOAD` (3) ; `Q=10` | Non | Indice | — | Avec carte seulement |
| Instantané | Média `IMAGE` `[3,x]` | Non (image tirée du RTSP) | 1 + 2 : ignoré | Caméra 2 | Sans objet |
| PTZ | Plugin `PTZ` (7) | Non | 1 ; `canPTZ=false` | Caméras 1 et 2 | Sans objet |

## Canaux, système et maintenance

| Fonction | Commande ou message LAN | Dans le pont | Preuve | Observé sur | Test proposé |
|---|---|---|---|---|---|
| Liste des canaux | `Q=2` | Non | 1 + 2 : pas de réponse | Caméra 2 | Réel : essayer `V=2` |
| Lecture des plugins | `Q=6`, `P=[[],[]]` | Non | 1 + 2 : pas de réponse | Caméra 2 | Réel borné : un type précis, puis `V=2` |
| Wi-Fi (configuration) | `Q=12`, `Q=9`, plugins `WIFI` (5) et `WIFILIST` (9) | Non | Indice | — | Aucun : changement permanent, contient un secret |
| Heure, fuseau horaire | Plugins `SYNCTIME` (10), `TIMEZONE` (11) | Non | Indice | — | Lecture `Q6` seule |
| Redémarrage | AWS IoT `reboot` | Non | Cloud seulement | — | Aucun |
| Mise à jour du firmware | Aucune commande LAN identifiée | Non | 4 (cloud probable) | — | Aucun essai réel |
| Heartbeat | `Q=15,V=1`, émis par la caméra | Non (pas de réponse, comme l'APK) | 1 + 2 + 3 | Caméras 1 et 2 | Simulateur (rafale `Q15`) |
| Erreurs de la caméra | `A=11`, code dans `P[0]` (0 à 4) | Oui : `live_receiver.go` | 1 + 2 (seul `P=[2]` observé) + 3 | Caméra 2 | Simulateur (limite de sessions) |
| Fermeture | `Q=13` `CloseChannel` | Non : le pont ferme la socket | 1 (incohérent entre V1 et V2) | — | Aucun |

## Lacunes et prochains essais réels

Ces essais sont à autoriser un par un.

- **Une seule famille de caméras observée.** Seules des Vigil ont été vues,
  sans sonnette, sans modèle à batterie ou à projecteur, et sans carte SD.
  Le firmware de la caméra 3 est à relever en lecture passive.
- **Réglages par `Q6`/`Q7`.** Ils ne sont connus que par leurs noms, et `Q6`
  n'a jamais répondu.
  - Étape 1 : décompiler les émetteurs (`ENvCameraPluginType`).
  - Étape 2 : sur une caméra, une session de 20 s au plus, avec `Q6` en
    lecture seule et aucun `Q7`.
- **Sens de `P[5]`.** On ne sait pas s'il s'agit de capacités ou d'un état,
  car les valeurs contredisent `ability`. Ce point touche #30.
  - Essai cloud : changer le retournement dans l'application, relire la
    découverte, puis rétablir le réglage.
- **Événements.** L'APK les fait passer par le cloud. Un essai passif, LIVE
  ouvert pendant un mouvement, confirmerait qu'aucun message n'arrive en LAN.
