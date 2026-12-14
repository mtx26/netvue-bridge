# Pont Netvue Go

Référence du programme `netvue-bridge` : commandes, API HTTP et limites
vidéo. Pour l'installer, voir [Installation](./installation.md) ; pour
comprendre son rôle, [Fonctionnement](./fonctionnement.md).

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
| `serve` | Production : API HTTP, serveur RTSP `127.0.0.1:8554`, deux sessions par caméra ajoutée par HA |
| `run` | Une caméra supervisée jusqu'à Ctrl+C ou SIGTERM, servie à l'adresse `--rtsp` |
| `test` | Session bornée par `--duration` (obligatoire, positive) |

```text
netvue-bridge serve --source 192.168.10.10 --listen 127.0.0.1:8765
netvue-bridge test --source 192.168.10.10 --camera 192.168.10.20 \
  --rtsp rtsp://127.0.0.1:8560/netvue_test --duration 15s
netvue-bridge run --source 192.168.10.10 --camera 192.168.10.20 \
  --rtsp rtsp://127.0.0.1:8560/netvue_test
```

- `--source` : IPv4 locale du nœud sur le réseau des caméras (interface de
  découverte).
- `test` et `run` contactent une **caméra réelle** : à n'utiliser
  qu'avec autorisation, jamais en parallèle d'un `serve` qui gère la même
  caméra, et sur un autre port que 8554. L'URL `--rtsp` exige un hôte loopback,
  un port explicite et un chemin.
- La durée de `test` inclut découverte, authentification et publication ; le
  démarrage vidéo a une échéance absolue de 5 s.
- `run` réessaie les erreurs récupérables après 2, 4, 8, 16 puis 30 s au plus
  (retour à 2 s après 5 min stables), sans plafond ; refus d'authentification,
  configuration invalide et erreur critique arrêtent le programme.
- Le micro passe par le backchannel RTSP de `serve`.

Variables d'environnement de `serve` : `NETVUE_SUB_STREAM=0` désactive le
sous-flux `_sd` (utilisé par le scénario E2E de la CI) ;
`NETVUE_CAMERAS_FILE` est le fichier où le pont garde ses caméras pour les
relancer à son redémarrage (`/data/cameras.json` dans la stack, volume
`netvue-bridge-data`). Le pont n'a pas de réglage TURN : voir
[Accès distant](./acces-distant.md).

## API HTTP (`serve`)

Écoute sur `--listen` (`127.0.0.1:8765` par défaut), JSON. `{host}` est l'IPv4
de la caméra.

Sans `NETVUE_API_TOKEN_FILE`, l'API n'a pas d'authentification et `--listen`
n'accepte qu'une adresse de boucle locale. Les requêtes doivent alors viser
`127.0.0.1`, `localhost` ou `[::1]` (en-tête `Host`, 421 sinon) : une page
web dont le nom pointerait vers la boucle locale (DNS rebinding) ne peut pas
l'utiliser. Avec ce fichier (un secret Docker,
au moins 16 caractères), chaque requête doit porter
`Authorization: Bearer <jeton>` (401 sinon, boucle locale comprise) et
`--listen` peut viser toutes les interfaces : `0.0.0.0:8765` pour un Home
Assistant sur une autre machine. Le contrôle de santé de l'image lit le même
fichier et interroge `127.0.0.1:8765` : `--listen` et `--rtsp-listen`
n'acceptent donc que `127.0.0.1` ou toutes les interfaces (`0.0.0.0`, `::`). Le jeton
circule en clair en HTTP : entre deux machines, passer par un proxy inverse
TLS (URL `https://` dans HA) ou un VPN.

Les flux RTSP écoutent sur `--rtsp-listen` : `127.0.0.1:8554` par défaut, ou
`0.0.0.0:8554` (Frigate et HA de la machine du pont lisent la boucle locale). Hors boucle locale, toujours avec le jeton, les lecteurs
distants s'authentifient (Basic ou Digest) avec l'utilisateur `netvue` et un
mot de passe dérivé du jeton (`HMAC-SHA256(jeton, "netvue-bridge rtsp")`, 32
premiers caractères hexadécimaux) ; HA le calcule seul. Les lecteurs de la
boucle locale du pont, comme Frigate dans la même pile, n'en ont pas besoin.
Le RTSP n'est pas chiffré : réservé au LAN ou à un VPN. Ne jamais relayer le
port 8554 depuis la machine du pont (proxy, redirection) : le relais serait un
lecteur local, dispensé d'identifiants. Le journal de débogage de FFmpeg dans
HA peut afficher l'URL avec ce mot de passe. Il ne permet pas d'administrer
le pont, mais il donne la lecture **et** le backchannel : son détenteur peut
parler par le haut-parleur de la caméra (HA distant avec micro en a besoin).
Ne le confier qu'à des lecteurs de confiance.

| Méthode et chemin | Rôle |
|---|---|
| `GET /api/v1/status` | `{"version": "…", "revision": 3, "instance_id": "…", "frigate_link": false, "cameras": [...]}` : version du pont, révision de son code, identité, [liaison Frigate](#liaison-frigate) active et état de toutes les caméras |
| `GET /api/v1/cameras/{host}` | État d'une caméra (404 si absente) |
| `POST /api/v1/cameras` | Ajoute `{host, stream_name, quality, name, frigate}` et démarre ; `quality` vaut `hd` (par défaut) ou `sd` ; `name` (nom affiché, 64 caractères) et `frigate` (`""`, `link` ou `adopt`, voir [Liaison Frigate](#liaison-frigate)) sont facultatifs, absents ils restent inchangés ; idempotent (202 si ajoutée, 200 si déjà présente, ses `name` et `frigate` alors appliqués, 409 si présente avec un autre nom de flux ou une autre qualité) |
| `PATCH /api/v1/cameras/{host}` | Modifie sur place `{host, quality, name, frigate}` (chacun facultatif) : nouvelle adresse ou qualité, la session redémarre ; le nom de flux et le lien Frigate restent. 200, 404 si absente, 409 si l'adresse est prise, 400 pour un champ invalide ou `stream_name` (jamais modifiable) |
| `POST /api/v1/cameras/{host}/start` | Relance une session arrêtée ou en échec |
| `POST /api/v1/cameras/{host}/stop` | Arrête la session sans la retirer |
| `DELETE /api/v1/cameras/{host}` | Arrête et retire la caméra (404 si absente) |
| `GET /api/v1/cameras/{host}/live.mp4` | Direct en MP4 fragmenté (`?quality=sd` : sous-flux), copié par FFmpeg sans réencodage ; 4 directs au plus (503 au-delà), 502 si le flux RTSP manque |
| `POST /api/v1/discovery` | Diffusion UDP sur le réseau de `--source`, 2 s d'écoute ; `{"cameras": [{"host": "…"}]}` ; 409 si une recherche est déjà en cours |

État d'une caméra :

```json
{
  "host": "192.168.10.20",
  "stream_name": "netvue_192_168_10_20",
  "rtsp_url": "rtsp://127.0.0.1:8554/netvue_192_168_10_20",
  "quality": "hd",
  "name": "Garage",
  "frigate": {"mode": "link", "key": "netvue_192_168_10_20",
              "state": "linked", "error": "…"},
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
`connection_port`, `error`, `last_error`, `name` et `frigate.error` sont
facultatifs. Erreurs : 400 requête invalide, 404 inconnue,
409 conflit, 503 gestionnaire arrêté ou requête abandonnée par le client
pendant une autre opération sur la caméra, avec `{"error": "…"}`.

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
(selon le navigateur, puis le bouton de langue, retenu par le navigateur),
avec ou sans Home Assistant. Chaque caméra y a sa carte, avec une pastille
(en ligne, instable, hors ligne) ; sa dernière erreur n'est affichée que
tant qu'elle ne va pas bien. L'interface permet de :

- rechercher les caméras du réseau, en ajouter, modifier leur adresse, leur
  nom affiché ou leur qualité, les relancer et les supprimer (après
  confirmation) ;
- avec la [liaison Frigate](#liaison-frigate), choisir pour chaque caméra :
  aucun lien, ajouter à Frigate, ou associer la caméra Frigate existante ;
- voir l'état et le diagnostic de chaque caméra ;
- ouvrir le direct HD ou SD ;
- copier les URL RTSP. Hors boucle locale, ces URL portent l'utilisateur
  `netvue` et son mot de passe dérivé du jeton, qui permet aussi de parler
  par la caméra (backchannel).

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
qualité, le nom affiché et le lien Frigate (`PATCH`) ; le nom de flux n'y est
pas modifiable.

**Accès** : par défaut, l'interface n'écoute que la boucle locale, comme
l'API. Pour l'ouvrir au LAN, appliquer d'abord la section précédente :
`--listen 0.0.0.0:8765` avec le jeton, et un proxy TLS entre deux machines.

**Direct** : le FFmpeg de l'image copie le flux RTSP de la boucle locale en
MP4 fragmenté pour l'élément `<video>`, sans réencodage.

- Il se ferme avec la vue, et la vue reprend seule si le flux revient.
- Il s'arrête aussi si le navigateur ne lit plus pendant 10 s (onglet
  suspendu), ou si le flux n'envoie plus rien pendant 10 s.
- Le navigateur doit décoder le H.264 en MP4 fragmenté continu. Chrome, Edge
  et Firefox sont attendus, mais pas le Chromium libre (sans H.264). Safari et
  iOS ne sont pas vérifiés : ce flux sans fin, sans requêtes partielles,
  risque de leur échapper.

`version` est fixée à la compilation (`X.Y.Z` pour une release, le commit
pour `edge`, `dev` sinon) et journalisée au démarrage. `revision` (entier, `revision` dans
`internal/manager/http.go`) augmente de un à chaque version du code du pont
(fichiers Go hors tests sous `cmd/` et `internal/`), d'elle-même avec le hook
`pre-commit` (voir [Tests](testing.md#démarrer)) ; Netvue Bridge demande la
révision avec laquelle il a été écrit (`BRIDGE_REVISION`, égale) et signale un
pont plus ancien par la réparation **Pont Netvue à mettre à jour**. La CI
vérifie les deux règles (voir [Tests](testing.md#ce-que-vérifie-la-ci)).

`netvue-bridge healthcheck` interroge `GET /api/v1/status` (3 s au plus) :
c'est le contrôle de santé de l'image, qui fait remplacer par Swarm un pont
dont l'API ne répond plus. Si le serveur RTSP s'arrête de lui-même (sa
bibliothèque l'arrête à la première erreur d'acceptation de connexion),
`serve` se termine en erreur. La stack relance le pont sans limite de
tentatives.

## Liaison Frigate

Facultative et désactivée par défaut (#15). `NETVUE_FRIGATE_URL` (par exemple
`http://127.0.0.1:5000`, le port interne de Frigate sans authentification,
déplacé sur 5005 dans la stack de ce dépôt ; le port 8971 n'est pas pris en
charge) l'active ; sans elle, le pont n'envoie
jamais rien à Frigate. Une URL invalide empêche le pont de démarrer.

Seules les caméras dont `frigate` vaut `link` ou `adopt` sont concernées :

- `link` : le pont crée la caméra dans Frigate sous la clé égale au nom de
  flux, comme l'assistant d'ajout de Frigate (détection activée sur `_sd`
  en 640×360 à 5 i/s, Frigate 0.18 la laissant sinon éteinte ;
  enregistrement du flux principal avec le son ; en `sd`, une seule entrée
  pour les deux) ;
- `adopt` : le pont reprend la caméra Frigate nommée comme le flux, ou sinon
  celle qui le lit (comme celles que HA a ajoutées sous une clé tirée de leur
  nom), garde sa clé et lui donne une fois son nom affiché.

Ensuite, le pont ne réécrit que `friendly_name` (le nom affiché), appliqué
sans redémarrer Frigate, et seulement s'il est absent ou égal au dernier nom
qu'il a écrit. Il ne touche jamais aux entrées vidéo, à l'IA (GenAI), aux
zones, aux masques ni à l'enregistrement, et ne supprime rien : retirer le
lien ou la caméra laisse Frigate intact.

Avant chaque écriture, le pont relit la configuration de Frigate et s'abstient
en cas de conflit (`frigate.state: conflict`, `frigate.error`) :

| Code | Cause |
|---|---|
| `key_exists` | En `link`, la clé est déjà une caméra ou un flux go2rtc non lié |
| `stream_in_use:<clé>` | Une autre caméra ou un flux go2rtc lit déjà le flux |
| `renamed_in_frigate` | Nom affiché changé dans Frigate : il n'est pas écrasé |
| `not_in_frigate` | Caméra à adopter absente, ou liée puis retirée de Frigate : elle n'est pas recréée |
| `not_applied` | Écriture faite mais absente à la relecture |

Un seul processus écrit : une boucle du pont, réveillée au démarrage, à
l'ajout et à un changement de nom ou de mode. Frigate injoignable
(`unavailable`), ou relecture impossible après une écriture : le passage
s'arrête et reprend 60 s plus tard ; un refus 4xx devient un conflit, sans
nouvel essai. Après redémarrage, la boucle relit Frigate et n'écrit rien si
tout est à jour. Le
lien (mode, clé, dernier nom écrit) est gardé dans `NETVUE_CAMERAS_FILE`.

Avec la liaison active, Home Assistant n'écrit plus dans Frigate. Quand il
ajoute ou modifie une caméra, il donne au pont son choix « Ajouter à
Frigate », coché par défaut : `link`, ou `adopt` pour une caméra qu'il avait
lui-même ajoutée ou retenue en la trouvant par son flux. Quand le pont se
met à lier Frigate, HA donne une fois ce choix aux caméras du pont encore
sans lien ; ensuite, il recopie le mode du pont (décoché si `""`) sans le
réimposer.
Une caméra créée à la main dans Frigate qui lit déjà le flux est laissée telle
quelle (`stream_in_use`), comme avant ; les autres conflits deviennent la
réparation **_Caméra_ non liée à Frigate**.

Limites : le pont écrit les flux en `rtsp://127.0.0.1:8554/…`, donc pour un
Frigate sur le même hôte réseau que lui (comme dans la stack) ; il n'ajoute
pas de flux go2rtc à Frigate (pas de direct
WebRTC ni de micro par Frigate pour une caméra qu'il crée) ; une qualité
changée après la création garde le lien, mais pas les entrées vidéo de la
caméra dans Frigate, écrites pour la qualité de départ (HD vers SD : le
sous-flux `_sd` reste servi ; SD vers HD : Frigate détecte alors sur le flux
principal) ; un conflit n'est réexaminé qu'à un changement de nom ou de
mode, ou au redémarrage du pont.

## Serveur RTSP

`127.0.0.1:8554` (ou toutes les interfaces avec `--rtsp-listen`, voir plus
haut), TCP, comme une caméra IP :

- `/<stream_name>` : H.264 1080p (360p en qualité `sd`), son, et backchannel
  ONVIF Opus offert aux lecteurs qui le demandent (seulement si la caméra a
  du son) ;
- `/<stream_name>_sd` : H.264 360p, vidéo seule ; en qualité `sd`, le même
  flux que `/<stream_name>` (une seule session caméra) ;
- 404 pour un chemin inconnu ; aucune publication acceptée.

Au démarrage, le pont attend jusqu'à 30 s que le port 8554 se libère.

## Diagnostics et journaux

Les erreurs distinguent protocole, trame média, traitement H.264, connexion et
publication, avec une étape et une raison prédéfinies. Chaque nouvel essai
récupérable est précédé d'un avertissement indiquant le délai. Les erreurs de
protocole ou de trame restent fatales : ne pas les réessayer indéfiniment sans
preuve qu'elles sont passagères. Les journaux ne contiennent ni données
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
- [Connexions et reconnexions](./netvue-connections-and-reconnection.md)
- [Protocole LAN Netvue](./netvue-protocol.md)
- [Tests et développement](./testing.md)
