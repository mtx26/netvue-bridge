# Dépannage

Cette page part d'un symptôme et donne la cause probable et la solution. Les
états cités sont ceux du capteur **Diagnostic caméra** (voir
[Utilisation dans Home Assistant](./home-assistant.md)).

## Lire les journaux

| Journal | Où |
|---|---|
| Pont (stack Portainer) | Portainer → **Services → `netvue-bridge` → Logs**, ou `docker service logs <stack>_netvue-bridge` sur le nœud |
| Pont (Docker Compose) | `docker compose -f deployment/compose.yaml logs netvue-bridge` ; état : `docker ps` (`healthy`) |
| Pont (Home Assistant OS) | **Paramètres → Applications → Netvue Bridge → Journal** |
| Home Assistant | **Paramètres → Système → Journaux** ; filtrer sur `netvue_bridge` |
| Frigate | Portainer → **Services → `frigate` → Logs** |

Pour plus de détails côté HA, activer temporairement le niveau debug :

```yaml
logger:
  logs:
    custom_components.netvue_bridge: debug
```

Le pont distingue dans ses erreurs protocole, trame média, traitement H.264,
connexion et publication, avec une étape et une raison. Il ne journalise ni
données brutes, ni clé caméra, ni jeton ; l'adresse IPv4 des caméras y
figure, et leur numéro de série dans le nom des flux (`netvue_<numéro>`).
Masquer adresses, noms de flux et identifiants avant de partager un journal, et
préférer le fichier de diagnostics HA (secrets déjà masqués).

## Symptômes

### L'intégration affiche « Pont Netvue injoignable » ou l'entrée réessaie sans fin

Diagnostic : **Pont Netvue indisponible**.

- Vérifier que le pont tourne (service `netvue-bridge` à `1/1` dans
  Portainer, conteneur `healthy` dans `docker ps`, application démarrée sur
  HA OS) et lire son journal.
- Vérifier que HA et le pont partagent le **réseau host** du même nœud : HA
  appelle `127.0.0.1:8765`.
- Le pont ne démarre pas si le port 8554 est pris (souvent l'ancien MediaMTX,
  voir plus bas).

HA réessaie automatiquement la mise en place de l'entrée tant que le pont ne
répond pas. Une panne de l'API ne masque pas un flux RTSP encore actif.

### Connexion refusée : 401, 421

- **API, 401** : le pont a un jeton (`NETVUE_API_TOKEN_FILE`) et la requête
  ne le porte pas, ou pas le bon. Dans HA, **Reconfigurer → Connexion au
  pont**. Dans l'interface web, se reconnecter.
- **API, 421** : le pont n'a pas de jeton et la requête ne vise pas
  `127.0.0.1`, `localhost` ou `[::1]`. Utiliser l'une de ces adresses, ou
  donner un jeton au pont pour l'ouvrir au réseau.
- **RTSP, 401** : un lecteur hors de la machine du pont doit donner
  l'utilisateur `netvue` et le mot de passe dérivé du jeton
  ([réseau et sécurité](./reseau-et-securite.md#lecteurs-et-enregistreurs-sur-une-autre-machine)).

### L'interface web du pont répond 404, 401 ou 503

- **404 sur `/`** : le pont n'a pas `NETVUE_CAMERAS_FILE` (posé par la stack
  et l'exemple Compose) ; sans liste de caméras gardée, pas de page web.
- **401** : session expirée (sept jours) ou fermée (redémarrage du pont,
  mot de passe changé depuis une autre session) ; se reconnecter.
- **503 sur un direct** : quatre directs sont déjà ouverts (en fermer un),
  FFmpeg est introuvable dans l'image, ou le pont s'arrête.
- **502 sur un direct** : le flux RTSP de la caméra n'est pas publié (voir
  le Diagnostic ou le journal du pont).

### Le port 8554 est pris / le pont s'arrête au démarrage

L'ancien service `mediamtx` d'une stack antérieure occupe le port. Le pont
attend 30 s qu'il se libère puis échoue. Supprimer les anciens services (voir
[Migration depuis l'ancienne stack](./installation.md#migration-depuis-lancienne-stack-avant-040)).

### La recherche de caméras ne trouve rien

- `NETVUE_SOURCE` doit être l'IPv4 du nœud **sur le réseau des caméras** : la
  diffusion part de cette interface.
- La diffusion peut être filtrée (VLAN, isolation Wi-Fi) ou le modèle non pris
  en charge.
- Une seule recherche à la fois : réessayer quelques secondes plus tard.
- Saisir directement l'IPv4 de la caméra (visible dans le routeur).

### Authentification refusée

La caméra a refusé le login local. Le pont réessaie toutes les minutes.
Vérifier qu'il s'agit bien d'une caméra Netvue compatible à cette adresse (une
autre machine a pu reprendre l'IPv4), puis **Relancer la session du pont** pour ne
pas attendre. Fixer l'IPv4 des caméras dans le routeur évite ce cas.

### Connexion impossible, reconnexions en boucle

Diagnostic : **Reconnexion en cours**, **Caméra indisponible, nouvelles
tentatives en cours** ou **Connexion à la caméra impossible**.

- Caméra éteinte, hors Wi-Fi ou changée d'adresse : vérifier qu'elle répond
  sur le LAN. Une caméra dont l'IPv4 a changé est retrouvée par son numéro de
  série dans les 5 minutes (avertissement « found at a new address » dans le
  journal de HA) ; sinon (recherche LAN filtrée, adresse encore configurée pour
  une autre caméra, caméra jamais connectée depuis Netvue Local 0.18), ⋮ de la caméra →
  **Reconfigurer**, qui sert aussi pour une caméra remplacée par une autre à
  la même adresse (numéro de série réappris).
- Les erreurs passagères sont réessayées sans fin, de plus en plus espacées
  ([délais](./netvue-connections-and-reconnection.md#reconnexion)) ; la
  session reste `supervising`.

### Direct refusé par la caméra

La caméra répond à la demande de direct par une erreur (`A=11`) ; le code est
dans l'attribut `last_error` (ou `details`) du **Diagnostic caméra**. Le plus
souvent `camera session limit reached (SESSIONS_LIMIT_EXCESS)` : la caméra a
trop de sessions (application Netvue ouverte, autre client local). Fermer
l'autre client ; le pont réessaie seul.

### Image figée, saccadée ou très lente

- **Images par seconde** sous 3 : la caméra n'envoie que des images-clés
  après une congestion Wi-Fi ; le pont redemande le flux et la cadence
  revient en général en quelques secondes.
- **Flux vidéo ralenti ou interrompu** : plus de 10 s sans image. Au-delà de
  30 s, le pont ferme et reconnecte la session.
- Rapprocher la caméra du point d'accès améliore le débit (capteur **Débit
  vidéo**, désactivé par défaut : l'activer dans la section **Diagnostic** de
  l'appareil).

### Flux vidéo indisponible alors que la session tourne

La session est `supervising` mais le flux RTSP n'annonce pas de vidéo H.264 :
démarrage en cours (moins de 15 s), ou caméra qui n'envoie pas de vidéo.
Lire le journal du pont. Si la session passe en échec (**Flux vidéo
interrompu ou pas prêt**), le pont la relance chaque minute ; corriger puis
**Relancer la session du pont** pour ne pas attendre.

### Caméra qui décroche du Wi-Fi

La caméra disparaît du réseau par moments, l'image saccade (moins de 3
images/s) ou le délai dépasse la seconde, alors que les autres caméras vont
bien. Test : arrêter sa session (`POST /api/v1/cameras/<ip>/stop`) quelques
minutes en mesurant un `ping` vers la caméra, puis la relancer (`…/start`).

- Joignable sans perte une fois arrêtée : sa liaison Wi-Fi ne suffit pas pour
  la HD et le sous-flux (environ 2,3 Mbit/s). Passer la caméra en **SD
  seulement** (⋮ → **Reconfigurer**), ou améliorer le Wi-Fi.
- Elle décroche même arrêtée : signal ou alimentation (adaptateur, câble).

Un répéteur Wi-Fi sans fil divise le débit : en relier un à la box par câble
ou CPL près de la caméra est la solution la plus durable.

### Détection Frigate indisponible

Le sous-flux `_sd` ne reçoit plus d'images : Frigate ne détecte plus rien et
n'envoie plus d'alertes, même si le direct fonctionne. La caméra refuse
souvent une deuxième session (application Netvue ouverte, limite de
sessions). Le pont réessaie toutes les minutes ; la cause est dans l'attribut
`sub_stream.error` du statut du pont et dans son journal.

### Le lecteur n'a pas d'image

- go2rtc doit être actif dans HA (`default_config:` ou section `go2rtc:`) ;
  sinon HA ne propose que HLS.
- Vérifier que **Caméra indisponible** est à `off`.

### Pas de bouton micro, ou le micro ne marche pas

- Activer **Paramètres → Système → Labs → Two-way audio** (HA 2026.11 ou plus).
- Ouvrir HA en **HTTPS** et autoriser le micro dans le navigateur.
- Une seule personne parle à la fois : un autre locuteur est ignoré tant que
  le premier n'a pas fait une courte pause.
- La caméra coupe son propre micro pendant qu'on parle (demi-duplex) : c'est
  normal.
- Avec go2rtc 1.10.0 (HA 2026.12.2), au troisième micro sur un flux resté
  ouvert (reproduit avec des clients RTSP à backchannel, pas avec le micro du
  navigateur), go2rtc peut se reconnecter au pont chaque seconde
  (`can't add track error="wrong response on SETUP"`, puis `start from CONN
  state` ou `EOF`) et le direct reste coupé : redémarrer go2rtc ou HA. Défaut
  de go2rtc, corrigé après 1.10.0 ([compatibilité](./compatibility.md)).

### Le micro ou la vidéo marche sur le LAN mais pas à distance

Le relais distant se règle dans Home Assistant, pas dans Netvue : voir
[Accès distant](./acces-distant.md).

### Une caméra n'apparaît pas dans Frigate

Voir les règles d'ajout automatique dans [Frigate](./frigate.md#ajout-automatique-des-caméras) :
nom déjà pris ou URL Frigate authentifiée (port 8971), signalés par la
réparation **_Caméra_ non ajoutée à Frigate**, caméra retirée volontairement
de Frigate, intégration Frigate absente, ou instance Frigate non choisie
dans Netvue Bridge (⋮ → **Reconfigurer**, section **Frigate** ; réparation
**Choisir l'instance Frigate de Netvue Bridge** s'il y en a plusieurs).

### L'alerte affiche seulement « person » au lieu de la phrase de l'IA

Frigate n'a pas décrit la personne : l'événement n'a pas de description dans
Frigate (**Explorer**). Avec `send_triggers.tracked_object_end: false`, une
personne n'est décrite qu'après 10 images en mouvement ; un passage court
n'est donc jamais décrit. Mettre `tracked_object_end: true` (configuration
recommandée dans [Frigate](./frigate-ia.md)) et
laisser BP2 attendre la description (`wait_for_ai`).

### Frigate redémarre en boucle

Vérifier qu'il trouve sa configuration (`frigate-init` doit l'avoir écrite)
et qu'aucun autre service n'occupe 5005, 1984, 8564, 8971 ou 8555. Augmenter
la limite mémoire (4 Go) si plusieurs caméras la saturent.

## Voir aussi

- [Utilisation dans Home Assistant](./home-assistant.md)
- [Fonctionnement](./fonctionnement.md)
- [Délais de connexion et reconnexion](./netvue-connections-and-reconnection.md)
