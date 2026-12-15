# Délais de connexion et reconnexion Netvue

> Référence développeur — voir l'[accueil du wiki](./README.md).

Référence concise des règles utilisées par le pont Go. Ce sont des limites
d'implémentation, sauf indication contraire.

Références : [protocole](./netvue-protocol.md),
[spécification LAN](./netvue-lan-client-spec.md),
[pont](./bridge.md).

## Connexion caméra

| Étape | Délai | Règle |
|---|---:|---|
| Découverte UDP | 2 s | `Q=8,V=2,P=[]`, port 36868 ; cible ou broadcast. |
| TCP caméra | 2 s | Connexion à l'adresse et au port annoncés. |
| Écriture des commandes | 2 s | LOGIN, LIVE, direction audio et talkback. |
| LOGIN | 4 s | Au plus 8 paquets ; exigence `A=1,V=1/2,C=0`. |
| Port RTSP local au démarrage | 30 s | Réessayé chaque seconde : l'ancien pont peut encore le tenir pendant une mise à jour de stack. |
| Serveur RTSP (gortsplib) | 10 s | Lecture et écriture : valeurs par défaut de gortsplib. |
| Réponse RTSP 400 | 1 s | Retenue avant l'envoi, dans la seule connexion fautive ; gortsplib ferme ensuite cette connexion. Borne la boucle de reconnexion de go2rtc 1.10 (backchannel configuré deux fois) à un essai par seconde. |

Après LOGIN, la caméra reçoit `Q=3,V=2` avec la vidéo HD `[1,1]` (flux
principal) ou SD `[1,3]` (sous-flux `_sd`, ou caméra réglée en qualité `sd`),
puis audio `[2,0]` si sa découverte l'annonce, sauf pour le sous-flux. Les
commandes `test` et `run` demandent AUTO `[1,0]`. L'intervalle LIVE est limité
à maintenant plus un an.

- En cas de refus A/V, une nouvelle demande vidéo seule est tentée une fois.
- Aucun média n'est accepté avant `A=3,V=1/2,C=0`.
- Après sélection audio, la direction est `P=[1]` pour la réception.
- Talkback : `P=[3]`, puis retour à `P=[1]`.
- Une écriture réussie de `P=[3]` ne prouve ni l'acceptation matérielle ni
  l'émission sonore.

## Watchdog vidéo

| Situation | Délai | Effet |
|---|---:|---|
| Première image publiable | 15 s | Fermeture : démarrage vidéo impossible. |
| Après la première image | 30 s | Fermeture : flux vidéo interrompu. |
| Changement SPS/PPS | 15 s | Attente de la prochaine IDR. |
| Images-clés seules (3 IDR sans image P, sur 2 s ou plus) | ~2,5 s | Renvoi du même `Q3` ; après 2 renvois sans image P, fermeture : flux vidéo interrompu. |

La détection porte sur la réception et la publication vidéo, pas sur l'audio.
Après une congestion, la caméra ne transmet plus que des images-clés
(~1 par 1,2 s) jusqu'au `Q3` suivant ; ce mode satisfait le délai de 30 s,
d'où la re-sélection ([phase 72](../findings/phase72-fluidite-congestion.md)).
Le statut d'une caméra expose la cadence publiée (`health.frame_rate`).
En mode `serve` et en qualité `hd`, le pont ouvre deux sessions par caméra :
le flux principal (1080p, son, micro) et le sous-flux 360p `_sd` (vidéo seule),
sauf avec `NETVUE_SUB_STREAM=0`. En qualité `sd`, une seule session 360p sert
les deux noms. Chaque session a ses propres délais et sa propre reconnexion.
Une erreur fatale du sous-flux n'arrête pas la caméra : il est relancé
chaque minute.
Un paquet vidéo exactement répété avec le même PTS n'est pas republié ; un PTS
invariant pendant 30 s interrompt la session. Une collision ponctuelle ou un
retour de PTS reste accepté. L'APK tolère 30 s d'inactivité de lecture en LAN,
mais cela ne démontre pas son watchdog vidéo.

## Reconnexion

La supervision découvre la caméra puis conserve en mémoire les informations
d'une authentification réussie. Après une coupure, elle tente d'abord TCP et
LOGIN directement ; en cas d'erreur réseau ou de refus du login, elle
redécouvre avant de réessayer. Une découverte fraîche suivie d'un refus de
login reste fatale. La clé n'est ni persistée ni journalisée.

```text
2 s -> 4 s -> 8 s -> 16 s -> 30 s -> 30 s...
```

- Maximum : 30 s, avec une variation aléatoire entre 75 % et 100 % du délai.
- Retour à 2 s quand la session qui vient de couper a publié de la vidéo
  pendant au moins 30 s (de la première à la dernière image) ; les échecs
  avant publication, ou après moins de 30 s d'images, gardent l'attente
  croissante. Seuil tiré des journaux d'une caméra au Wi-Fi faible (15/12,
  44 sessions publiées) : les coupures en images-clés seules venaient après
  48 s d'images ou plus ; une seule session en avait moins de 30 s (environ
  8 s, puis 30 s de silence). Pas encore validé en réel.
- Erreurs récupérables : découverte, réseau, EOF, connexion fermée,
  interruption, délai dépassé, première vidéo absente, erreur caméra `A=11`
  reçue avant l'ACK LIVE.
- Erreurs fatales : login rejeté après une découverte fraîche, protocole ou
  trame invalide, URL invalide, erreur vidéo fatale (écoute RTSP impossible,
  chemin déjà servi, encodeur RTP).
- Pas de plafond global de tentatives récupérables.
- Annulation explicite : fermeture immédiate des sockets.

Une erreur fatale termine le superviseur de la session, sans les essais
rapides de 2 à 30 s : la caméra passe en `failed` (`health.state` =
`unavailable`). En mode `serve`, le gestionnaire la relance une fois par
minute, sans limite, car la cause peut disparaître (limite de sessions,
application Netvue ouverte). Les commandes `run` et `test` s'arrêtent.

Pendant les reprises récupérables, le champ `state` de la caméra dans l'API du
pont reste `supervising`.

### Santé par caméra

L'API expose séparément `health` : `connected` après publication vidéo,
`degraded` après 10 s sans image publiée, `reconnecting` pendant les essais,
`unavailable` après trois échecs consécutifs ou une erreur fatale, et
`recovered` pendant 35 s après la reprise. La dégradation ne ferme pas la
session. Le capteur **Diagnostic caméra** de HA affiche la reconnexion.

La dernière image publiée est échantillonnée au plus une fois par seconde.
Le compteur compte les sessions récupérables échouées, pas les connexions
réussies. La durée d'indisponibilité est celle de la coupure en cours ou de
la dernière coupure, estimée depuis la dernière image observée. Les compteurs sont
réinitialisés au redémarrage manuel de la supervision. La dernière erreur est
un diagnostic assaini.

## Audio

- Audio demandé uniquement si annoncé dans la découverte.
- AAC/ADTS : publié en RTP ; seul format observé en réel : AAC-LC mono 8 kHz.
- PCM : publié en L16 16 bits ; l'ordre des octets n'est pas établi pour tous
  les firmwares.
- Un format invalide désactive l'audio sans fermer la vidéo.
- Aucun watchdog séparé ne surveille le silence audio.

## Talkback Netvue

Le micro arrive par le backchannel RTSP du flux principal (section suivante).
Choix Go : l'Opus reçu est décodé en Go puis encodé en AAC-LC/ADTS par FFmpeg,
au format du canal audio LIVE, et envoyé sur la session vidéo en cours entre
`Q=5,P=[3]` (seule commande attestée par l'APK) et `Q=5,P=[1]`. Restitution
au haut-parleur confirmée sur caméra réelle (décembre 2026).

| Élément | Valeur |
|---|---:|
| Ouverture (envoi de `Q=5,P=[3]`, sans ACK attendu) | 5 s |
| Écriture d'une commande ou d'une trame | 2 s |
| Fermeture (`P=[1]`) | 4 s |
| Cadence | 1024 échantillons par trame |

Les trames sont cadencées selon la fréquence annoncée, sans rattraper les
écritures lentes par rafale ; une trame d'un autre format que le canal audio
sélectionné est refusée. La parole est liée à la session active ; elle ne
survit pas à une reconnexion.

## Direct et push-to-talk

La vidéo, le son et le micro du direct passent par une seule connexion WebRTC
servie par le go2rtc intégré à Home Assistant ; ses délais sont ceux de HA et
de go2rtc. go2rtc relaie le micro au backchannel RTSP du pont.

| Élément (backchannel du pont) | Valeur |
|---|---:|
| Ouverture de la parole | 200 ms de voix (10 trames de 20 ms distinctes) |
| Fermeture après silence | 1 s sans trame de voix distincte |
| Parole continue maximale | 60 s |
| Locuteurs simultanés par caméra | 1 |

Un micro coupé dans le navigateur répète la même trame de silence : elle
compte comme du silence. Après la borne de 60 s ou une erreur, le locuteur
reste muet jusqu'à une pause de 1 s. Aucune erreur de parole ne coupe la
vidéo.

Les reprises WebRTC de la carte maison ont disparu avec elle en 0.5.0
([archive](https://github.com/mtx26/netvue-bridge/tree/v0.22.0/archive/ha-cards/README.md)) : celles du lecteur natif sont
celles de Home Assistant.

## HTTP

Les délais HTTP de l'intégration (API du pont, découverte, sonde RTSP, Frigate)
sont dans [Home Assistant](./home-assistant.md#délais-de-lintégration).

## Arrêt

L'annulation ferme les sockets Netvue et le serveur RTSP, arrête la parole en
cours, annule les conversions FFmpeg et attend les workers. L'arrêt global possède
une deadline de 20 s.
