# Installation

Cette page installe la chaîne complète : la stack Portainer (pont Go et
Frigate), l'intégration Home Assistant **Netvue Bridge** par HACS, puis les
caméras. Compter une quinzaine de minutes.

## 1. Prérequis

- Un nœud Docker Swarm Linux (amd64 ou arm64) sur le LAN des caméras, géré par
  Portainer, qui exécute aussi Home Assistant en **réseau host**.
- Home Assistant **2026.11** ou plus, avec go2rtc actif (c'est le cas avec
  `default_config:`).
- Ports locaux libres sur ce nœud : `8554` (RTSP du pont) et `8765` (API du
  pont), plus ceux de Frigate (voir [Frigate](./frigate.md)).
- Dépôt GitHub `mtx26/netvue-bridge` public (HACS) et image
  `ghcr.io/mtx26/netvue-bridge-go` publique (Portainer la télécharge sans
  identifiants).

Aucun compte Netvue ni mot de passe caméra n'est demandé : le pont utilise la
clé que la caméra annonce sur le LAN.

## 2. Déployer la stack dans Portainer

1. **Swarm → Stacks → Add stack → Web editor**, coller le contenu de
   [deployment/go-stack.yaml](../deployment/go-stack.yaml).
2. Renseigner les variables :

   | Variable | Valeur |
   |---|---|
   | `NETVUE_NODE` | Nom du nœud Swarm qui héberge HA (visible dans Portainer) |
   | `NETVUE_SOURCE` | IPv4 LAN de ce nœud (`ip -4 address` sur le serveur), par exemple `192.168.10.10` |
   | `NETVUE_BRIDGE_IMAGE` | Facultatif : tag ou digest du pont à la place de `latest` |
   | `NETVUE_FRIGATE_IMAGE` | Facultatif : image Frigate ; par défaut Frigate 0.18.4 épinglé par son empreinte |

3. **Deploy the stack**. Aucun port publié n'est nécessaire.

La stack lance trois services sur ce nœud, en réseau host :

| Service | Rôle |
|---|---|
| `netvue-bridge` | Pont Go : API `127.0.0.1:8765`, flux RTSP `127.0.0.1:8554` (0,5 CPU, 512 Mo max) |
| `frigate-init` | Écrit une fois la configuration de départ de Frigate |
| `frigate` | Détection et enregistrement (voir [Frigate](./frigate.md)) |

### Variante : le pont seul (Docker Compose)

Sans Swarm ni Frigate, [deployment/compose.yaml](../deployment/compose.yaml)
lance le pont seul, sur un serveur `amd64` ou un appareil `arm64` (même image) :

```sh
NETVUE_SOURCE=192.168.10.10 docker compose -f deployment/compose.yaml up -d
```

Dans Portainer, le même fichier se déploie comme stack d'un environnement
Docker autonome (**Stacks → Add stack**). Réseau host (découverte des caméras
par diffusion LAN) ; API et RTSP restent sur `127.0.0.1` ; les caméras sont
gardées dans le volume nommé `netvue-bridge-data` et reviennent quand le conteneur
est recréé. Le pont est relancé s'il s'arrête ; un pont bloqué apparaît
`unhealthy` dans `docker ps` et Portainer (seul Swarm le remplace).

Les caméras s'ajoutent et se regardent dans l'[interface web](./bridge.md#interface-web)
du pont, `http://127.0.0.1:8765/` sur sa machine (un tunnel SSH
`ssh -L 8765:127.0.0.1:8765 <serveur>` y mène depuis un autre poste). La
première visite crée le compte administrateur.

### Variante : Home Assistant OS (application)

Sur Home Assistant OS, le pont s'installe comme application, sans serveur
Docker séparé :

1. **Paramètres → Applications → Boutique**, menu **⋮ → Dépôts** :
   ajouter `https://github.com/mtx26/netvue-bridge`.
2. Installer **Netvue Bridge**. Dans **Configuration**, régler `source` sur
   l'IPv4 de la machine HA sur le LAN des caméras, puis démarrer.
3. Installer Netvue Bridge (HACS) : l'URL par défaut du pont,
   `http://127.0.0.1:8765`, convient, sans jeton.

Prérequis : les ports 8554 (RTSP) et 8765 (API) de l'hôte doivent être
libres, par exemple sans application go2rtc qui les occupe. Le go2rtc
intégré à HA utilise 18554 et ne gêne pas.

Fonctionnement :

- Le Supervisor construit l'application sur l'appareil avec l'image publiée
  `X.Y.Z` de sa version. Les fichiers de l'application viennent de `main`.
  La première version disponible est `0.22.0`.
- Le Supervisor lit `main` toutes les trois heures : la nouvelle version y
  apparaît dès que le manifeste est monté. Pousser le tag juste après. Tant
  que l'image `X.Y.Z` n'est pas publiée, l'installation échoue et la mise à
  jour aussi, mais l'ancienne version continue de tourner.
- Le réseau est celui de l'hôte, à cause de la diffusion UDP de la
  découverte. API et RTSP n'écoutent que `127.0.0.1`, que HA lit aussi
  depuis le réseau de l'hôte.
- Les caméras sont gardées dans le dossier de l'application. Elles survivent
  aux redémarrages et aux mises à jour, et une sauvegarde HA les inclut.
- Le pont tourne avec son propre utilisateur. Le script de démarrage n'est
  root que le temps de lui donner le dossier `/data`, que le Supervisor crée
  en root.

Si un pont tourne déjà sur une autre machine, ne pas installer
l'application : Netvue Bridge ne se connecte qu'à un pont, à régler dans
**Connexion au pont** (variante suivante).

L'application Frigate n'est pas sur le réseau de l'hôte et ne peut pas lire
`127.0.0.1` : cette combinaison n'est pas encore prise en charge.

Sans jeton, l'API n'est ouverte qu'au réseau de l'hôte : HA lui-même, les
services de HA OS et les applications en réseau hôte, y compris celles d'un
dépôt tiers. L'[interface web](./bridge.md#interface-web) du pont n'est pas
proposée sur HA OS : sans ingress, elle n'est joignable que depuis l'hôte.

### Variante : Home Assistant sur une autre machine

Le pont doit alors écouter hors de la boucle locale, avec un jeton :

1. Créer un secret Docker contenant un jeton aléatoire
   (`openssl rand -hex 32`), monté dans le conteneur du pont, et définir
   `NETVUE_API_TOKEN_FILE` sur son chemin (`/run/secrets/…`).
2. Lancer `serve` avec `--listen 0.0.0.0:8765 --rtsp-listen 0.0.0.0:8554`.
3. Dans Home Assistant, **Netvue Bridge → Reconfigurer → Connexion au pont** :
   l'URL (`http://<IPv4 du pont>:8765`, ou `https://` derrière un proxy
   inverse TLS, sur la machine du pont) et le contenu du fichier de jeton.
   Caméras, entités et noms de flux sont conservés : le nouveau pont reçoit
   les caméras de HA ; l'ancien garde les siennes.

HA lit alors les flux sur `rtsp://<hôte du pont>:8554`, avec des identifiants
dérivés du jeton ([détails](./bridge.md#api-http-serve)). Le RTSP n'est pas
chiffré : LAN ou VPN seulement, jamais exposé sur Internet. Un 401 du pont
(jeton changé) apparaît comme pont injoignable : ressaisir le jeton par
**Reconfigurer**.

Netvue Bridge propose alors les caméras à l'instance Frigate choisie avec
cette même adresse et ces identifiants : tout Frigate qui joint le pont sur le
LAN les lit. Avec le pont de la machine de HA (sans **Connexion au pont**), il
écrit `127.0.0.1`, que seul un Frigate sur le réseau de la machine du pont
peut lire ; pour un Frigate ailleurs, régler **Connexion au pont** comme
ci-dessus. Une caméra déjà proposée garde dans Frigate son ancienne source :
la corriger à la main.

### Variante : lecteur ou enregistreur sur une autre machine

Avec les mêmes réglages (`NETVUE_API_TOKEN_FILE` et
`--rtsp-listen 0.0.0.0:8554`), un NAS, VLC ou un autre Frigate lit les flux en
RTSP/TCP, sans relais go2rtc ni accès à l'API :

- HD : `rtsp://netvue:<mot de passe>@<IPv4 du pont>:8554/<nom du flux>` ;
- SD : le même chemin suivi de `_sd` (le nom du flux apparaît dans les
  diagnostics de la caméra).

Le mot de passe se calcule à partir du fichier de jeton :

```bash
printf 'netvue-bridge rtsp' | openssl dgst -sha256 -hmac "$(tr -d '[:space:]' < /chemin/du/jeton)" | awk '{print substr($NF, 1, 32)}'
```

Il donne la lecture des flux, pas l'administration du pont. Il est commun à
tous les lecteurs distants : pour le révoquer, changer le jeton du pont, puis
le ressaisir dans Home Assistant. Un lecteur qui ne demande pas le
backchannel ne prend pas le micro.

Exemples génériques, pour une caméra dont le flux s'appelle `front`. Sur la
machine du pont, l'adresse est `127.0.0.1`, sans identifiants ; ailleurs,
`netvue:<mot de passe>@<IPv4 du pont>`.

Frigate (la même caméra que celle que Netvue Bridge propose, validée en
réel) :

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

## 3. Installer Netvue Bridge avec HACS

1. **HACS → Intégrations → ⋮ → Dépôts personnalisés** : ajouter
   `https://github.com/mtx26/netvue-bridge`, catégorie **Intégration**.
2. Installer **Netvue Bridge**, puis redémarrer Home Assistant.

## 4. Configurer l'intégration

1. **Paramètres → Appareils et services → Ajouter une intégration → Netvue
   Bridge**. Une seule entrée **Netvue Bridge** peut exister.
2. Validez : l'intégration vérifie que le pont répond (sinon : « Pont Netvue
   injoignable »). La section **Connexion au pont** ne sert qu'à un pont sur
   une autre machine ; la section **Frigate** choisit l'instance Frigate qui
   reçoit les caméras (à faire après l'étape 6 si Frigate n'est pas encore
   installé). Les caméras déjà dans le pont apparaissent seules.
3. Pour le micro et la vidéo hors du domicile, voir
   [Accès distant](./acces-distant.md) : le relais se règle dans Home
   Assistant, pas dans Netvue.

## 5. Ajouter les caméras

Sur la page de l'intégration, cliquer **Ajouter une caméra**. Le formulaire
lance une recherche sur le LAN par le pont et liste les caméras trouvées qui
ne sont pas encore configurées ; on peut aussi taper l'IPv4 privée d'une
caméra. Donner un nom (par exemple « Entrée ») et valider : la session démarre
aussitôt.

Vérifier ensuite l'image de l'entité caméra, le capteur **Caméra indisponible**
(`off`) et le **Diagnostic caméra** (voir
[Utilisation dans Home Assistant](./home-assistant.md)).

## 6. Brancher Frigate

Frigate démarre sans caméra ni MQTT. Suivre sa
[mise en route](./frigate.md#mise-en-route) : broker MQTT, intégration MQTT de
HA, intégration Frigate, choix de cette instance dans Netvue Bridge (⋮ →
**Reconfigurer**, section **Frigate**) puis, au choix, alertes sur les
téléphones avec le blueprint BP2 de
[`mtx26/ha-blueprints`](https://github.com/mtx26/ha-blueprints).

## Mettre à jour

- **Pont et Frigate** : `latest` ne met pas à jour une stack déjà déployée.
  Dans Portainer, mettre à jour la stack en activant **Re-pull image**. Pour
  figer une version, donner à `NETVUE_BRIDGE_IMAGE` un tag `X.Y.Z` (ou le
  digest du résumé du workflow de publication).
- **Netvue Bridge** : mettre à jour dans HACS puis redémarrer Home Assistant.
- Mettre à jour la stack et l'intégration ensemble quand les notes de version
  le demandent, l'intégration d'abord. C'est le cas de la 0.24.0 :
  l'intégration 0.24.0 ne fait que lire un pont plus ancien (réparation
  **Pont Netvue à mettre à jour**), puis suit sa liste une fois le pont mis à
  jour. Dans l'autre ordre, l'intégration 0.23 retirerait du pont 0.24 les
  caméras ajoutées dans sa page web, et ne se rechargerait plus. Les flux RTSP
  et Frigate ne s'arrêtent pas.

### Sauvegarder et restaurer le pont

Les caméras (`cameras.json`) et l'administrateur de l'interface web
(`admin.json`) sont dans le volume du pont : `netvue-bridge-data` avec
Docker Compose, `<stack>_netvue-bridge-data` dans une stack Portainer
(`docker volume ls`). Le jeton d'API,
s'il est utilisé (pont sur une autre machine), est un secret Docker à
sauvegarder à part, hors Git.

Sauvegarde (étapes 1, 2 et 4) et restauration (étapes 1, 3 et 4) se font
séparément ; dans une stack, sur le nœud du pont (`NETVUE_NODE`), où se
trouve le volume.

1. Arrêter le pont : `docker compose stop`, ou dans une stack le service à
   0 (`docker service scale <stack>_netvue-bridge=0`), Swarm le relançant
   sinon.
2. Archiver le volume et vérifier que l'archive contient `cameras.json` (un
   nom de volume erroné crée un volume vide et une archive vide, sans
   erreur) :

   ```bash
   volume=netvue-bridge-data # <stack>_netvue-bridge-data dans une stack
   docker run --rm -v "$volume:/data:ro" -v "$PWD:/backup" busybox tar -C /data -cf /backup/netvue-bridge-data.tar .
   tar -tf netvue-bridge-data.tar | grep cameras.json
   ```

3. Restaurer, dans un volume neuf ou vide, avant de démarrer le pont :

   ```bash
   docker run --rm -v "$volume:/data" -v "$PWD:/backup:ro" busybox tar -C /data -xpf /backup/netvue-bridge-data.tar
   ```

4. Relancer le pont (`docker compose start`, ou le service à 1).

Le pont relancé retrouve ses caméras, leurs noms et l'administrateur, sans
doublon, et enregistre de nouveau ses changements (`scripts/restore-check.sh`,
essai isolé avec les réglages de l'exemple public et deux caméras simulées).
Home Assistant se sauvegarde par sa propre fonction de sauvegarde, qui inclut
l'application HA OS.

### Passage de Netvue Local à Netvue Bridge (0.22.0)

Depuis la 0.22.0, l'intégration s'appelle **Netvue Bridge** et son domaine
`netvue_bridge` (dossier `custom_components/netvue_bridge`). Le dépôt
`mtx26/netvue-ha` est devenu `mtx26/netvue-bridge` (l'ancienne adresse
redirige) et l'image reste `ghcr.io/mtx26/netvue-bridge-go`. Le passage est
**définitif** : aucun retour vers Netvue Local.

1. Faire une sauvegarde de Home Assistant.
2. Installer la nouvelle version, puis redémarrer Home Assistant. Le
   Marketplace de HA 2026.12 refuse la mise à jour (« changed its domain from
   netvue_local to netvue_bridge, uninstall it and install it again », constaté
   le 14/12, #24) : **désinstaller** l'ancienne version, puis installer
   Netvue Bridge (au besoin, ajouter `https://github.com/mtx26/netvue-bridge`
   comme dépôt personnalisé, catégorie **Intégration**). Désinstaller retire
   le code, pas l'entrée : **ne jamais supprimer l'entrée Netvue Local**, ses
   appareils ni ses entités, la migration les reprend. Lors de l'essai réel,
   l'entrée a disparu pendant cette manipulation sans cause établie : d'où la
   sauvegarde de l'étape 1, à restaurer si l'entrée n'est plus là.
3. **Paramètres → Appareils et services → Ajouter une intégration → Netvue
   Bridge** : l'assistant trouve l'entrée Netvue Local et propose de la
   migrer. Il reprend l'entrée, les caméras, les appareils et leurs noms, les
   `entity_id` et leurs réglages (ni la clé TURN, retirée en 0.24.0, ni les
   options d'alertes ne sont reprises : voir [Frigate](./frigate.md#alertes-sur-les-téléphones)). Automatisations, tableaux de bord et historique continuent de
   fonctionner ; les sessions du pont et les flux lus par Frigate ne
   s'arrêtent pas.
4. Après la migration, supprimer le dossier `custom_components/netvue_local`
   : il laisserait ajouter une entrée Netvue Local vide.

Une copie de l'ancienne entrée, de ses appareils et de ses entités est gardée
dans `.storage/netvue_bridge.migration` (lisible par Home Assistant seul).
Elle peut contenir une ancienne clé TURN : la supprimer une fois la migration
terminée.
Si la migration s'interrompt, Netvue Bridge la reprend à chaque démarrage, sans
doublon ; les entités et appareils restent tous rattachés à l'une ou l'autre
entrée.

Cas particuliers :

- **Entrée antérieure à Netvue Local 0.6** (une entrée par caméra) : mettre
  d'abord Netvue Local à jour en 0.21.0, qui la convertit, puis migrer.
- **Entrée Netvue Bridge déjà créée à côté de Netvue Local**, ou entrée
  Netvue Local ajoutée après la migration : rien n'est déplacé et une
  réparation le signale. Supprimer l'entrée en trop (Netvue Bridge pour
  migrer ensuite, ou l'entrée Netvue Local vide).
- Redémarrée avec l'ancien dossier avant la fin d'une migration interrompue,
  l'ancienne version recrée les entités déjà déplacées (`camera.garage_2`…) :
  la reprise les supprime. Si une autre entrée utilise un identifiant, la
  migration s'arrête avant tout déplacement et l'entrée Netvue Bridge liste
  les entités en cause, chacune suivie entre parenthèses de celle qui occupe
  déjà son identifiant : supprimer celle entre parenthèses, puis recharger
  Netvue Bridge.
- Automatisations qui citent le domaine `netvue_local` (rare : l'intégration
  n'a ni service ni déclencheur d'appareil) : remplacer par `netvue_bridge`,
  par exemple un filtre de journal `custom_components.netvue_local`.

Une fois l'ancienne version désinstallée, Home Assistant peut afficher une
réparation « intégration introuvable » pour `netvue_local` : **ne pas**
utiliser son bouton de suppression des anciennes configurations, qui efface
l'entrée, ses appareils et ses entités (cause possible, non vérifiée, de la
disparition observée). Ajouter Netvue Bridge : la migration reprend l'entrée
et retire cette réparation.

## Versions et vérification

Le [workflow CI](../.github/workflows/ci.yml) teste le Go et l'intégration HA
avant toute publication de `ghcr.io/mtx26/netvue-bridge-go` (amd64 et arm64).
Il y a deux canaux.

| Canal | Déclencheur | Tags d'image | Version du pont (`/api/v1/status`) | Netvue Bridge (HACS) |
|---|---|---|---|---|
| **Stable** | Tag `vX.Y.Z` sur un commit de `main`, égal à la version du manifeste | `X.Y.Z`, et `latest` s'il n'existe pas de version plus haute | `X.Y.Z` | Release GitHub `vX.Y.Z`, créée par la CI après l'image |
| **Développement** | Push sur `main` | `edge`, `sha-<commit>` | `<commit>` | Branche par défaut, si HACS est réglé dessus |

Une PR ou un échec des tests ne publient rien. Un tag invalide non plus, et
son exécution CI échoue.

Pour **livrer** une version :

1. Monter la version du manifeste sur `main`, et celle de l'application HA OS
   (`deployment/home-assistant-app/netvue_bridge/config.yaml`, vérifiée par
   un test).
2. Pousser le tag `vX.Y.Z`.

La CI publie alors l'image et la release.

**Compatibilité** : le pont et l'intégration de la même version `X.Y.Z`. Un
pont plus récent fonctionne aussi, sauf avec Netvue Local 0.21.0, qui retire
en silence du pont les caméras ajoutées par son interface web : migrer
l'intégration avant de mettre le pont à jour (ou de passer sur `edge`). Un pont plus ancien que l'intégration
déclenche la réparation « pont trop ancien » (révision du pont).

**Transition** : avant le canal stable, `latest` suivait `main`. Une
installation sur `latest` garde la dernière image de `main` jusqu'à la
première release, puis suit les versions stables. Pour rester sur le canal
de développement, donner `…:edge` à `NETVUE_BRIDGE_IMAGE`.

**Revenir à une version** :

- Pont :
  - `NETVUE_BRIDGE_IMAGE=ghcr.io/mtx26/netvue-bridge-go:X.Y.Z` ;
  - pour une version antérieure au canal stable : `…:sha-<commit>` d'un
    commit poussé sur `main` dont la CI a réussi (vérifier sur GHCR) ;
  - puis mettre à jour la stack.
- Intégration : dans HACS, **Retélécharger** et choisir la version, puis
  redémarrer HA.
- Un tag `X.Y.Z` désigne une version, mais seul le digest (`@sha256:…`) fige
  exactement une image.
- Avant de déployer, vérifier la version d'une image téléchargée
  (`docker pull`). Ce label est posé par la CI à partir de la première
  release stable :

  ```sh
  docker image inspect --format '{{index .Config.Labels "org.opencontainers.image.version"}}' <image>
  ```

Pour vérifier le rendu de la stack sans rien déployer, depuis la racine du
dépôt :

```sh
NETVUE_NODE=validation-node \
NETVUE_SOURCE=192.0.2.10 \
docker stack config -c deployment/go-stack.yaml
```

Cette commande vérifie l'interpolation, pas l'accès au registre ni le
démarrage des services.

## Migration depuis l'ancienne stack (avant la phase 73)

À ne lire que si la stack contenait encore MediaMTX ou l'IA maison.

- Mettre à jour ensemble la stack et l'intégration : l'ancienne intégration
  appelle des routes WebRTC, IA et d'enregistrement que le pont n'a plus.
- Portainer ne supprime pas les services retirés du fichier : cocher **Prune
  services** au déploiement, ou supprimer à la main `mediamtx`,
  `recordings-init`, `protected-recordings-init`, `netvue-ai` et
  `netvue-ai-init`. Sinon l'ancien MediaMTX garde le port 8554 et le pont ne
  démarre pas (il attend jusqu'à 30 s que le port se libère).
- Les anciens volumes restent sur le nœud : `recordings` (enregistrements
  maison et ancien fichier `.netvue-settings.json`, qui contient le jeton TURN
  en clair), `recordings-protected` et `netvue-ai-config`. Les supprimer efface
  définitivement ces données : récupérer d'abord les vidéos à garder. Si
  `recordings` est gardé, supprimer cette clé TURN dans Cloudflare.
- Retirer des tableaux de bord les cartes `custom:netvue-*`, qui n'existent
  plus, et les remplacer par des cartes caméra de HA. Les automatisations qui
  utilisaient les déclencheurs ou événements IA de Netvue Bridge sont à refaire
  avec Frigate.

## Voir aussi

- [Utilisation dans Home Assistant](./home-assistant.md)
- [Accès distant](./acces-distant.md)
- [Frigate](./frigate.md)
- [Dépannage](./depannage.md)
