# Netvue Bridge

*English: [guide](docs/en/README.md).*

Utiliser des caméras **Netvue** (Vigil) en local, sans cloud : direct, son,
micro, détection et enregistrement.

```text
Caméras Netvue ──(LAN, protocole Netvue)──► Pont Go netvue-bridge
                                             │ liste des caméras (référence), page web
                                             │ API  127.0.0.1:8765 ◄──► intégration HA (facultative)
                                             │ RTSP 127.0.0.1:8554 /<flux> (1080p + son + micro), /<flux>_sd (360p)
                  ┌──────────────────────────┼──────────────────────────┐
                  ▼                          ▼                          ▼
     Frigate (détection,        Home Assistant via son go2rtc     Autres lecteurs RTSP
     enregistrement, relecture)  (direct, micro)                  (VLC, NVR, go2rtc…)
```

**Le pont suffit seul.** On y ajoute les caméras dans sa page web, puis on
lit leurs flux `rtsp://<hôte>:8554/<flux>` et `…/<flux>_sd` dans Frigate,
go2rtc, VLC, un NVR ou tout autre lecteur RTSP. Home Assistant n'est pas
obligatoire.

**L'intégration Home Assistant est facultative.** Elle ajoute les caméras dans
HA (direct, micro, diagnostics) et pilote le pont par-dessus : la liste est
synchronisée dans les deux sens, avec un seul nom par caméra. Hors du
domicile, le relais se règle dans HA ([accès distant](docs/acces-distant.md)).
Les alertes sur les téléphones viennent du blueprint BP2 de
[`mtx26/ha-blueprints`](https://github.com/mtx26/ha-blueprints).

## Démarrage rapide

1. Dans Portainer, déployer [deployment/go-stack.yaml](deployment/go-stack.yaml)
   avec `NETVUE_NODE` (nœud de HA) et `NETVUE_SOURCE` (IPv4 LAN du nœud).
   Sans Swarm : le pont seul avec Docker Compose ; sur Home Assistant OS :
   l'application Netvue Bridge ([Installation](docs/installation.md#2-déployer-le-pont)).
2. Ouvrir la page web du pont, `http://127.0.0.1:8765/` sur son hôte, et
   ajouter les caméras ([pont seul](docs/bridge.md#interface-web)).
3. Avec Home Assistant : dans le Marketplace (ex-HACS), ajouter le dépôt
   personnalisé `https://github.com/mtx26/netvue-bridge` (catégorie
   Intégration), installer
   **Netvue Bridge**, redémarrer HA, puis ajouter l'intégration :

   [![Ajouter l'intégration](https://my.home-assistant.io/badges/config_flow_start.svg)](https://my.home-assistant.io/redirect/config_flow_start/?domain=netvue_bridge)

   Les caméras du pont y apparaissent seules ; **Ajouter une caméra** en
   ajoute d'autres, au pont aussi.

Guide détaillé : [Installation](docs/installation.md).

## Documentation

Tout est dans le **[wiki](docs/README.md)** : installation, utilisation dans
Home Assistant, réseau et sécurité, accès distant, Frigate, dépannage,
fonctionnement, pont Go, tests et protocole.

## Licence

[MIT](LICENSE) : réutilisation libre, y compris commerciale, en conservant la
mention de copyright et la licence. Les composants tiers gardent leur licence
(bibliothèques Go MIT ou BSD, FFmpeg de l'image sous LGPL 2.1+, base Debian avec ses licences, Home
Assistant, Frigate et go2rtc à part) : détail dans le
[guide anglais](docs/en/README.md#licence).

## Sécurité

Par défaut, l'API et le RTSP du pont écoutent sur `127.0.0.1` sans
authentification ; hors de la boucle locale, ils exigent un jeton
([Réseau et sécurité](docs/reseau-et-securite.md)).
Le protocole Netvue observé n'est pas chiffré : utiliser un LAN de confiance
et ne jamais exposer ces ports. Les tests synthétiques ne prouvent ni la
compatibilité avec tous les modèles ni la stabilité prolongée.
