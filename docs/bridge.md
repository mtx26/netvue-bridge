# Pont Netvue Go

Référence du programme `netvue-bridge` : commandes, options, ports, API HTTP,
interface web, serveur RTSP et limites vidéo. Pour l'installer, voir
[Installation](./installation.md) ; pour comprendre son rôle,
[Fonctionnement](./fonctionnement.md).

## Compiler et tester

Go 1.26+, depuis la racine :

```sh
go build ./cmd/netvue-bridge
go test ./...
```

Stratégie de tests complète : [Tests et développement](./testing.md). Aucun
test ne doit recevoir l'adresse d'une caméra réelle.

## Commandes

| Commande | Usage |
|---|---|
| `serve` | Production : API HTTP, page web, serveur RTSP ; par caméra, deux sessions en qualité `hd`, une en `sd` |
| `run` | Une caméra supervisée jusqu'à Ctrl+C ou SIGTERM, servie à l'adresse `--rtsp` |
| `test` | Session bornée par `--duration` |
| `healthcheck` | Contrôle de santé de l'image ([détail](#version-et-contrôle-de-santé)) |

```text
netvue-bridge serve --source 192.168.1.10 --listen 127.0.0.1:8765
netvue-bridge test --source 192.168.1.10 --camera 192.168.1.20 \
  --rtsp rtsp://127.0.0.1:8560/netvue_test --duration 15s
netvue-bridge run --source 192.168.1.10 --camera 192.168.1.20 \
  --rtsp rtsp://127.0.0.1:8560/netvue_test
```

- `test` et `run` contactent une **caméra réelle** : à n'utiliser
  qu'avec autorisation, jamais en parallèle d'un `serve` qui gère la même
  caméra, et sur un autre port que 8554.
- La durée de `test` inclut découverte, authentification et publication ; la
  première image vidéo doit arriver dans les 15 s.
- `run` réessaie les erreurs récupérables, de plus en plus espacées et sans
  plafond ([délais](./netvue-connections-and-reconnection.md#reconnexion)) ;
  une erreur fatale l'arrête, comme `test`.
- Le micro passe par le backchannel RTSP de `serve`.

## Options et variables

| Option | Commandes | Défaut | Rôle |
|---|---|---|---|
| `--source` | `serve`, `run`, `test` | obligatoire | IPv4 locale sur le réseau des caméras : interface de découverte |
| `--listen` | `serve` | `127.0.0.1:8765` | API et page web ; `127.0.0.1` ou toutes les interfaces (`0.0.0.0`, `::`), ces dernières seulement avec le jeton. Le contrôle de santé de l'image interroge `127.0.0.1:8765` |
| `--rtsp-listen` | `serve` | `127.0.0.1:8554` | RTSP ; `127.0.0.1` ou toutes les interfaces, port 8554 imposé ; toutes les interfaces seulement avec le jeton |
| `--camera` | `run`, `test` | obligatoire | IPv4 de la caméra |
| `--rtsp` | `run`, `test` | obligatoire | URL de publication : hôte de boucle locale, port explicite, chemin |
| `--duration` | `test` | obligatoire, positive | Durée de la session |

| Variable | Défaut | Rôle |
|---|---|---|
| `NETVUE_CAMERAS_FILE` | aucune : caméras oubliées au redémarrage, pas de page web | Liste des caméras (`/data/cameras.json` dans la stack, volume `netvue-bridge-data`) ; `admin.json` et `bridge_id` sont à côté |
| `NETVUE_API_TOKEN_FILE` | aucune : boucle locale seulement | Fichier du jeton d'API, 16 caractères au moins ; exigé pour écouter hors de la boucle locale ([Réseau et sécurité](./reseau-et-securite.md)) |
| `NETVUE_SUB_STREAM` | sous-flux actif | `0` désactive le sous-flux `_sd` : une session par caméra (scénario E2E de la CI) |

Les variables de test (`NETVUE_TEST_*`, `NETVUE_REQUIRE_INTEGRATION`) sont
dans [Tests](./testing.md#tests-go). Le pont n'a pas de réglage TURN : voir
[Accès distant](./acces-distant.md).

## Ports

| Port | Protocole | Sens | Rôle |
|---|---|---|---|
| 8765 | TCP | entrant | API et page web (`--listen`) |
| 8554 | TCP | entrant | RTSP (`--rtsp-listen`) ; pas d'UDP |
| 36868 | UDP | diffusion sortante, réponses entrantes | Découverte des caméras |
| annoncé par la caméra (5555 observé) | TCP | sortant | Session caméra : login, LIVE, médias, micro |

Qui peut joindre l'API et le RTSP, jeton et identifiants des lecteurs
distants : [Réseau et sécurité](./reseau-et-securite.md).

## API HTTP (`serve`)

Écoute sur `--listen`, JSON. `{host}` est l'IPv4 de la caméra. Avec un jeton,
chaque requête porte `Authorization: Bearer <jeton>`.

| Méthode et chemin | Rôle |
|---|---|
| `GET /api/v1/status` | `{"version": "…", "revision": <entier>, "instance_id": "…", "cameras": [...]}` : version du pont, révision de son code, identité et état de toutes les caméras |
| `GET /api/v1/cameras/{host}` | État d'une caméra (404 si absente) |
| `POST /api/v1/cameras` | Ajoute `{host, stream_name, quality, name}` et démarre. Idempotent : 202 si ajoutée ; 200 si déjà présente avec le même nom de flux et la même qualité, son `name` alors appliqué ; 409 si présente avec un autre nom de flux ou une autre qualité, ou si le nom de flux est pris |
| `PATCH /api/v1/cameras/{host}` | Modifie sur place `{host, quality, name}`, chacun facultatif : nouvelle adresse ou qualité, la session redémarre ; le nom de flux reste. 200 ; 404 si absente ; 409 si l'adresse est prise |
| `POST /api/v1/cameras/{host}/start` | Relance une session arrêtée ou en échec : 202 si elle redémarre, 200 sinon |
| `POST /api/v1/cameras/{host}/stop` | Arrête la session sans retirer la caméra |
| `DELETE /api/v1/cameras/{host}` | Arrête et retire la caméra : `{"status": "deleted"}`, 404 si absente |
| `GET /api/v1/cameras/{host}/live.mp4` | Direct en MP4 fragmenté (`?quality=sd` : sous-flux), copié par FFmpeg sans réencodage ; 4 directs au plus (503 au-delà), 502 si le flux RTSP manque |
| `POST /api/v1/wifi-qr` | `{ssid, password, language}` → PNG du QR qu'une caméra en mise en service lit pour rejoindre le Wi-Fi (`SSID\nMOT DE PASSE\nLANGUE\n`, [mise en service](./netvue-cloud.md#mise-en-service-dune-vigil)) ; ni conservé ni journalisé, `Cache-Control: no-store` ; 400 si le nom (1 à 32 octets), le mot de passe (63 octets au plus, sans saut de ligne) ou la langue (`en`, `zh`, `de`, `es`, `fr`, `it`, `ja`, `pt`, `ru` ou vide) est refusé |
| `POST /api/v1/discovery` | Diffusion UDP sur le réseau de `--source`, 2 s d'écoute ; `{"cameras": [{"host": "…", "connection_port": 5555, "metadata": {…}}]}` ; 409 si une recherche est déjà en cours |

Règles de validation des corps :

| Champ | Règle | Erreur |
|---|---|---|
| `host` | IPv4 privée (ou de boucle locale), différente de `--source` | 400 |
| `stream_name` | Obligatoire à l'ajout ; 1 à 128 caractères `A-Z a-z 0-9 _ -` ; ne finit pas par `_sd` ; jamais modifiable (`PATCH` le refuse) | 400 ; 409 si déjà pris |
| `quality` | `hd` (défaut) ou `sd` | 400 |
| `name` | Nom affiché, 64 caractères au plus, sans caractère de contrôle ; absent : inchangé | 400 |
| Corps | Un seul objet JSON, 4 Kio au plus, aucun champ inconnu | 400 |

Autres erreurs, toujours avec `{"error": "…"}` : 503 gestionnaire arrêté, ou
requête abandonnée par le client pendant une autre opération sur la caméra ;
500 pour toute autre erreur.

État d'une caméra :

```json
{
  "host": "192.168.1.20",
  "stream_name": "netvue_192_168_1_20",
  "rtsp_url": "rtsp://127.0.0.1:8554/netvue_192_168_1_20",
  "quality": "hd",
  "name": "Garage",
  "state": "supervising",
  "error": "…seulement en échec…",
  "connection_port": 5555,
  "metadata": {"serial_number": "…", "firmware_version": "…",
               "wifi_ssid": "…",
               "capabilities": {"audio": true}},
  "sub_stream": {"state": "connected", "last_frame_at": "…", "error": "…"},
  "health": {"state": "connected", "last_frame_at": "…",
             "frame_rate": 12.5, "bitrate_kbps": 900,
             "width": 1920, "height": 1080,
             "reconnection_count": 0, "downtime_seconds": 0,
             "last_error": "…"}
}
```

`state` vaut `supervising`, `stopping`, `stopped` ou `failed` ;
`health.state` vaut `connected`, `degraded`, `reconnecting`, `unavailable` ou
`recovered` ; `sub_stream.state` vaut `connecting`, `connected` ou
`unavailable`. `sub_stream` est absent si le sous-flux est désactivé ou si
la caméra est en `sd`. Les champs `metadata`, `health`, `sub_stream`,
`connection_port`, `error`, `last_error` et `name` sont
facultatifs.

`connection_port` et `metadata` viennent de la découverte LAN de la session ;
une recherche (`POST /api/v1/discovery`) les rafraîchit. `metadata` ne
contient que le numéro de série, le firmware, le SSID et les capacités
`audio`, `flip`, `light`, `sd_card` : jamais la clé de la caméra ni ses autres
champs de découverte. Série et firmware gardent leur dernière valeur non vide ;
SSID et capacités suivent la dernière réponse valide et disparaissent si elle
les omet (un `false` reçu est gardé).

Un nom de flux est unique, ne peut pas finir par `_sd` et ne change plus
après l'ajout : Frigate, go2rtc et les autres lecteurs lisent la caméra par
lui.

**Une seule liste de caméras, celle du pont.** Elle est gardée dans
`NETVUE_CAMERAS_FILE` avec, à côté, l'identité du pont (`bridge_id`,
`instance_id` du statut) : un fichier illisible empêche le pont de démarrer,
car un pont reparti sans ses caméras les ferait retirer de Home Assistant.
Sans cette variable, le pont oublie ses caméras à chaque redémarrage et
prend une nouvelle identité. Restaurer une sauvegarde de `/data` garde
l'identité : Home Assistant suit le pont restauré et retire les caméras
ajoutées depuis la sauvegarde. Le champ `managed_by` des versions 0.23 et
antérieures est ignoré à la lecture. Tout client de l'API (page web, Home
Assistant, script) ajoute, modifie ou supprime n'importe quelle caméra ; la
dernière écriture l'emporte. Avec [Home Assistant](./home-assistant.md#gérer-les-caméras),
une caméra ajoutée, modifiée ou supprimée par l'API l'est aussi dans HA à sa
mise à jour suivante (30 s au plus).

## Interface web

`http://<adresse de --listen>/` ouvre une interface en français ou en anglais
(selon le navigateur, puis le choix FR | EN de l'en-tête, retenu par le navigateur),
avec ou sans Home Assistant. Un œil dans chaque champ de mot de passe affiche la
saisie. Chaque caméra y a sa carte, avec une pastille
(en ligne, instable, hors ligne) ; sa dernière erreur n'est affichée que
tant qu'elle ne va pas bien. L'interface permet de :

- rechercher les caméras du réseau, en ajouter, modifier leur adresse, leur
  nom affiché ou leur qualité, les relancer et les supprimer (après
  confirmation) ;
- voir l'état et le diagnostic de chaque caméra ;
- ouvrir le direct HD ou SD ;
- afficher le QR Wi-Fi d'une caméra neuve ou réinitialisée, sans
  l'application Netvue ni compte (testé hors ligne, pas encore sur une
  caméra) ;
- copier les URL RTSP. Hors boucle locale, ces URL portent l'utilisateur
  `netvue` et son mot de passe dérivé du jeton, qui permet aussi de parler
  par la caméra (backchannel).

À l'ajout, le nom de flux proposé est `netvue_` suivi de l'adresse
(`netvue_192_168_1_20`), modifiable dans **Avancé** ; il ne change plus
ensuite.

Elle demande `NETVUE_CAMERAS_FILE` (posé par la stack). Sans ce fichier, `/`
répond 404.

**Compte** : un seul administrateur, créé à la première visite.

- Avec `NETVUE_API_TOKEN_FILE`, la création demande aussi le jeton.
- Sans jeton, l'API n'écoute que la boucle locale, ouverte à tout processus
  de la machine (Home Assistant, Frigate) : le compte protège l'interface et
  le direct, pas le reste de l'API.
- Le mot de passe (8 caractères au moins) est conservé haché
  (PBKDF2-SHA256, 600 000 itérations) dans `admin.json`, à côté de
  `NETVUE_CAMERAS_FILE`. Supprimer ce fichier puis redémarrer le pont
  réinitialise le compte. Un fichier illisible empêche le pont de démarrer.
- Les sessions durent sept jours, 16 au plus, et sont gardées en mémoire : un
  redémarrage déconnecte.
- Le cookie est `HttpOnly` et `SameSite=Strict`, et `Secure` derrière un
  proxy HTTPS (`X-Forwarded-Proto`).
- Une modification venue de la page d'un autre site est refusée (403,
  `http.CrossOriginProtection` de Go), avec ou sans jeton.
- Une vérification de mot de passe à la fois : les suivantes reçoivent 429.
- Chaque connexion, création du compte et refus (mot de passe ou jeton faux,
  vérification déjà en cours) est journalisé avec l'adresse du client, jamais
  le mot de passe ; `X-Forwarded-For` est seulement recopié à côté.
- Changer le mot de passe ferme les autres sessions.
- Déconnecté, le navigateur n'a plus accès au direct (401). Avec un jeton,
  il n'a plus accès non plus au reste de l'API.
- L'API accepte toujours le jeton : Home Assistant n'est pas concerné.

Toutes les caméras se modifient et se suppriment depuis l'interface, quel que
soit le client qui les a ajoutées. **Modifier** change sur place l'adresse, la
qualité et le nom affiché (`PATCH`) ; le nom de flux n'y est
pas modifiable.

**Accès** : par défaut, l'interface n'écoute que la boucle locale, comme
l'API. Pour l'ouvrir au LAN : `--listen 0.0.0.0:8765` avec le jeton, et un
proxy TLS entre deux machines ([Réseau et sécurité](./reseau-et-securite.md#interface-web-ouverte-au-lan)).

**Direct** : le FFmpeg de l'image copie le flux RTSP de la boucle locale en
MP4 fragmenté pour l'élément `<video>`, sans réencodage.

- Il se ferme avec la vue, et la vue reprend seule si le flux revient.
- Il s'arrête aussi si le navigateur ne lit plus pendant 10 s (onglet
  suspendu), ou si le flux n'envoie plus rien pendant 10 s.
- Le navigateur doit décoder le H.264 en MP4 fragmenté continu. Chrome, Edge
  et Firefox sont attendus, mais pas le Chromium libre (sans H.264). Safari et
  iOS ne sont pas vérifiés : ce flux sans fin, sans requêtes partielles,
  risque de leur échapper.

## Version et contrôle de santé

`version` est fixée à la compilation (`X.Y.Z` pour une release, le commit
pour `edge`, `dev` sinon) et journalisée au démarrage. `revision` (entier,
`revision` dans `internal/manager/http.go`) augmente de un à chaque version du code du pont
(fichiers Go hors tests sous `cmd/` et `internal/`), d'elle-même avec le hook
`pre-commit` (voir [Tests](testing.md#démarrer)) ; Netvue Bridge demande la
révision avec laquelle il a été écrit (`BRIDGE_REVISION`, égale) et signale un
pont plus ancien par la réparation **Pont Netvue à mettre à jour**. La CI
vérifie les deux règles (voir [Tests](testing.md#ce-que-vérifie-la-ci)).

`netvue-bridge healthcheck` interroge `GET /api/v1/status` sur
`127.0.0.1:8765`, avec le jeton s'il y en a un (3 s au plus) :
c'est le contrôle de santé de l'image, qui fait remplacer par Swarm un pont
dont l'API ne répond plus. Si le serveur RTSP s'arrête de lui-même (sa
bibliothèque l'arrête à la première erreur d'acceptation de connexion),
`serve` se termine en erreur. La stack relance le pont sans limite de
tentatives.

## Frigate

Le pont ne connaît pas Frigate : il sert des flux RTSP, que Frigate lit comme
ceux d'une caméra IP. L'ajout des caméras à Frigate et leurs noms relèvent de
l'intégration Home Assistant ([frigate.md](frigate.md)). La liaison Frigate du
pont (0.24, `NETVUE_FRIGATE_URL`) est retirée en 0.25 : la variable n'est
plus lue, et les champs `frigate`, `frigate_name` et `frigate_key` d'un
`NETVUE_CAMERAS_FILE` antérieur sont ignorés au chargement, puis effacés au
prochain enregistrement. Rien n'est retiré de Frigate.

## Serveur RTSP

`127.0.0.1:8554` (ou toutes les interfaces avec `--rtsp-listen`), TCP
seulement, comme une caméra IP :

- `/<stream_name>` : H.264 1080p (360p en qualité `sd`), son, et backchannel
  ONVIF Opus offert aux lecteurs qui le demandent (seulement si la caméra a
  du son) ;
- `/<stream_name>_sd` : H.264 360p, vidéo seule ; en qualité `sd`, le même
  flux que `/<stream_name>` (une seule session caméra) ;
- 404 pour un chemin inconnu ; aucune publication acceptée.

Au démarrage, le pont attend jusqu'à 30 s que le port 8554 se libère. Depuis
0.25.1, chaque réponse 400 (requête RTSP invalide) part après 1 s : un client
qui se reconnecte aussitôt en boucle, comme go2rtc 1.10.0 dans le cas décrit
dans [Compatibilité](./compatibility.md#relais), est ralenti à une tentative
par seconde.

## Diagnostics et journaux

Les erreurs distinguent protocole, trame média, traitement H.264, connexion et
publication, avec une étape et une raison prédéfinies. Chaque nouvel essai
récupérable est précédé d'un avertissement indiquant le délai. Une erreur
fatale (protocole, trame, login refusé) termine le superviseur de la session,
sans les essais rapides : la caméra passe en `failed` (`health.state` =
`unavailable`). En `serve`, le gestionnaire la relance une fois par minute,
sans limite, car la cause peut disparaître (limite de sessions, application
Netvue ouverte) ; `run` et `test` s'arrêtent
([détail](./netvue-connections-and-reconnection.md#reconnexion)). Les journaux ne contiennent ni données
brutes, ni clé caméra, ni erreur système reçue ; ils contiennent l'IPv4 des
caméras.

Une erreur signalée par la caméra (`A=11`) en réponse à la demande LIVE
arrête aussitôt la session, sans attendre l'échéance de démarrage, avec le
diagnostic `Camera reported an error [LIVE response]` suivi du code nommé
(par exemple `camera session limit reached (SESSIONS_LIMIT_EXCESS)`) ; elle
reste réessayée comme une coupure. Une `A=11` reçue pendant un LIVE établi
est ignorée.

Les messages d'une session portent `camera` (IPv4) et `stream` (chemin RTSP,
`/<stream_name>` ou `/<stream_name>_sd`). Chaque connexion journalise sa
première image publiée (`Netvue camera stream published`, avec la
résolution) : une reprise après des essais en échec y est visible.

## Limites vidéo

- Démarrage après SPS, PPS et IDR. Le SPS est vérifié avant et après
  recadrage, avec calculs bornés. En cas de changement de paramètres, la
  publication reste ouverte et la vidéo attend l'IDR suivant avec les
  nouveaux SPS/PPS ; l'audio continue. Plusieurs SPS/PPS contradictoires dans
  une même unité d'accès sont rejetés. Validé synthétiquement avec FFmpeg et
  lors d'un changement réel 640×360 → 1920×1080 (alors via MediaMTX).
- Annex B, SPS et limites de résolution sont vérifiés ; les images ne sont pas
  décodées en production. B-frames et fragments répartis sur plusieurs
  paquets restent non vérifiés.
- L'horloge RTP accepte le wrap naturel 32 bits. Timestamp dupliqué, retour
  arrière ou saut de plus de 10 s : incrément de 1 ms (90 ticks), sans
  inférer la cadence. Cela garantit l'ordre de sortie, pas la continuité
  temporelle réelle. Un DTS non monotone signalé par FFmpeg lors du changement
  de résolution réel reste d'origine inconnue.
- La stabilité prolongée et la compatibilité d'autres modèles ne sont pas
  établies par les tests synthétiques.

## Voir aussi

- [Fonctionnement](./fonctionnement.md)
- [Réseau et sécurité](./reseau-et-securite.md)
- [Connexions et reconnexions](./netvue-connections-and-reconnection.md)
- [Protocole LAN Netvue](./netvue-protocol.md)
- [Tests et développement](./testing.md)
