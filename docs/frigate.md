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
| Candidat WebRTC | `stun:8555` : adresse publique trouvée par STUN, annoncée sur 8555 ; démarrage du direct en 4G en environ 0,5 s (#53). N'ouvre aucun port ; utile seulement si la box redirige 8555 ou garde ce port en traduisant l'adresse |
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
3. Installer l'intégration **Frigate** par HACS avec l'URL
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
  [Installation](installation.md#variante--home-assistant-sur-une-autre-machine)) ;
- flux go2rtc pour le direct et le micro (voie retour sur une connexion à
  part, son converti en Opus).

**Instance Frigate** : dans l'entrée Netvue Bridge (à l'ajout, ou ⋮ →
**Reconfigurer**, « Réglages du pont Netvue »), la section repliable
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
- à la mise à jour depuis une version antérieure à 0.18, une caméra dont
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
le terrain seulement, puis la rendre obligatoire pour les alertes, les
détections, les captures et les descriptions de l'IA :

```yaml
cameras:
  entree:
    zones:
      terrain:
        coordinates: 0.2,0.5,0.8,0.6,0.8,1,0.2,1
    review:
      alerts:
        required_zones: [terrain]
      detections:
        required_zones: [terrain]
    snapshots:
      required_zones: [terrain]
    objects:
      genai:
        required_zones: [terrain]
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
l'IA écarter ces détections (voir [Descriptions par IA](#descriptions-par-ia-facultatif)).

YOLOv9 (`s` et `t`, 320×320, OpenVINO sur CPU) a été comparé au modèle
gratuit sur 229 objets réels des caméras : pas plus de vraies personnes
trouvées ni de fausses écartées, pour 60 à 100 ms par image au lieu de 13 ms
sur un Ryzen 3 5400U. Le modèle par défaut est gardé.

## Alertes sur les téléphones

Netvue Bridge n'envoie aucune notification depuis 0.23.0. Les alertes Frigate
des caméras Netvue se font avec le blueprint **BP2 « Frigate Smart
Notifications »** de [`mtx26/ha-blueprints`](https://github.com/mtx26/ha-blueprints)
([guide](https://github.com/mtx26/ha-blueprints/blob/main/docs/frigate_smart_notifications.fr.md)) : une notification par revue Frigate et par téléphone selon
des règles (caméras, objets, présence, horaires, délai, priorités lues dans
la description de l'IA). Le blueprint **BP1** du même dépôt
([guide](https://github.com/mtx26/ha-blueprints/blob/main/docs/bp1.fr.md)) marque les faux positifs d'après le verdict de l'IA ; BP2
peut les écarter. Les deux lisent la réponse JSON décrite plus bas et
demandent MQTT (voir [MQTT](#mqtt)).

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

### Descriptions par IA (facultatif)

Frigate peut faire décrire chaque objet suivi par une IA générative ; BP2
met alors cette description dans la notification, et BP1 lit son verdict
(voir [Alertes sur les téléphones](#alertes-sur-les-téléphones)). La
description arrive après quelques secondes de mouvement, une fois par objet.

Le fournisseur, le modèle, les objets décrits, le prompt et le format de la
réponse se règlent **dans Frigate** ([configuration GenAI de
Frigate](https://docs.frigate.video/configuration/genai/genai_config/)).
Netvue Bridge ne les modifie pas et ne lit pas les descriptions ; les
blueprints les reçoivent par MQTT (`frigate/tracked_object_update`, type
`description`). Frigate n'a pas de bascule automatique d'un fournisseur à
l'autre : si l'IA locale est en panne, rien ne part vers un service distant
(un seul fournisseur par rôle, code de Frigate 0.18.4).

Le message porte `{"type": "description", "id", "description", "camera"}`,
sans le label de l'objet (code de Frigate 0.18.4) : le label vient de
l'événement. Les deux blueprints (#34, #25) rejoueront un même jeu de
réponses synthétiques (priorités, structure, écritures, réponses tardives, JSON
compact ou indenté ; une chaîne `"true"` n'y vaut jamais le booléen `true`),
dans `tests/fixtures/contract-26.json` de
[`mtx26/ha-blueprints`](https://github.com/mtx26/ha-blueprints).

#### Trois parcours

| Parcours | Images | Ce qu'il faut régler |
|---|---|---|
| **Sans IA générative** | Restent sur le serveur | Rien : `objects.genai` absent ou `enabled: false`. Les alertes partent sans description |
| **IA locale** (Ollama, llama.cpp) | Restent sur le réseau local | Un serveur d'IA avec un modèle de vision, par exemple Ollama, et son adresse dans `genai` |
| **Fournisseur distant** (Gemini, OpenAI, Azure OpenAI) | Quittent le réseau local | Un compte chez le fournisseur, choisi explicitement, et sa clé en secret Docker |

Ollama sur une autre machine du réseau, avec une réponse JSON imposée
(`format` reçoit le schéma ; exemple non essayé, le modèle doit lire les
images et suivre un schéma) :

```yaml
genai:
  local:
    provider: ollama
    base_url: http://192.168.1.30:11434
    model: qwen2.5vl:7b
    roles: [descriptions]
    runtime_options:
      format:
        type: object
        properties:
          person: {type: boolean}
          delivery: {type: boolean}
          description: {type: string}
        required: [person, delivery, description]
```

Avec Google Gemini (parcours essayé sur les caméras réelles) :

1. Créer une clé sur [Google AI Studio](https://aistudio.google.com/apikey)
   et activer la facturation du projet : l'offre gratuite limite trop les
   requêtes pour Frigate, et Google peut y utiliser les images.
2. Dans Portainer, **Secrets > Add secret** : nom `FRIGATE_GEMINI_API_KEY`,
   valeur la clé. Frigate lit seul les secrets dont le nom commence par
   `FRIGATE_` ; la clé n'apparaît ni dans la configuration ni dans
   l'environnement.
3. Donner ce secret au service `frigate` de la stack, puis la mettre à jour :

   ```yaml
   services:
     frigate:
       secrets:
         - FRIGATE_GEMINI_API_KEY
   secrets:
     FRIGATE_GEMINI_API_KEY:
       external: true
   ```

   Il n'est pas dans `deployment/go-stack.yaml`, qui ne démarrerait plus sans
   ce secret : le rajouter après chaque reprise du fichier.
4. Dans l'éditeur de configuration de Frigate, ajouter le fournisseur :

   ```yaml
   genai:
     gemini:
       provider: gemini
       api_key: "{FRIGATE_GEMINI_API_KEY}"
       # gemini-2.5-flash est refusé aux nouveaux comptes. Mesuré dans Frigate :
       # 4 s par description avec flash-lite et une réflexion « low » (chien et
       # objets portés vus), 40 s avec gemini-3.5-flash, sans gain net.
       model: gemini-3.5-flash-lite
       roles: [descriptions]
       runtime_options:
         thinking_config:
           thinking_level: low
         response_mime_type: application/json
         response_json_schema:
           type: object
           properties:
             person: {type: boolean, description: "Une vraie personne est visible."}
             delivery: {type: boolean, description: "Livreur ou facteur avec colis ou courrier."}
             description: {type: string, description: "La phrase demandée, en français."}
           required: [person, delivery, description]
           propertyOrdering: [person, delivery, description]
   ```

OpenAI et Azure OpenAI reçoivent de même `runtime_options.response_format`
(`type: json_schema`, avec `strict: true` et `additionalProperties: false`) ;
non essayé. llama.cpp ignore `runtime_options` pour les descriptions dans
Frigate 0.18.4 : le JSON n'y est demandé que par le prompt. La réponse JSON
s'applique à toutes les requêtes du fournisseur au rôle `descriptions`, y
compris les résumés de revue : ne pas lui donner aussi le rôle `chat`, ni
activer `review.genai` sur une caméra, sinon ces réponses en texte
casseraient.

#### Réponse JSON lue par les blueprints

Les blueprints décident avec les booléens de la réponse, jamais d'après la
phrase ; seuls de vrais booléens comptent (une chaîne `"true"` ne vaut rien) :

| Champ | Sens | Absent |
|---|---|---|
| `description` (texte, obligatoire) | La phrase affichée dans la notification (BP2) | BP2 affiche les objets, comme une alerte classique ; BP1 conserve l'objet |
| Nom du type de l'objet : `person`, `car`, `dog`… (booléen) | Verdict de BP1 : `false` marque l'objet comme faux positif, `true` retire la marque | Pas de verdict : l'objet est conservé |
| `delivery` (booléen, facultatif) | Priorité de BP2 (`priority_fields`, `[delivery]` par défaut), qui peut passer outre les heures, la présence et le délai | Pas de priorité |

Le détail est dans les guides de [BP1](https://github.com/mtx26/ha-blueprints/blob/main/docs/bp1.fr.md) et de [BP2](https://github.com/mtx26/ha-blueprints/blob/main/docs/frigate_smart_notifications.fr.md).

Exemple de configuration, avec le prompt réglé sur les caméras réelles pour
les personnes (Netvue Local 0.21, Gemini). `objects.genai` se place à côté du
fournisseur. Frigate remplace `{label}` par le type de l'objet décrit : toute
autre accolade du prompt doit être doublée (`{{`), sinon Frigate refuse la
description.

```yaml
objects:
  genai:
    enabled: true
    objects: [person]
    send_triggers:
      # À la fin du suivi : un passage court (moins de 10 images en
      # mouvement) n'est jamais décrit sans elle. Une personne qui reste est
      # décrite dès 10 images, puis à sa sortie ; ce second texte remplace
      # le premier sans faire sonner.
      tracked_object_end: true
      after_significant_updates: 10
    prompt: |
      Un détecteur automatique a signalé : {label}, sur ces images d'une caméra de surveillance de maison, dans l'ordre chronologique. Il se trompe parfois : reflets, brouillard, pluie, phares ou autre objet.
      person : true si une vraie personne est visible sur au moins une image, même floue ou blanchie par l'éclairage infrarouge de nuit ; sinon false, même si une voiture, un tas de bois, un sac ou un autre objet occupe l'image.
      delivery : true seulement si un livreur ou un facteur apporte ou dépose un colis ou du courrier : tenue, gilet ou logo de transporteur, camionnette de livraison, colis déposé devant la porte, courrier mis dans la boîte aux lettres. Quelqu'un de la maison qui porte un carton ou charge sa voiture n'est pas une livraison. En cas de doute, false.
      description : une phrase courte en français (moins de 120 caractères) qui dit ce que fait l'objet signalé. Pour une personne : son geste principal, ce qu'elle porte ou manipule, nommé précisément s'il est reconnaissable (bûches, seau, carton…), l'animal qui l'accompagne, le véhicule qu'elle utilise. Dis « une personne » ou « des personnes », sans deviner le genre ni décrire les vêtements. Ne mentionne un élément du décor (voiture garée, serre, abri) que si elle s'en sert, et rien de ce qui est absent. N'invente rien : si un geste n'est pas clair, décris ce qui se voit. Si le champ de l'objet signalé ({label}) est false, dis en quelques mots ce qui a trompé le détecteur.
```

Dans le schéma des exemples, `delivery` peut être retiré ou d'autres champs
ajoutés. Pour un autre objet décrit (`car`…), ajouter son booléen au schéma et
sa ligne au prompt. Seul le prompt des personnes a été réglé sur les caméras réelles,
avec Gemini.

**Mise à jour depuis Netvue Local 0.21** : ces versions écrivaient elles-mêmes
le prompt, le schéma et `objects.genai.objects` dans Frigate. Ces réglages
restent dans sa configuration et continuent de fonctionner ; ils se modifient
désormais dans l'éditeur de Frigate.

Dans **Explorer**, Frigate montre la réponse JSON, et la recherche par texte
l'indexe telle quelle. Son éditeur de description ne change que Frigate : la
version 0.18.4 ne publie pas le texte modifié sur MQTT, et les blueprints ne
le voient pas.

Le flux HD n'améliore pas nettement les descriptions : Frigate découpe la
personne dans les images de détection, et c'est le flou de mouvement, pas la
définition, qui limite les détails. Détecter sur le flux HD en 1280×720 donne
en revanche des captures de notification plus nettes et voit les objets plus
petits. Mesuré : décoder le flux HD coûte 8 % d'un cœur par caméra contre 1 %
pour le sous-flux, et environ 30 Mo de `/dev/shm` par caméra (256 Mo dans la
stack) :

```yaml
cameras:
  garage:
    ffmpeg:
      inputs:
        - path: rtsp://127.0.0.1:8554/netvue_ab12cd34
          roles: [detect, record]
    detect:
      width: 1280
      height: 720
```

Une caméra réglée en « SD seulement » n'a pas de flux HD : elle reste en
640×360.

Pour retrouver un passage par sa description (« colis »), activer la
recherche par texte de Frigate, calculée sur le serveur : ajouter

```yaml
semantic_search:
  enabled: true
  model_size: small
  # true une seule fois pour indexer les passages déjà enregistrés.
  reindex: true
```

puis, après le redémarrage, remettre `reindex: false`. La recherche se fait
dans **Explorer**. Le modèle (jina-clip-v1, téléchargé au premier démarrage)
occupe environ 1,5 Go de mémoire.

Chaque objet décrit coûte une requête, de l'ordre d'un dixième de centime
avec `gemini-3.5-flash-lite`. Sans `objects.genai.objects`, Frigate décrit
tous les objets suivis (personne, voiture, chien et chat sur une caméra ajoutée
par Netvue Bridge) : une requête par voiture qui se gare ou chat qui passe.
Quand Google est surchargé (erreur 503), Frigate
réessaie jusqu'à trois fois ; si la description manque malgré tout, BP2
notifie à la fin de son attente, sans elle. Les descriptions apparaissent aussi
dans Frigate (**Explorer**).

## Mesures et limites

Mesure locale (une caméra, scène calme, essai de 150 s) : 5 images/s
analysées, environ 10 ms par inférence, 5 à 9 % d'un cœur et 1,1 Go de
mémoire. La limite du service est de 4 Go, caches en mémoire compris ; la
recherche par texte ajoute environ 1,5 Go. La relever si plusieurs caméras la
saturent. Les enregistrements occupent le
volume `frigate-media` ; régler leur conservation selon le disque.

Déployé en production depuis le 8 décembre 2026. Lu en production le 14/12
(audit des connexions, [phase 78](../findings/phase78-audit-connexions.md)) :
détection à 5 i/s sur les trois caméras, enregistrements continus et revues.
Reste à valider en réel : l'ajout automatique des caméras en production. Le micro par le go2rtc de Frigate est constaté en réel
(page Caméras de Frigate, en 4G, #53) et dans un essai isolé. Si la caméra refuse la
seconde session (sous-flux), le pont la retente chaque minute et Frigate n'a
pas de flux de détection entre-temps.

## Voir aussi

- [Installation](./installation.md)
- [Fonctionnement](./fonctionnement.md)
- [Dépannage](./depannage.md)
- [Documentation Frigate](https://docs.frigate.video/) et son
  [intégration Home Assistant](https://docs.frigate.video/integrations/home-assistant)
