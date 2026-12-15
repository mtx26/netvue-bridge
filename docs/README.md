# Wiki Netvue Bridge

Accueil de la documentation : par où commencer selon ce que vous voulez
faire. **Netvue Bridge** rend des caméras Netvue (Vigil) utilisables
localement, sans cloud, dans Home Assistant et Frigate.

## Utilisateur

Dans l'ordre de lecture :

| Page | Pour… |
|---|---|
| [Installation](./installation.md) | Déployer le pont (stack Portainer, Docker Compose ou application HA OS), installer Netvue Bridge par le Marketplace, ajouter les caméras, mettre à jour, sauvegarder |
| [Réseau et sécurité](./reseau-et-securite.md) | Qui peut joindre le pont ; pont ou lecteurs sur une autre machine (jeton, mot de passe RTSP) |
| [Utilisation dans Home Assistant](./home-assistant.md) | Gérer les caméras, comprendre les entités et le diagnostic, regarder et parler, créer une alerte |
| [Frigate](./frigate.md) | Détection d'objets, enregistrement et relecture ; alertes sur les téléphones avec le blueprint BP2 de [`mtx26/ha-blueprints`](https://github.com/mtx26/ha-blueprints) |
| [Descriptions par IA](./frigate-ia.md) | Facultatif : faire décrire les objets par une IA dans Frigate (locale ou distante), réponse JSON lue par les blueprints |
| [Accès distant](./acces-distant.md) | Micro et vidéo hors du domicile : relais réglé dans Home Assistant |
| [Dépannage](./depannage.md) | Trouver la cause d'un problème à partir du symptôme, lire les journaux |
| [Migration depuis Netvue Local](./migration-netvue-local.md) | Passer de l'ancienne intégration Netvue Local à Netvue Bridge |
| [Enregistreurs et autres logiciels](./enregistreurs.md) | Agent DVR, ZoneMinder, Shinobi, motionEye, Scrypted, go2rtc, MediaMTX, VLC : réglages éprouvés et limites |
| [English guide](./en/README.md) | Installation paths, remote readers, generative AI choices and licence, in English |

## Développeur

| Page | Pour… |
|---|---|
| [Fonctionnement](./fonctionnement.md) | Comprendre l'architecture, le cycle de vie d'une caméra, la vidéo, le son et le micro, la sécurité |
| [Pont Go](./bridge.md) | Référence : commandes, options, variables, ports, API HTTP et validation, interface web, serveur RTSP, limites vidéo |
| [Tests et développement](./testing.md) | Compiler, lancer les tests Go et HA (y compris avec Docker), simulateur, CI, versions et livraison |
| [Migration depuis Netvue Local](./migration-netvue-local.md#référence-développeur) | Déroulement de la migration, inventaire des réglages déplacés et de leur ancien emplacement |
| [Compatibilité](./compatibility.md) | Logiciels qui lisent, enregistrent ou exploitent les flux, et niveau de preuve |
| [Roadmap](./roadmap.md) | Ce qui est fait, testé, validé en réel ou à faire |
| [Schémas UML](../uml/README.md) | Diagrammes d'architecture et de séquence |
| [AGENTS.md](../AGENTS.md) | Règles de contribution communes |

Les rapports détaillés de chaque phase sont dans [findings/](../findings/).

## Référence protocole

| Page | Contenu |
|---|---|
| [Protocole LAN Netvue](./netvue-protocol.md) | Faits établis, preuves et limites du protocole |
| [Spécification du client LAN](./netvue-lan-client-spec.md) | De quoi reconstruire un client : enveloppe, découverte, login, LIVE, médias, micro |
| [Commandes par fonction](./netvue-commands.md) | Ce qui marche en LAN, ce qui exige le cloud, preuves et essais à autoriser ([#19](https://github.com/mtx26/netvue-bridge/issues/19)) |
| [Cloud Netvue et mise en service](./netvue-cloud.md) | Mise en service, API REST et AWS IoT de l'application, pour s'en passer ([#58](https://github.com/mtx26/netvue-bridge/issues/58)) |
| [Connexions et reconnexions](./netvue-connections-and-reconnection.md) | Délais, chien de garde, reconnexions |
| [Observations historiques](./observations.md) | Constats initiaux sur les caméras et pistes non démontrées |

Ces pages étiquettent chaque fait : **APK** (confirmé par l'analyse de
l'application), **Réel** (observé sur une caméra réelle), **Go** (choix de
l'implémentation) ou **Hypothèse** (non vérifié). La matrice de
[compatibilité](./compatibility.md#niveaux-de-preuve) emploie ses propres
niveaux pour les logiciels tiers (`réel`, `isolé`, `auto`, `doc`, `partiel`,
`incompatible`, `non testé`).

## Glossaire

| Terme | Sens |
|---|---|
| Pont | Le programme Go `netvue-bridge`, seul à parler le protocole Netvue ; il sert chaque caméra en RTSP comme une caméra IP |
| Session | Connexion supervisée du pont à une caméra (découverte, login, LIVE) ; deux par caméra en HD (flux principal et sous-flux `_sd`), une seule en SD |
| LIVE | Demande de flux en direct à la caméra (commande Netvue `Q=3`) |
| IDR, SPS/PPS | Image complète H.264 et ses paramètres, nécessaires pour commencer à lire un flux |
| `A=11` | Erreur renvoyée par la caméra, le plus souvent sa limite de sessions |
| Flux principal | `rtsp://127.0.0.1:8554/netvue_…` : 1080p, son, micro |
| Sous-flux `_sd` | `…_sd` : 360p sans son, lu par Frigate pour la détection |
| Backchannel | Voie retour RTSP (norme ONVIF) par laquelle un lecteur envoie le micro à la caméra |
| go2rtc | Serveur média intégré à Home Assistant (et à Frigate) qui lit le RTSP et le sert au navigateur en WebRTC |
| TURN | Relais réseau, réglé dans Home Assistant, qui transporte le média WebRTC quand le navigateur ne peut pas joindre directement le serveur |
| Frigate | NVR open source : détection d'objets, enregistrement, relecture |
| Entrée Netvue Bridge | L'unique entrée de configuration de l'intégration dans HA ; chaque caméra en est une sous-entrée |
| Nœud, stack | Machine Docker Swarm, et ensemble de services déployé par Portainer |
| Jeton d'API | Secret du pont (`NETVUE_API_TOKEN_FILE`), obligatoire hors de la boucle locale |
| Marketplace | Boutique d'intégrations de Home Assistant (ex-HACS), qui suit les versions publiées sur GitHub |
