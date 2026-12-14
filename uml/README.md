# Schémas UML du pont Netvue

Ces schémas décrivent l'architecture active : le pont Go, référence des
caméras, qui sert leurs flux comme une caméra RTSP standard, et tout ce qui
s'y connecte : Home Assistant (facultatif, go2rtc intégré, liaison Frigate),
Frigate, les relais (go2rtc, MediaMTX), les lecteurs, NVR et écosystèmes.
L'ancien schéma WebRTC du pont est dans
[`archive/webrtc-talk/uml/`](https://github.com/mtx26/netvue-bridge/tree/v0.22.0/archive/webrtc-talk/uml/) (tag `v0.22.0`). Les versions et bibliothèques indiquées sont celles
du dépôt. Les diagrammes décrivent le code présent ; le niveau de preuve de
chaque connexion est dans [docs/compatibility.md](../docs/compatibility.md).

## Diagrammes

| Fichier | Ce qu'il montre |
|---|---|
| [01-architecture.puml](./01-architecture.puml) | Pont Go (liste des caméras, page web, serveur RTSP, backchannel micro) et toutes ses connexions : HA (go2rtc, Cloudflare TURN, liaison Frigate), Frigate et son go2rtc, relais go2rtc et MediaMTX, lecteurs, NVR, Scrypted et domotiques ; trait plein = éprouvé, pointillé = documentation ou repli. |
| [02-session-camera.puml](./02-session-camera.puml) | Session Netvue, contrôles du protocole, service RTSP par le pont et supervision. |
| [03-cycle-home-assistant.puml](./03-cycle-home-assistant.puml) | Configuration, suivi de la liste du pont dans les deux sens, suivi d'adresse, liaison Frigate facultative, retrait. |

Les fichiers `.puml` peuvent être ouverts avec un visualiseur PlantUML ou une
extension PlantUML pour VS Code. Rendu vérifié hors réseau :

```bash
docker run --rm --network none -v "$PWD/uml:/data" -w /data plantuml/plantuml -tsvg -failfast2 -o /tmp *.puml
```

Les tests qui couvrent ces composants et les
commandes de validation sont répertoriés dans [docs/testing.md](../docs/testing.md).
En particulier, les tests unitaires et synthétiques ne sont pas une validation
en conditions réelles ; l'état connu est suivi dans
[docs/roadmap.md](../docs/roadmap.md).

## Repères dans le code

- Démarrage et validation des commandes : `cmd/netvue-bridge/main.go`
- API HTTP, cycle de vie et superviseur multi-caméra : `internal/manager/`
- Découverte, protocole, session, vidéo, audio et supervision : `internal/netvue/`
- Configuration, client HTTP et coordinator Home Assistant : `custom_components/netvue_bridge/`
- Tests Go : `internal/`, `cmd/` et `tests/e2e/`
- Tests Home Assistant : `tests/ha/` et `tests/test_home_assistant_*.py`
