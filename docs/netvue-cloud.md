# Cloud Netvue et mise en service : spécification pour se passer de l'application

Ce document répond à [#58](https://github.com/mtx26/netvue-bridge/issues/58).
Il décrit ce que fait l'application Android Netvue 5.27.0 pour mettre en
service une caméra, la lier au compte, la régler et la maintenir, avec assez
de détails pour le refaire dans le pont ou dans Home Assistant. Le LAN est
décrit dans [le protocole](./netvue-protocol.md) et
[les commandes](./netvue-commands.md).

**Niveau de preuve.** Tout vient de l'analyse statique de l'APK, décompilée
par jadx le 15/12 : **APK** dans les tableaux, sauf mention **Réel**
(observé sur les caméras ou le compte du propriétaire), **Indice** (nom
sans appelant) ou **Hypothèse**. L'essai 1 du 15/12 (lecture seule, voir la
fin) a confirmé la connexion, la signature, la liste, le STS et la lecture
du shadow. Les valeurs secrètes intégrées à l'APK
(identifiant d'application, clé SmartLink) ne sont pas recopiées ici.

## Qui fait quoi

Nos Vigil annoncent `clientVersion` 104 dans la découverte (`P[7]`, Réel).
Toute caméra à 100 ou plus est « IoT » pour l'application : elle la règle
par AWS IoT, jamais par `Q6`/`Q7` (qui ne répondent d'ailleurs pas, Réel).
L'aiguillage est `NvCameraControlServiceFactory.createService` : IoT →
`NvCameraIoTControlService` (cloud), sinon `NvCameraLiveControlService`
(LAN, dont redémarrage, firmware et formatage lèvent « Only for IoT
device! »). Aucun autre chemin local n'existe pour une caméra installée :
mode point d'accès, BLE (classes AddX) et SmartLink ne servent qu'à la mise
en service, et les bibliothèques natives ne portent que les médias (APK).

| Besoin | Chemin | Sans cloud ? |
|---|---|---|
| Wi-Fi d'une caméra neuve | QR affiché par le téléphone (SmartLink en parallèle) | Oui : l'interface du pont le produit |
| Liaison au compte, renommage, déliaison | REST | Non |
| Direct, son, micro | LAN (`Q1`, `Q3`, `Q5`) | Oui (le pont le fait) |
| Réglages (retournement, vision nocturne, voyant, bip, volume, codec, plages de veille, détection) | Shadow AWS IoT | Non |
| Veille, lumière, exposition, redémarrage, firmware, formatage SD, liste et changement de Wi-Fi | Commande MQTT AWS IoT | Non |
| Fuseau horaire | REST | Non |
| Réinitialisation d'usine | Bouton de la caméra (Indice) | Oui |

## Mise en service d'une Vigil

Parcours décrit par l'asset `assets/ui/models/Netvue_Vigil.json` :

1. **Numéro de série** : QR de l'étiquette, 16 chiffres (`^\d{16}$`), les
   4 premiers donnent le modèle.
2. **Adresses MAC** : `GET {api2}/devices/{sn}/mac`, affichage seulement ;
   un échec ne bloque pas.
3. **Filaire** : l'application vérifie seulement le Wi-Fi du téléphone, puis
   passe à la découverte. Pas de QR ni de mot de passe.
4. **Wi-Fi** : bouton Wi-Fi de la caméra (voyant vert clignotant), puis le
   téléphone affiche un QR UTF-8, marge 0 :

   ```
   SSID\nMOTDEPASSE\nLANGUE\n
   ```

   `LANGUE` ∈ {en, zh, de, es, fr, it, ja, pt, ru}, sinon vide ; une espace
   dans le mot de passe donne un simple avertissement ; 5 GHz refusé si le modèle ne le gère pas. La caméra
   annonce « ding-dong » quand elle l'a lu. Aucun jeton ni identifiant de
   compte n'y figure : **le Wi-Fi se fait sans cloud**.
5. **Découverte LAN** : `Q8` en broadcast `255.255.255.255:36868`, un paquet
   par seconde, jusqu'à la réponse dont `P[0]` est le numéro de série
   (120 s en Wi-Fi, 60 s en filaire). L'application garde `ip:port`,
   `offlineToken` (`P[8]`) et le SSID (`P[5][4]`).
6. **Liaison** (`DeviceBindingTask`), 120 s au plus :
   - `POST {local}/v1/device/0/v2`, corps
     `{"serialNumber","name","token","key"}` :
     - `token` = `token1(offlineToken)`, fonction native, `null` si
       `offlineToken` n'a pas 8 caractères. Une version Java de la même
       dérivation existe : `hh` = heures depuis l'époque Unix sur 6 chiffres
       hexadécimaux, `token = hh + offlineToken[0:4] +
       hex(HMAC(clé=hh, offlineToken))[0:4]` (14 caractères) ;
       l'équivalence des deux est une Hypothèse ;
     - `key` = `MD5(SSID + "ip:port")`, jeton d'enregistrement, pas la clé
       locale ;
   - erreurs : réseau, 3 essais à 2 s ; `ret=28` (déjà à ce compte) : relire
     la liste ; `ret=12` (autre compte) : abandon ;
   - repli si la réponse est vide : `GET {wep}/v1/device/open/v2?serialNumber=`
     toutes les 3 s jusqu'à `online`, puis `POST {wep}/v1/device/0` avec
     `{platform, serialNumber, key}` (lecture du décompilé incertaine) ;
   - succès : `POST /v1/device/{sn}/timezone`
     `{timezoneName, timezone = décalage en heures × 100}`, échec ignoré.
7. **Nom** : `PUT {wep}/v1/device/{deviceID}` `{"name"}`.

**SmartLink** (Elian MediaTek, `libelianjni.so` 5.1.1) tourne tant que le
QR est affiché : UDP port 8888, données chiffrées en AES-128 ECB avec une
clé fixe intégrée, codées dans les adresses multicast `234.x.y.z` (V1, V2)
ou dans la longueur des datagrammes en broadcast (non décodé). Inutile pour
la Vigil, qui lit le QR ; on ne sait pas si son firmware l'écoute.

**Clé locale** (`P[4]` de la découverte) : la caméra l'annonce ; le client la
renvoie en `P[0]` du login `Q1`. L'application la lit aussi dans le shadow
(`reported.localKey`) et, en repli, dans le champ `KEY` de l'ancienne liste REST (absent de `devices/v3`, Réel).
Elle ne la fournit jamais à la caméra ; son origine, sa stabilité et sa
présence sur une caméra jamais liée sont inconnues. L'APK accepte une clé
vide, le pont la refuse.

## API REST

Hôtes de production (défauts de `EndpointPreferences`, remplacés par le
manifeste) :

| Service | Hôte | Usage |
|---|---|---|
| `local` | `https://localweb.nvts.co` | `/v1/...` : liste, STS, liaison, jeton |
| `api2` | `https://api2.nvts.co` | connexion, MAC, réglages d'alertes |

`{wep}` est le `webEndpoint` de la caméra (champ de la liste), `local` par
défaut. Corps JSON, champs `null` omis ; 30 s de délai, 60 s pour la liste
et la liaison.

**En-têtes** de chaque requête :

| En-tête | Valeur |
|---|---|
| `x-nvs-ucid` | Identifiant de l'application (méta-donnée `UNIQUE_CLIENT_APP_ID` du manifeste), le même pour toutes les installations |
| `x-nvs-udid` | Identifiant d'installation : MD5 hexadécimal de `ucid\|android_id\|empreinte`, stable ; un UDID aléatoire de 32 caractères hexadécimaux est accepté (Réel) |
| `x-nvs-uuid` | UUID aléatoire par requête |
| `x-nvs-time` | Heure en ms, recalée sur le serveur après `ret=84` |
| `x-nvs-version` | `{"signature":2}` |
| `x-nvs-userid`, `x-nvs-signature` | Requêtes authentifiées |
| `Content-Type`, `Accept` | `application/json` |

**Signature** : `H(msg, clé)` = HMAC-SHA256 rendu en hexadécimal minuscule ;
la clé de l'étape suivante est cette chaîne hexadécimale.

```
k1 = H(ucid, "nvs1" + token)
k2 = H(udid, k1)
k3 = H(userId, k2)
k4 = H(x-nvs-time, k3)
x-nvs-signature = H("nvs1_request", k4)
```

Ni la méthode, ni le chemin, ni le corps ne sont signés ; le secret est le
`token` de l'utilisateur : aucun secret d'application.

**Connexion** : `POST {api2}/users/login`, non signée, corps
`{"username": e-mail, "password": MD5 hexadécimal du mot de passe}` ;
réponse `userId`, `token`, `refreshToken`, `region`, `localEndpoint` (Réel :
`region` `eu-central-1`, `localEndpoint` `https://eu-central-1-localweb.nvts.co` ;
liste et STS répondent sur ce dernier comme sur `local`). Cette
empreinte vaut le mot de passe : la garder dans un secret Docker.

**Erreurs** : corps `{"ret", "msg"}` hors HTTP 200/204 :

| `ret` | Sens | Action de l'application |
|---|---|---|
| 84 | Heure invalide (`msg` = `{"time": ms}`) | Recaler l'heure, rejouer une fois |
| 73, 113 | Signature invalide, jeton expiré | `POST {local}/v1/auth/refreshtoken` `{"token","refreshToken"}`, signé par l'ancien jeton, puis rejouer |
| 117, 118, 128 | Jeton de rafraîchissement invalide | Nouvelle connexion |
| 12, 13, 14, 18, 28 | Caméra à un autre compte, inexistante, pas au compte, hors ligne, déjà au compte | — |

**Opérations** (signées) :

| Opération | Requête | Réponse |
|---|---|---|
| Liste des caméras | `GET {local}/v1/devices/v3?type=all` | `{"devices":[…]}` (Réel, objet `NVDevice`) : `serialNumber`, `deviceID`, `deviceName`, `groupId`, `iotRegion`, `iotEndpoint`, `onIot`, `ownerID`, `ownerName`, `ownerEmail`, `webEndpoint`, `region`, `timezone`, `currentFirmware`, `newestFirmware` (entiers en texte), `ability` (JSON `{"CN","CN2","VI"}`), `productCode`, `libVersion`, `enabled`, `rtsaAvailable`, `onAddx`, compartiments S3. Ni `clientVersion` ni clé locale |
| Identifiants AWS | `GET {local}/v1/sts/client?groupId={groupId}&area={global\|cn}&type={1 propriétaire, 2 partage}` | `accessKeyId`, `secretAccessKey`, `sessionToken`, `expireTime` (durée en s, Réel : 3600) ; renouveler quand il reste moins de `min(20 %, 10 min)` |
| Fuseau horaire | `GET`/`POST {wep}/v1/device/{DSN}/timezone` | `{timezoneName, timezone}` |
| Renommage | `PUT {wep}/v1/device/{deviceID}` | `{"name"}` |
| Déliaison | `DELETE {wep}/v1/device/{deviceID}?type=owned` | — |
| Réglages d'alertes cloud | `GET`/`PUT {api2}/devices/{sn}/settings` | `motion.cooldownInS`, `push.*` (noms : Hypothèse forte) |

## AWS IoT

Les identifiants STS signent en SigV4 (service `iotdata`, région
`iotRegion`) deux canaux de l'API AWS standard, sans certificat ni code
natif : les bibliothèques AWS officielles suffisent.

**Shadow** (sans nom) : `GET` et `POST https://{iotEndpoint}/things/{DSN}/shadow`, `{DSN}` étant le `serialNumber` de la liste.

- Lecture (Réel, compte partagé, STS de type 2 ; le type 1 répond 403
  `ForbiddenException` à un compte non propriétaire) : `state.reported` est l'état ; l'application affiche `desired`
  s'il existe, sinon `reported`.
- Écriture : `{"state":{"desired":{…}}}` ; le succès est le HTTP 200, la
  caméra applique ensuite et met `reported` à jour (délai inconnu).
- Énumérations écrites par leur rang, objets `speaker`, `video`, `time`
  aplatis à la racine (`speakerVolume`, pas `speaker.volume`).

| Clé | Type | Sens | Écrite par l'application |
|---|---|---|---|
| `flip` | bool | Retournement (fausse les zones de Frigate) | Oui |
| `nightVisionMode` | int | 0 auto, 1 toujours, 2 jamais | Oui |
| `statusLight` | bool | Voyant | Oui |
| `startUpTone` | bool | Bip de démarrage | Oui |
| `ldc` | bool | Correction de distorsion | Oui |
| `speakerVolume` | int | Volume (bornes inconnues) | Oui |
| `vcodec` | int | 1 H.265, sinon H.264 (**H.265 casse le pont** ; Réel : 0, `reported` seulement) | Oui |
| `sleepTimer`, `switchTimer` | chaîne | Plages : enregistrements de 8 chiffres hexadécimaux | Oui |
| `motion{…}`, `soundDetect{…}`, `lightTimer{…}`, `chime{…}` | objet | Détection et accessoires du cloud | Oui |
| `sleep`, `light` | bool | État des commandes | Non |
| `extStorage{status,totalSize,freeSize,recordedSize}` | objet | Carte SD : 0 absente, 1 normale, 2 échec de montage, 3 à 5 formatage | Non |
| `netStatus{wifiSsid,wifiIp,wifiSignalStrength,…}` | objet | Réseau | Non |
| `romVersion`, `upgradeState` | chaîne, int | Firmware ; 0 rien, 1 téléchargement, 2 et 4 redémarrage, 3 mise à jour, 5 vérification, 6 redémarrage final, −1 échec | Non |
| `localKey` | chaîne | Clé locale (secret) | Non |
| `connected`, `lightBrightness`, `gitSha`, `libVersion`, `extStorageAvailable` | — | Vus en réel, sens non analysé | — |
| `ability`, `protocolVersion` | objet | Capacités, version | Non |

**MQTT** : `wss://{iotEndpoint}:443/mqtt` présigné SigV4, MQTT 3.1.1, client
id `{username}:NNNNNNNN`, keepalive 300 s, session propre ; STS de type 1
(propriétaire) ou 2 (partage), comme le shadow.
Abonnements `cs/{username}/#` et `cd/{username}/#` (pushes du shadow,
réponses, erreurs `{"ret","message"}`). Commandes en QoS 0, enveloppe :

```json
{"clientId":"…","messageId":"<uuid>","replyTo":"","version":"1",
 "payload":{"token":"<localKey>", …}}
```

| Topic (`clientVersion` ≥ 102) | `payload` en plus de `token` | Réponse |
|---|---|---|
| `dc/{DSN}/control` | `sleep`, `light`, `exposure{x,y}` ou `wifi{ssid,pwd}` (mot de passe en clair) | Aucune ; l'état revient par le shadow |
| `dc/{DSN}/reboot` | `username` | Aucune |
| `dc/{DSN}/sysupgrade` | `username` | `cd/{username}/sysupgrade/…` (15 s), puis `upgradeState` |
| `dc/{DSN}/extformat` | `username` | `extStorage.status` |
| `dc/{DSN}/wifilist` | `username` | `cd/{username}/wifilist/…` (15 s) |

Reboot, firmware et formatage sont réservés au propriétaire par
l'application ; ce qu'impose en plus la politique IAM du STS est inconnu.

## Inconnus

- Écriture du shadow et commandes MQTT avec un compte partagé : la
  politique du STS de type 2 les permet-elle ? (Réel, essai 1 : la lecture
  oui ; `desired` contient `connected`, `flip`, `motion`, `nightVisionMode`,
  `sleepTimer`, `speakerVolume`, `startUpTone`, `statusLight`.)
- Un login depuis le pont déconnecte-t-il le téléphone ? (aucune
  vérification par e-mail demandée à l'essai 1)
- Égalité de `reported.localKey` et de `P[4]`.
- Délai d'application d'un `desired`, effacement de `desired` par la caméra.
- Caméra jamais liée : a-t-elle une clé locale, fonctionne-t-elle en LAN ?
- SmartLink en broadcast, `Q9` sur UDP 36869 (récepteur jamais lancé par
  l'application).

## Essais réels proposés

Chacun demande une autorisation explicite ; aucun secret journalisé.

1. **Lecture seule** (fait le 15/12, quatre passages bornés ; shadow lu au
   quatrième avec le type 2) : connexion au compte, liste des caméras (relever `CTV`,
   `onIot`, la présence de `iotEndpoint`), STS du type du compte (1 propriétaire, 2 partage), lecture du shadow
   d'une caméra (noms de clés et valeurs non sensibles). Aucune écriture.
2. **Réglage réversible** : `statusLight` inversé dans `desired`, relecture
   jusqu'à `reported` (30 s au plus) et constat du voyant, puis retour à la
   valeur initiale. Jamais `vcodec` ni `flip`.
3. **Écoute MQTT** pendant l'essai 2, 60 s, sans publication.
4. **Caméra de test réinitialisée** : QR produit localement, puis
   découverte : clé présente ? login et direct de 20 s ? Elle sortirait du
   compte Netvue.
