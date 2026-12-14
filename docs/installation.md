# Installation

Cette page installe la chaîne dans l'ordre : le pont (avec ou sans Frigate),
l'intégration Home Assistant **Netvue Bridge**, puis les caméras. Compter une
quinzaine de minutes.

## 1. Prérequis

- Une machine Linux (amd64 ou arm64) sur le LAN des caméras, avec Docker, ou
  Home Assistant OS.
- Home Assistant **2026.11** ou plus, avec go2rtc actif (c'est le cas avec
  `default_config:`), sur la même machine que le pont : il lit le pont sur
  `127.0.0.1`. Pour un pont sur une autre machine, voir
  [Réseau et sécurité](./reseau-et-securite.md).
- Ports locaux libres sur cette machine : `8554` (RTSP du pont) et `8765`
  (API du pont), plus ceux de Frigate s'il est installé (voir
  [Frigate](./frigate.md#configuration-de-départ)).

Aucun compte Netvue ni mot de passe caméra n'est demandé : le pont utilise la
clé que la caméra annonce sur le LAN.

## 2. Déployer le pont

Trois façons, selon la machine :

| Installation | Contenu | Pour |
|---|---|---|
| [Stack Portainer](#stack-portainer) | Pont et Frigate | Un nœud Docker Swarm géré par Portainer, qui exécute aussi HA en réseau host |
| [Pont seul (Docker Compose)](#variante--le-pont-seul-docker-compose) | Pont | Docker sans Swarm, avec ou sans HA |
| [Application HA OS](#variante--home-assistant-os-application) | Pont | Home Assistant OS, sans serveur Docker séparé ; sans Frigate |

### Stack Portainer

1. **Swarm → Stacks → Add stack → Web editor**, coller le contenu de
   [deployment/go-stack.yaml](../deployment/go-stack.yaml).
2. Renseigner les variables :

   | Variable | Valeur |
   |---|---|
   | `NETVUE_NODE` | Nom du nœud Swarm qui héberge HA (visible dans Portainer) |
   | `NETVUE_SOURCE` | IPv4 LAN de ce nœud (`ip -4 address` sur le serveur), par exemple `192.168.1.10` |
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
NETVUE_SOURCE=192.168.1.10 docker compose -f deployment/compose.yaml up -d
```

Dans Portainer, le même fichier se déploie comme stack d'un environnement
Docker autonome (**Stacks → Add stack**). Le pont est en réseau host
(découverte des caméras par diffusion LAN) ; API et RTSP restent sur
`127.0.0.1`. Les caméras sont gardées dans le volume nommé
`netvue-bridge-data` et reviennent quand le conteneur est recréé. Le pont est
relancé s'il s'arrête ; un pont bloqué apparaît `unhealthy` dans `docker ps`
et Portainer (seul Swarm le remplace).

Les caméras s'ajoutent et se regardent dans l'[interface web](./bridge.md#interface-web)
du pont, `http://127.0.0.1:8765/` sur sa machine (un tunnel SSH
`ssh -L 8765:127.0.0.1:8765 <serveur>` y mène depuis un autre poste). La
première visite crée le compte administrateur.

### Variante : Home Assistant OS (application)

Sur Home Assistant OS, le pont s'installe comme application :

1. **Paramètres → Applications → Boutique**, menu **⋮ → Dépôts** :
   ajouter `https://github.com/mtx26/netvue-bridge`.
2. Installer **Netvue Bridge**. Dans **Configuration**, régler `source` sur
   l'IPv4 de la machine HA sur le LAN des caméras, puis démarrer.
3. Installer l'intégration ([étape 3](#3-installer-lintégration-netvue-bridge)) :
   l'URL par défaut du pont, `http://127.0.0.1:8765`, convient, sans jeton.

Limites :

- Les ports 8554 (RTSP) et 8765 (API) de l'hôte doivent être libres, par
  exemple sans application go2rtc qui les occupe. Le go2rtc intégré à HA
  utilise 18554 et ne gêne pas.
- L'application est sur le réseau de l'hôte (diffusion UDP de la
  découverte). API et RTSP n'écoutent que `127.0.0.1`, sans jeton : HA
  lui-même, les services de HA OS et les applications en réseau hôte, y
  compris celles d'un dépôt tiers, peuvent les appeler.
- L'application Frigate n'est pas sur le réseau de l'hôte et ne peut pas lire
  `127.0.0.1` : cette combinaison n'est pas prise en charge.
- L'[interface web](./bridge.md#interface-web) du pont n'est pas proposée :
  sans ingress, elle n'est joignable que depuis l'hôte.
- Si un pont tourne déjà sur une autre machine, ne pas installer
  l'application : Netvue Bridge ne se connecte qu'à un pont, à régler dans
  **Connexion au pont** ([Réseau et sécurité](./reseau-et-securite.md#pont-sur-une-autre-machine-que-home-assistant)).

Les caméras sont gardées dans le dossier de l'application : elles survivent
aux redémarrages et aux mises à jour, et une sauvegarde HA les inclut. Le
pont tourne avec son propre utilisateur ; le script de démarrage n'est root
que le temps de lui donner le dossier `/data`, que le Supervisor crée en
root.

## 3. Installer l'intégration Netvue Bridge

Home Assistant installe l'intégration par son **Marketplace** (ex-HACS), qui
suit les versions publiées sur GitHub :

1. Dans le Marketplace, menu **⋮ → Dépôts personnalisés** : ajouter
   `https://github.com/mtx26/netvue-bridge`, catégorie **Intégration**.
2. Installer **Netvue Bridge**, puis redémarrer Home Assistant.

## 4. Configurer l'intégration

1. **Paramètres → Appareils et services → Ajouter une intégration → Netvue
   Bridge**. Une seule entrée **Netvue Bridge** peut exister.
2. Valider : l'intégration vérifie que le pont répond (sinon : « Pont Netvue
   injoignable »). La section **Connexion au pont** ne sert qu'à un pont sur
   une autre machine ; la section **Frigate** choisit l'instance Frigate qui
   reçoit les caméras (à faire après l'étape 6 si Frigate n'est pas encore
   installé). Les caméras déjà dans le pont apparaissent seules.
3. Pour le micro et la vidéo hors du domicile, voir
   [Accès distant](./acces-distant.md) : le relais se règle dans Home
   Assistant, pas dans Netvue Bridge.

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

Avec la stack Portainer, Frigate démarre sans caméra ni MQTT. Suivre sa
[mise en route](./frigate.md#mise-en-route) : broker MQTT, intégration MQTT de
HA, intégration Frigate, choix de cette instance dans Netvue Bridge (⋮ →
**Reconfigurer**, section **Frigate**), puis, au choix, alertes sur les
téléphones avec le blueprint BP2 de
[`mtx26/ha-blueprints`](https://github.com/mtx26/ha-blueprints).

## Mettre à jour

Le pont et l'intégration vont ensemble, à la même version `X.Y.Z`. **Mettre
à jour l'intégration d'abord, puis le pont.** Une intégration plus récente
que le pont ne fait que le lire, avec la réparation **Pont Netvue à mettre à
jour**, jusqu'à la mise à jour du pont ; les flux RTSP et Frigate ne
s'arrêtent pas. Dans l'autre ordre, une intégration antérieure à 0.24.0,
Netvue Local comprise, retire en silence d'un pont 0.24.0 ou plus les caméras
ajoutées par sa page web.

1. **Intégration** : le Marketplace propose chaque version publiée ; mettre
   à jour, puis redémarrer Home Assistant.
2. **Pont**, selon l'installation :
   - **Stack Portainer** (pont et Frigate) : `latest` ne met pas à jour une
     stack déjà déployée. Mettre à jour la stack en activant **Re-pull
     image**.
   - **Pont seul (Docker Compose)** :
     `docker compose -f deployment/compose.yaml pull && docker compose -f deployment/compose.yaml up -d`.
   - **Application HA OS** : **Paramètres → Applications → Netvue Bridge →
     Mettre à jour**, proposé une fois la nouvelle version publiée.

Une version peut demander une étape de plus : voir les
[notes par version](./testing.md#notes-par-version).

### Canaux et retour arrière

| Canal | Images | Intégration |
|---|---|---|
| **Stable** | `X.Y.Z`, et `latest` pour la plus haute | Version publiée (release GitHub `vX.Y.Z`), proposée par le Marketplace |
| **Développement** | `edge`, `sha-<commit>` : chaque commit de `main` | Branche par défaut, si le Marketplace est réglé dessus |

- Figer ou revenir à une version du pont :
  `NETVUE_BRIDGE_IMAGE=ghcr.io/mtx26/netvue-bridge-go:X.Y.Z`, puis mettre à
  jour la stack. Un tag `X.Y.Z` désigne une version ; seul le digest
  (`@sha256:…`) fige exactement une image.
- Revenir à une version de l'intégration : dans le Marketplace,
  **Retélécharger** et choisir la version, puis redémarrer HA. Une fois
  migrée depuis Netvue Local, l'intégration ne peut pas revenir avant 0.22.0.
- Suivre le canal de développement : `NETVUE_BRIDGE_IMAGE=…:edge`.

Publication des versions et vérification d'une image :
[Versions et vérification](./testing.md#versions-et-vérification).

## Sauvegarder et restaurer le pont

Les caméras (`cameras.json`) et l'administrateur de l'interface web
(`admin.json`) sont dans le volume du pont : `netvue-bridge-data` avec
Docker Compose, `<stack>_netvue-bridge-data` dans une stack Portainer
(`docker volume ls`). Le jeton d'API, s'il est utilisé (pont sur une autre
machine), est un secret Docker à sauvegarder à part, hors Git.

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

## Depuis Netvue Local

L'intégration s'appelait **Netvue Local** (domaine `netvue_local`) jusqu'à
0.21.0. Le passage à Netvue Bridge est définitif et demande une
désinstallation : suivre la
[procédure de migration](./migration-netvue-local.md#procédure).

## Migration depuis l'ancienne stack (avant 0.4.0)

À ne lire que si la stack contenait encore MediaMTX ou l'IA maison (versions
antérieures à 0.4.0).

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
  utilisaient les déclencheurs ou événements IA de l'intégration sont à
  refaire avec Frigate.

## Voir aussi

- [Utilisation dans Home Assistant](./home-assistant.md)
- [Réseau et sécurité](./reseau-et-securite.md)
- [Accès distant](./acces-distant.md)
- [Frigate](./frigate.md)
- [Dépannage](./depannage.md)
