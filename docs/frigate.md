# Détection et enregistrement avec Frigate

Cette page décrit le rôle de [Frigate](https://docs.frigate.video/) dans la
stack : détection d'objets, enregistrement par événements et relecture.
Netvue Bridge ne fait rien de cela lui-même.

## Rôle

La stack lance Frigate sur le même nœud, en réseau host. Il lit les flux du
pont — le sous-flux 360p `_sd` pour la détection, le flux 1080p pour
l'enregistrement — sans créer de session caméra supplémentaire. Zones, objets
suivis, relecture, clips et exports se règlent dans Frigate ; les alertes
sur les téléphones, dans les blueprints de
[`mtx26/ha-blueprints`](https://github.com/mtx26/ha-blueprints) (voir
[Alertes sur les téléphones](#alertes-sur-les-téléphones)).

## Configuration de départ

Au premier démarrage, le service `frigate-init` écrit une configuration dans
le volume `frigate-config`, **jamais réécrite ensuite** (on la modifie dans
l'éditeur de Frigate) :

| Réglage | Valeur |
|---|---|
| API interne | `127.0.0.1:5005` (5000 est souvent pris) |
| API go2rtc de Frigate | `127.0.0.1:1984` |
| RTSP du go2rtc de Frigate | `127.0.0.1:8564` (8554 est le pont) |
| Joignables depuis le LAN | `8971` (HTTPS avec identifiants) et `8555` (média WebRTC) seulement |
| Candidat WebRTC | `stun:8555`, pour le direct hors du domicile ([Accès distant](./acces-distant.md)) |
| Détecteur | OpenVINO sur le processeur, sans accélérateur |
| Conservation | Pas d'enregistrement continu ; mouvements 3 jours ; alertes, détections et captures 10 jours |
| MQTT | Désactivé |
| Caméras | Aucune |

Frigate attend cette configuration avant de démarrer : ses valeurs par défaut
prendraient le port 8554 du pont. Son contrôle de santé est remplacé pour
interroger le port 5005, sans quoi Swarm l'arrêterait toutes les cinq minutes.

## Mise en route

1. Ouvrir `https://<nœud>:8971`. Le mot de passe de l'utilisateur `admin`
   figure dans les journaux du service `frigate` au premier démarrage.
2. Brancher MQTT : étapes 1 à 3 de [MQTT](#mqtt).
3. Installer l'intégration **Frigate** par le Marketplace (ex-HACS) avec l'URL
   `http://127.0.0.1:5005` (port interne ; HA partage le réseau host). Elle
   crée les entités caméra, les capteurs d'objets et les événements.
   Choisir ensuite cette instance dans Netvue Bridge (⋮ → **Reconfigurer**,
   section **Frigate**) : voir
   [Ajout automatique des caméras](#ajout-automatique-des-caméras).
4. Régler zones et objets suivis dans Frigate ; pour les alertes sur les
   téléphones, voir [Alertes sur les téléphones](#alertes-sur-les-téléphones).

## MQTT

Frigate publie ses événements sur MQTT ; l'intégration Frigate, les
blueprints BP1 et BP2 et Netvue Bridge (démarrages de Frigate, voir
[Ajout automatique des caméras](#ajout-automatique-des-caméras)) les
reçoivent par l'intégration MQTT de HA. La stack ne
fournit **pas** de broker et sa configuration de départ désactive MQTT. Avec
un broker déjà en place, passer à l'étape 2.

1. **Broker** : dans Portainer, déployer une seconde stack, par exemple
   `mosquitto` (port local `1883` libre sur le nœud) :

   ```yaml
   version: "3.8"
   services:
     mosquitto:
       image: eclipse-mosquitto:2
       networks: [host]
       # Boucle locale seulement : HA et Frigate tournent sur ce nœud.
       command:
         - sh
         - -ec
         - |
           printf 'listener 1883 127.0.0.1\nallow_anonymous true\n' > /tmp/mosquitto.conf
           exec mosquitto -c /tmp/mosquitto.conf
       deploy:
         placement:
           constraints:
             - node.hostname == <NETVUE_NODE>
   networks:
     host:
       external: true
       name: host
   ```

   Remplacer `<NETVUE_NODE>` par le nœud de la stack Netvue. Sans
   identifiants, comme l'API interne de Frigate (`127.0.0.1:5005`) : le
   broker n'est pas joignable depuis le LAN.
2. **Frigate** : dans son éditeur de configuration, remplacer
   `mqtt: enabled: false` par le bloc ci-dessous, puis enregistrer et
   redémarrer. Garder le port `1883` et le préfixe `frigate` par défaut.

   ```yaml
   mqtt:
     enabled: true
     host: 127.0.0.1
   ```

   Un broker protégé demande `user:` et
   `password: "{FRIGATE_MQTT_PASSWORD}"` ; Frigate lit cette valeur dans le
   secret Docker `FRIGATE_MQTT_PASSWORD`, à ajouter au service `frigate`.
3. **Home Assistant** : **Paramètres > Appareils et services > Ajouter une
   intégration > MQTT**, broker `127.0.0.1`, port `1883`, sans identifiants
   (ou ceux du broker).

## Ajout automatique des caméras

Netvue Bridge propose **une seule fois** chaque caméra cochée **Ajouter à
Frigate** (par défaut) à l'instance Frigate choisie dans ses réglages, comme
le ferait l'assistant « Add Camera » de Frigate :

- nom tiré de celui de la caméra dans HA (`Entrée` → `entree`, nom affiché
  `Entrée`) ;
- détection activée sur le sous-flux `_sd` (640×360, 5 images/s) ;
  Frigate 0.18 la laisse éteinte si on ne la demande pas ;
- enregistrement du flux principal avec le son ;
- flux lus là où HA les lit : `rtsp://127.0.0.1:8554/…` pour le pont de la
  machine de HA, lisible seulement par un Frigate sur le réseau de la machine
  du pont ; pour un pont réglé dans **Connexion au pont**, son adresse avec
  les identifiants dérivés du jeton (voir
  [Réseau et sécurité](reseau-et-securite.md#pont-sur-une-autre-machine-que-home-assistant)) ;
- flux go2rtc pour le direct et le micro (voie retour sur une connexion à
  part, son converti en Opus).

**Instance Frigate** : dans l'entrée Netvue Bridge (à l'ajout, ou ⋮ →
**Reconfigurer**, « Réglages de Netvue Bridge »), la section repliable
**Frigate** choisit une entrée de l'intégration Frigate, installée avec son
URL interne. Proposée d'office quand il n'y en a qu'une. Vide : rien n'est
jamais ajouté ni renommé dans Frigate, et le choix **Ajouter à Frigate**
disparaît du formulaire de caméra. Choisir une instance recharge Netvue
Bridge, qui lui propose alors les caméras cochées. À la mise à jour depuis
0.24 ou avant, une entrée prend d'elle-même la seule instance Frigate ; s'il
y en a plusieurs, rien n'est choisi et la réparation **Choisir l'instance
Frigate de Netvue Bridge** invite à le faire. Le pont lui-même ne connaît pas
Frigate (sa liaison Frigate de 0.24 est retirée, voir
[bridge.md](bridge.md#frigate)).

Règles :

- une caméra dont Frigate lit déjà le flux, sous n'importe quel nom, est
  laissée telle quelle ;
- les caméras sont proposées l'une après l'autre, et l'intégration Frigate
  n'est rechargée qu'une fois si l'une d'elles a été ajoutée ;
- une caméra retirée ensuite de Frigate n'y revient pas ;
- un nom déjà pris dans Frigate n'est jamais écrasé ;
- si l'IPv4 d'une caméra change (⋮ → **Reconfigurer**, ou suivi
  automatique), son flux du pont garde son nom : Frigate et ses alertes n'ont
  rien à changer ;
- à la mise à jour depuis Netvue Local antérieur à 0.18, une caméra dont
  Frigate lisait encore l'ancienne adresse (changement pas encore suivi) prend
  le nom de ce flux, sauf s'il est celui d'une autre caméra ;
- renommer une caméra dans HA (**Reconfigurer**, ou page de l'appareil) ou
  dans le pont (le nom revient dans HA) change son nom affiché dans Frigate (`friendly_name`, appliqué sans
  redémarrage) ; son nom Frigate, qui désigne ses enregistrements, ses
  entités et ses alertes, ne change pas ;
- rien d'autre n'est jamais modifié ni supprimé dans Frigate ;
- une URL authentifiée (port 8971) est refusée : donner à l'intégration
  Frigate l'URL du port interne, ou ajouter la caméra avec l'assistant de
  Frigate ;
- une caméra refusée (nom pris, port authentifié…) a une réparation HA
  **_Caméra_ non ajoutée à Frigate**, retirée une fois la caméra dans Frigate ;
  refusée, ou Frigate injoignable, elle est réessayée à chaque chargement de
  Netvue Bridge ;
- le son du direct et le micro de Frigate n'arrivent qu'à son prochain
  redémarrage ;
- si le sous-flux est désactivé sur le pont (`NETVUE_SUB_STREAM=0`), corriger
  l'entrée de détection dans Frigate.

Pour des caméras déjà présentes dans HA avant l'installation de Frigate,
choisir l'instance dans les réglages de Netvue Bridge.

À chaque démarrage de Frigate (message MQTT `frigate/available`, aussi reçu à
chaque chargement de Netvue Bridge ; il faut l'intégration MQTT de HA, voir
[MQTT](#mqtt)), Netvue Bridge retrouve chaque caméra par le flux du pont
qu'elle lit et note son nom Frigate : une caméra renommée dans Frigate, ce qui
le redémarre, est suivie. Il donne aussi à chacune, dans Frigate, le nom
qu'elle a dans HA : un nom affiché changé dans Frigate seul est remplacé par
celui de HA. Frigate s'annonce avant que son API réponde : Netvue Bridge
réessaie pendant une minute.

Les caméras ajoutées ainsi ont deux masques de mouvement, sur l'horloge (en
haut à gauche) et le logo Netvue (en haut à droite) : ils changent l'image
chaque seconde, et Frigate les prendrait pour du mouvement.

### Zones et fausses détections

Sans zone, tout ce que voit la caméra peut donner une alerte : une voiture
dans la rue, un voisin, une voiture garée redétectée chaque fois qu'on passe
devant. Dans Frigate, **Paramètres > Masques et zones**, dessiner une zone sur
la propriété seulement, puis la rendre obligatoire pour les alertes, les
détections, les captures et les descriptions de l'IA :

```yaml
cameras:
  devant:
    zones:
      propriete:
        coordinates: 0.2,0.5,0.8,0.6,0.8,1,0.2,1
    review:
      alerts:
        required_zones: [propriete]
      detections:
        required_zones: [propriete]
    snapshots:
      required_zones: [propriete]
    objects:
      genai:
        required_zones: [propriete]
```

Une zone ne limite pas la détection : Frigate suit les objets dans toute
l'image. Avec les seules alertes limitées, un passant dans la rue devient une
détection, avec une capture et un appel à l'IA pour sa description.
Avec les quatre réglages, il n'apparaît plus que dans **Explorer**. Une zone
peut ne compter que certains
objets (`objects: [car]`) : par exemple une zone au portail pour les
voitures, que les voitures garées n'atteignent pas, et une zone sur la cour
pour les personnes. Frigate refuse une zone du même nom qu'une caméra.

En infrarouge par brouillard, le modèle gratuit de Frigate a pris une voiture
entière pour une personne, et son coffre ouvert pour une autre voiture. Un
filtre de taille (`objects.filters.person.max_area`) écarterait la voiture
(40 à 53 % de l'image), mais une vraie personne près de la caméra en couvrait
déjà 27 % : il risquerait de la manquer. Mieux vaut laisser le verdict de
l'IA écarter ces détections (voir [Descriptions par IA](./frigate-ia.md)).

YOLOv9 (`s` et `t`, 320×320, OpenVINO sur CPU) a été comparé au modèle
gratuit sur 229 objets réels des caméras : pas plus de vraies personnes
trouvées ni de fausses écartées, pour 60 à 100 ms par image au lieu de 13 ms
sur un Ryzen 3 5400U. Le modèle par défaut est gardé.

## Alertes sur les téléphones

Netvue Bridge n'envoie aucune notification depuis 0.23.0. Les alertes Frigate
des caméras Netvue se font avec le blueprint **BP2 « Frigate Smart
Notifications »** ([#25](https://github.com/mtx26/netvue-bridge/issues/25)) de [`mtx26/ha-blueprints`](https://github.com/mtx26/ha-blueprints)
([guide](https://github.com/mtx26/ha-blueprints/blob/main/docs/frigate_smart_notifications.fr.md)) : une notification par revue Frigate et par téléphone selon
des règles (caméras, objets, présence, horaires, délai, priorités lues dans
la description de l'IA). Le blueprint **BP1** du même dépôt
([guide](https://github.com/mtx26/ha-blueprints/blob/main/docs/bp1.fr.md),
[#34](https://github.com/mtx26/netvue-bridge/issues/34)) marque les faux
positifs d'après le verdict de l'IA ; BP2 peut les écarter. Les deux
demandent MQTT (voir [MQTT](#mqtt)) et lisent la réponse JSON de l'IA de
Frigate ([Descriptions par IA](./frigate-ia.md#réponse-json-lue-par-les-blueprints)).

À la mise à jour vers 0.23.0, les options d'alertes de Netvue Bridge
(téléphones, caméras, objets, heures, absence, délai, attente de l'IA, page) sont
supprimées au premier chargement, et les alertes « caméra hors ligne » ne
partent plus : régler BP2, et pour une caméra coupée, une automatisation sur
le capteur **Caméra indisponible**
([exemple](./home-assistant.md#exemple--alerte--caméra-indisponible-)). Les
sous-étiquettes `fausse alerte` déjà écrites restent dans Frigate.

Un objet n'est vu que si Frigate le suit (`objects.track`). Les caméras que
Netvue Bridge ajoute à Frigate suivent `person`, `car`, `dog` et `cat` ; pour
une caméra ajoutée avant, ou un autre objet, l'ajouter dans l'éditeur de
configuration de Frigate. Le modèle de détection gratuit de Frigate ne
connaît pas les colis ni les livreurs : il faut un modèle
[Frigate+](https://frigate.video/plus/) (`package`, `amazon`, `ups`,
`fedex`, `dhl`…).

## Mesures et limites

Mesure locale (une caméra, scène calme, essai de 150 s) : 5 images/s
analysées, environ 10 ms par inférence, 5 à 9 % d'un cœur et 1,1 Go de
mémoire. La limite du service est de 4 Go, caches en mémoire compris ; la
recherche par texte ajoute environ 1,5 Go. La relever si plusieurs caméras la
saturent. Les enregistrements occupent le
volume `frigate-media` ; régler leur conservation selon le disque.

Si la caméra refuse la seconde session (sous-flux), le pont la retente chaque
minute et Frigate n'a pas de flux de détection entre-temps.

**Niveau de preuve** (détail dans [Compatibilité](./compatibility.md#frigate)) :

- détection et enregistrement réels, en production depuis le 08/12/2026 :
  trois caméras détectées à 5 i/s ([phase 78](../findings/phase78-audit-connexions.md)) ;
  le 14/12/2026, 40 revues terminées et environ 36 Go d'enregistrements
  (lecture passive de la production) ;
- micro par le go2rtc de Frigate : réel (page Caméras de Frigate, en 4G,
  [#53](https://github.com/mtx26/netvue-bridge/issues/53)) ;
- ajout automatique des caméras par l'intégration : couvert par des tests
  automatiques seulement ; en production, les caméras existaient déjà dans
  Frigate.

## Voir aussi

- [Installation](./installation.md)
- [Fonctionnement](./fonctionnement.md)
- [Dépannage](./depannage.md)
- [Documentation Frigate](https://docs.frigate.video/) et son
  [intégration Home Assistant](https://docs.frigate.video/integrations/home-assistant)
