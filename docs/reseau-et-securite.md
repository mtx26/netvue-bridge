# Réseau et sécurité

Cette page dit qui peut joindre le pont, et comment l'ouvrir à une autre
machine : Home Assistant ailleurs que sur le pont, ou un lecteur, un NAS ou un
enregistreur qui lit les flux. Les options citées sont décrites dans
[Pont Go](./bridge.md#options-et-variables).

## Par défaut : la boucle locale seulement

L'API (`8765`) et le RTSP (`8554`) du pont n'écoutent que sur `127.0.0.1`,
sans authentification. Tout processus du réseau host de la machine peut donc
les appeler : Home Assistant, Frigate, mais aussi n'importe quel autre
conteneur en réseau host. Une caméra qu'il supprime du pont disparaît aussi
de HA, avec son appareil et ses entités.

Sans jeton, l'API refuse une requête dont l'en-tête `Host` n'est pas
`127.0.0.1`, `localhost` ou `[::1]` (421) : une page web dont le nom
pointerait vers la boucle locale (DNS rebinding) ne peut pas l'utiliser depuis
le navigateur de la machine du pont.

Ne jamais publier ces ports sur Internet, ni les relayer depuis la machine du
pont (proxy, redirection de port) : le relais serait un lecteur local,
dispensé d'identifiants.

## Écoute et authentification

| Réglage | API (`--listen`) | RTSP (`--rtsp-listen`) | Qui peut lire |
|---|---|---|---|
| Sans jeton (défaut) | `127.0.0.1:<port>` seulement ; en-tête `Host` de boucle locale | `127.0.0.1:8554` seulement | Tout processus de la machine |
| Avec `NETVUE_API_TOKEN_FILE` | `127.0.0.1` ou toutes les interfaces (`0.0.0.0`, `::`) ; `Authorization: Bearer <jeton>` exigé partout, boucle locale comprise (401 sinon) | `127.0.0.1:8554` ou toutes les interfaces, port 8554 imposé | Boucle locale : sans identifiants. Ailleurs : utilisateur `netvue` et mot de passe dérivé du jeton |

- Le jeton est un fichier, de préférence un secret Docker, d'au moins
  16 caractères. Le pont refuse de démarrer sinon.
- Le contrôle de santé de l'image interroge `127.0.0.1:8765` avec ce même
  fichier : d'où le choix entre `127.0.0.1` et toutes les interfaces, sans
  adresse intermédiaire.
- Le jeton et le mot de passe RTSP circulent en clair : entre deux machines,
  passer par un proxy inverse TLS (URL `https://` dans HA) ou un VPN. Le RTSP
  n'est pas chiffré : LAN ou VPN seulement.

## Pont sur une autre machine que Home Assistant

1. Créer le jeton dans un secret Docker. Dans Portainer : **Secrets → Add
   secret**, nom `netvue_api_token`, valeur tirée de `openssl rand -hex 32`.
2. Dans la stack, donner le secret au pont et ouvrir ses écoutes :

   ```yaml
   services:
     netvue-bridge:
       command:
         - serve
         - --source
         - ${NETVUE_SOURCE:?set the host LAN IPv4 address}
         - --listen
         - 0.0.0.0:8765
         - --rtsp-listen
         - 0.0.0.0:8554
       environment:
         NETVUE_CAMERAS_FILE: /data/cameras.json
         NETVUE_API_TOKEN_FILE: /run/secrets/netvue_api_token
       secrets: [netvue_api_token]
   secrets:
     netvue_api_token:
       external: true
   ```

   Le reste du service ne change pas. Un secret Swarm est lisible par
   l'utilisateur du pont (mode 0444 par défaut). Ce fichier de stack n'a été
   essayé qu'en équivalent isolé (`scripts/remote-rtsp-check.sh`, jeton monté
   comme fichier) : vérifier le démarrage du service. Avec Docker Compose,
   déclarer le secret par `file:`.
3. Dans Home Assistant, **Netvue Bridge → Reconfigurer → Connexion au pont** :
   l'URL (`http://<IPv4 du pont>:8765`, ou `https://` derrière un proxy
   inverse TLS sur la machine du pont) et le contenu du fichier de jeton.
   Caméras, entités et noms de flux sont conservés : le nouveau pont reçoit
   les caméras de HA ; l'ancien garde les siennes.

HA lit alors les flux sur `rtsp://<hôte du pont>:8554`, avec les identifiants
dérivés du jeton, qu'il calcule seul. Un 401 du pont (jeton changé) apparaît
comme pont injoignable : ressaisir le jeton par **Reconfigurer**.

Frigate reçoit les caméras avec la même adresse que HA
([ajout automatique](./frigate.md#ajout-automatique-des-caméras)). Avec un pont
sur la machine de HA, sans **Connexion au pont**, cette adresse est
`127.0.0.1` : seul un Frigate sur le réseau de la machine du pont peut la
lire. Pour un Frigate ailleurs, régler **Connexion au pont** comme ci-dessus.
Une caméra déjà proposée garde dans Frigate son ancienne source : la corriger
à la main.

## Lecteurs et enregistreurs sur une autre machine

Avec le jeton et `--rtsp-listen 0.0.0.0:8554` (section précédente), un NAS,
VLC ou un autre Frigate lit les flux en RTSP/TCP, sans relais go2rtc ni accès
à l'API :

- HD : `rtsp://netvue-view:<mot de passe>@<IPv4 du pont>:8554/<nom du flux>` ;
- SD : le même chemin suivi de `_sd` (le nom du flux apparaît dans les
  diagnostics de la caméra et dans l'interface web du pont, qui copie ces
  URL).

Deux utilisateurs, chacun avec un mot de passe dérivé du jeton (les 32
premiers caractères hexadécimaux d'un HMAC-SHA256) :

| Utilisateur | Droits | Texte du HMAC |
|---|---|---|
| `netvue-view` | lecture seule hors boucle locale : le backchannel n'est jamais offert, et ce qu'il y enverrait n'atteint pas la caméra | `netvue-bridge rtsp view` |
| `netvue` | lecture **et** micro : son détenteur peut parler par le haut-parleur de la caméra ; celui de Home Assistant | `netvue-bridge rtsp` |

Calculer un mot de passe à partir du fichier de jeton (remplacer le texte
par celui de l'utilisateur) :

```bash
printf 'netvue-bridge rtsp view' | openssl dgst -sha256 -hmac "$(tr -d '[:space:]' < /chemin/du/jeton)" | awk '{print substr($NF, 1, 32)}'
```

Le pont accepte l'authentification Basic et Digest. Ces mots de passe :

- ne permettent pas d'administrer le pont (l'API les refuse) ;
- sont communs à tous les lecteurs distants : pour les révoquer, changer le
  jeton du pont, puis le ressaisir dans Home Assistant ;
- peuvent apparaître dans l'URL qu'affiche le journal de débogage de FFmpeg
  dans HA.

Donner `netvue-view` aux enregistreurs et lecteurs, `netvue` seulement à un
logiciel de confiance qui doit parler par la caméra.

Exemple générique pour Frigate, avec une caméra dont le flux s'appelle
`front`, tel que Netvue Bridge la propose (validé en réel). Sur la machine du
pont, l'adresse est `127.0.0.1`, sans identifiants ; ailleurs,
`netvue-view:<mot de passe>@<IPv4 du pont>` :

```yaml
cameras:
  front:
    ffmpeg:
      inputs:
        - path: rtsp://127.0.0.1:8554/front_sd
          roles: [detect]
        - path: rtsp://127.0.0.1:8554/front
          roles: [record]
      output_args:
        record: preset-record-generic-audio-copy
    detect:
      enabled: true # off by default since Frigate 0.18
      width: 640
      height: 360
      fps: 5
    objects:
      track: [person, car, dog, cat]
    motion:
      mask: # clock and logo of the image
        timestamp:
          coordinates: 0.02,0.02,0.37,0.02,0.37,0.13,0.02,0.13
        logo:
          coordinates: 0.8,0.02,0.98,0.02,0.98,0.13,0.8,0.13
```

go2rtc, MediaMTX, VLC et les enregistreurs (Agent DVR, ZoneMinder, Shinobi,
motionEye, Scrypted) : réglages éprouvés et limites dans
[Enregistreurs et autres logiciels](./enregistreurs.md).

## Interface web ouverte au LAN

L'interface web suit l'écoute de l'API : avec le jeton et
`--listen 0.0.0.0:8765`, elle est joignable depuis le LAN. La création du
compte administrateur demande alors le jeton. Entre deux machines, la placer
derrière un proxy TLS. Protections du compte : [Pont Go](./bridge.md#interface-web).

## Caméras et conteneur

- Le protocole Netvue observé n'est pas chiffré : la clé locale envoyée au
  login peut être vue sur le LAN. Utiliser un réseau de confiance.
- Le pont ne journalise ni clé caméra, ni jeton, ni données brutes ; il
  journalise l'IPv4 des caméras et leurs noms de flux.
- Le conteneur du pont tourne sans privilège (`cap_drop: ALL`), avec une
  racine en lecture seule et un utilisateur non root (10001).

## Voir aussi

- [Installation](./installation.md)
- [Pont Go : options, API et ports](./bridge.md)
- [Accès distant](./acces-distant.md)
- [Dépannage : connexion refusée](./depannage.md#connexion-refusée--401-421)
