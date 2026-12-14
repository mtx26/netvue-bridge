# Wiki Netvue Bridge

Accueil de la documentation : par où commencer selon ce que vous voulez
faire. **Netvue Bridge** rend des caméras Netvue (Vigil) utilisables
localement, sans cloud, dans Home Assistant et Frigate.

## Utilisateur

| Page | Pour… |
|---|---|
| [Installation](./installation.md) | Déployer la stack Portainer, installer Netvue Bridge par HACS, ajouter les caméras, mettre à jour |
| [Utilisation dans Home Assistant](./home-assistant.md) | Gérer les caméras, comprendre les entités et le diagnostic, regarder et parler, créer une alerte |
| [Accès distant](./acces-distant.md) | Micro et vidéo hors du domicile : relais réglé dans Home Assistant |
| [Frigate](./frigate.md) | Détection d'objets, enregistrement et relecture ; alertes sur les téléphones avec le blueprint BP2 de [`mtx26/ha-blueprints`](https://github.com/mtx26/ha-blueprints) |
| [Enregistreurs et autres logiciels](./enregistreurs.md) | Agent DVR, ZoneMinder, Shinobi, motionEye, Scrypted, go2rtc, MediaMTX, VLC : réglages éprouvés et limites |
| [Dépannage](./depannage.md) | Trouver la cause d'un problème à partir du symptôme, lire les journaux |
| [English guide](./en/README.md) | Installation paths, generative AI choices and licence, in English |

## Développeur

| Page | Pour… |
|---|---|
| [Fonctionnement](./fonctionnement.md) | Comprendre l'architecture, le cycle de vie d'une caméra, la vidéo, le son et le micro, la sécurité |
| [Pont Go](./bridge.md) | Commandes `serve`/`run`/`test`, API HTTP, serveur RTSP, limites vidéo |
| [Tests et développement](./testing.md) | Compiler, lancer les tests Go et HA (y compris avec Docker), simulateur, CI |
| [Migration des réglages](./migration.md) | Où vit chaque réglage, où il ira, comment revenir en arrière |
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
| [Commandes par fonction](./netvue-commands.md) | Ce qui marche en LAN, ce qui exige le cloud, preuves et essais à autoriser (#19) |
| [Connexions et reconnexions](./netvue-connections-and-reconnection.md) | Délais, chien de garde, reconnexions |
| [Observations historiques](./observations.md) | Constats initiaux sur les caméras et pistes non démontrées |

Ces pages distinguent ce qui est confirmé par l'analyse de l'application,
observé sur une caméra réelle, choisi par l'implémentation Go ou seulement
supposé.

## Glossaire

| Terme | Sens |
|---|---|
| Pont | Le programme Go `netvue-bridge`, seul à parler le protocole Netvue ; il sert chaque caméra en RTSP comme une caméra IP |
| Session | Connexion supervisée du pont à une caméra (découverte, login, LIVE) ; chaque caméra en a deux |
| Flux principal | `rtsp://127.0.0.1:8554/netvue_…` : 1080p, son, micro |
| Sous-flux `_sd` | `…_sd` : 360p sans son, lu par Frigate pour la détection |
| Backchannel | Voie retour RTSP (norme ONVIF) par laquelle un lecteur envoie le micro à la caméra |
| go2rtc | Serveur média intégré à Home Assistant (et à Frigate) qui lit le RTSP et le sert au navigateur en WebRTC |
| TURN | Relais réseau, réglé dans Home Assistant, qui transporte le média WebRTC quand le navigateur ne peut pas joindre directement le serveur |
| Frigate | NVR open source : détection d'objets, enregistrement, relecture |
| Entrée Netvue Bridge | L'unique entrée de configuration de l'intégration dans HA ; chaque caméra en est une sous-entrée |
