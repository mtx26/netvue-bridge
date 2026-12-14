# Utilisation dans Home Assistant

Cette page décrit l'intégration **Netvue Bridge** au quotidien : gérer les
caméras, lire les entités, regarder et parler, créer une alerte et télécharger
les diagnostics. L'installation est décrite dans [Installation](./installation.md).

## Organisation

L'intégration a **une seule entrée, Netvue Bridge** (le pont). Chaque caméra
est une sous-entrée de cette entrée et possède son propre appareil et ses
entités ; ces appareils sont rattachés à celui du pont, **Netvue Bridge**.
Home Assistant ne parle jamais le protocole Netvue : il pilote l'API locale du
pont, qui fait la découverte, l'authentification et la réception vidéo.

**Le pont tient la liste des caméras ; Home Assistant la suit et la pilote.**
Un seul coordinateur interroge le pont toutes les 30 s (`GET /api/v1/status`),
puis sonde le flux RTSP de chaque caméra :

- une caméra ajoutée au pont (dans son [interface web](./bridge.md#interface-web)
  ou par l'API) devient une sous-entrée de HA, nommée comme dans le pont
  (sinon d'après son nom de flux), avec ses entités ; elle est aussi proposée
  à Frigate, comme si **Ajouter à Frigate** était coché ;
- une caméra retirée du pont disparaît de HA, avec son appareil et ses
  entités ;
- une nouvelle adresse, qualité ou un nouveau nom dans le pont est recopié
  dans HA, sans rien renvoyer au pont.

Une caméra est reconnue par son nom de flux, qui ne change jamais : ses
entités et leurs `entity_id` restent. Ajouter, reconfigurer ou supprimer une
caméra dans HA modifie le pont, sur place ; la dernière écriture l'emporte.

Un pont d'une autre identité (`instance_id` : autre pont, ou volume `/data`
perdu) reçoit d'abord les caméras de HA, avec leurs noms ; HA ne supprime ni
n'ajoute rien tant que le pont ne les a pas toutes (un conflit d'adresse est
signalé dans le journal). Un pont plus ancien que l'intégration est seulement
lu : réparation **Pont Netvue à mettre à jour**.

## Gérer les caméras

| Action | Où | Effet |
|---|---|---|
| Ajouter | Page de l'intégration → **Ajouter une caméra**, ou l'interface web du pont | Recherche LAN par le pont, liste des caméras trouvées non configurées ; saisie libre d'une IPv4 privée possible ; un nom. Le pont l'ajoute et démarre la session ; un refus du pont (adresse prise) s'affiche dans le formulaire |
| Renommer, changer l'IPv4 ou la qualité | ⋮ de la caméra → **Reconfigurer**, page de l'appareil (nom seul) ou interface web du pont | Le pont change la caméra sur place : même nom de flux, que Frigate continue de lire. Le nom est le même dans le pont, HA et Frigate ; un nom changé dans le pont remplace celui de la page de l'appareil. Changer l'IPv4 ou la qualité redémarre la session (voir ci-dessous) |
| Supprimer | ⋮ de la caméra → **Supprimer**, ou l'interface web du pont | Caméra retirée du pont, entités et appareil retirés de HA |
| Choisir l'instance Frigate | ⋮ de l'entrée Netvue Bridge → **Reconfigurer → Frigate** | Entrée de l'intégration Frigate qui reçoit les caméras ; vide, rien n'est ajouté ni renommé dans Frigate (voir [Frigate](./frigate.md#ajout-automatique-des-caméras)) |
| Changer de pont | ⋮ de l'entrée Netvue Bridge → **Reconfigurer → Connexion au pont** | Le nouveau pont reçoit les caméras de HA (entités et noms de flux gardés), puis HA suit sa liste ; l'ancien pont garde les siennes ; jeton d'API à ressaisir ([réseau et sécurité](./reseau-et-securite.md#pont-sur-une-autre-machine-que-home-assistant)) |
| Supprimer l'intégration | ⋮ de l'entrée Netvue Bridge → **Supprimer** | Le pont garde ses caméras et leurs sessions |

Désactiver ou recharger l'intégration **ne coupe pas** les sessions du pont :
Frigate continue de lire les flux.

**Nom du flux.** Ajoutée depuis HA, une caméra reçoit un nom de flux tiré de
son numéro de série, que le pont lit sur le réseau local : `AB12CD34` donne
`netvue_ab12cd34`, servi sur `rtsp://127.0.0.1:8554/netvue_ab12cd34` (et
`…_sd` pour le sous-flux). Sans numéro de série connu (caméra que la
recherche du pont n'a pas trouvée), le nom vient de l'adresse
(`netvue_192_168_1_20`). Ajoutée dans la page web du pont, elle prend par
défaut le nom tiré de l'adresse, modifiable dans **Avancé** ; par l'API, le
client choisit le nom. Le nom ne change plus ensuite, ni avec l'adresse ni
avec le nom de la caméra. Aucune URL, aucun port ni identifiant n'est à
saisir. Une même adresse, ou un même numéro de série, ne peut être configuré
qu'une fois ; un nom déjà pris reçoit `…_2`.

**Changement d'adresse suivi.** Netvue Bridge retient le numéro de série que
le pont lit sur chaque caméra :

- une caméra qui ne répond plus à son adresse (session « indisponible »), ou
  à l'adresse de laquelle répond une autre caméra, est recherchée sur le LAN
  par le pont, au plus une fois toutes les 5 minutes ;
- trouvée ailleurs, HA change son adresse dans le pont, comme avec
  **Reconfigurer** : même flux, mêmes entités ; le journal de HA l'indique
  (avertissement « found at a new address ») ;
- deux caméras qui ont échangé leurs adresses sont retirées du pont puis
  rajoutées chacune à sa nouvelle adresse, avec leur nom et leur qualité ;
- une adresse encore configurée pour une caméra qui ne bouge pas n'est
  jamais prise, et une caméra connue trouvée à une nouvelle adresse n'est pas
  proposée par **Ajouter une caméra** ;
- **Reconfigurer**, ou une adresse changée dans le pont, fait réapprendre le
  numéro de série à l'adresse donnée (autre caméra, ou caméra remplacée) ;
- sans HA, le pont continue d'appeler l'ancienne adresse. Un bail DHCP fixe
  pour chaque caméra reste conseillé.

**Qualité vidéo** (ajout ou **Reconfigurer**) :

- **HD (1080p)**, par défaut : deux sessions par caméra, le flux principal
  1080p (environ 2 Mbit/s) et le sous-flux 360p `_sd` pour la détection ;
- **SD seulement (360p, Wi-Fi faible)** : une seule session 360p (environ
  0,3 Mbit/s), servie sous les deux noms. Direct, enregistrement et détection
  sont en 360p ; Frigate n'a rien à changer. Pour une caméra qui décroche du
  Wi-Fi en HD : sans vidéo elle reste joignable, avec deux flux elle sature
  sa liaison (voir [Dépannage](depannage.md#caméra-qui-décroche-du-wi-fi)).

**Ajouter à Frigate** (ajout ou **Reconfigurer**, coché par défaut) : la
caméra est proposée à l'instance Frigate choisie dans les réglages du pont
(voir [Frigate](frigate.md#ajout-automatique-des-caméras)). Décochée, rien
n'est ajouté ; rien n'est jamais retiré de Frigate. Sans instance choisie, ce
choix n'apparaît pas.

La recherche LAN envoie une diffusion UDP sur le réseau de `NETVUE_SOURCE` et
attend 2 s ; elle ne démarre aucune session. Une liste vide ne prouve pas
l'absence de caméra (diffusion filtrée, modèle non pris en charge) : saisir
alors l'adresse.

## Entités d'une caméra

| Entité | Type | Contenu |
|---|---|---|
| Netvue | Caméra | Direct, son et micro par le go2rtc de HA ; image instantanée. Nommée `Salon Netvue` (`camera.salon_netvue`), pour laisser `camera.salon` à la caméra de l'intégration Frigate |
| Caméra indisponible | Capteur binaire (problème) | `on` quand le flux RTSP du pont n'annonce pas de vidéo H.264 : pratique pour les alertes |
| Détection Frigate indisponible | Capteur binaire (problème) | `on` quand le sous-flux `_sd`, sur lequel Frigate détecte, ne reçoit plus d'images ; inconnu sans sous-flux ; en SD seulement, suit le flux unique, qui sert aussi la détection |
| État de la session | Capteur (diagnostic, désactivé par défaut) | `supervising`, `stopping`, `stopped`, `failed` ; attribut `error` en cas d'échec. Le Diagnostic caméra montre déjà ces états |
| Diagnostic caméra | Capteur (diagnostic) | Cause lisible, voir ci-dessous |
| Images par seconde | Capteur | Cadence publiée du flux principal ; sous 3, images-clés seules |
| Débit vidéo | Capteur (diagnostic, désactivé par défaut) | kbit/s reçus de la caméra |
| Résolution | Capteur (diagnostic, désactivé par défaut) | Par exemple `1920×1080` ; indisponible avant la première image |
| Relancer la session du pont | Bouton (configuration) | Action du pont, pas de la caméra : arrête puis relance la session, pour reconnecter la caméra sans attendre. Indisponible pendant un arrêt en cours |

Les capteurs désactivés par défaut (depuis 0.22.0) restent actifs sur une
installation qui les avait déjà ; ailleurs, les activer dans la fiche de
l'appareil, section **Diagnostic**. Aucune commande matérielle de la caméra
(veille, redémarrage, confidentialité) n'est proposée : aucune n'est confirmée
par modèle sur le LAN ([commandes](./netvue-commands.md)).

Le capteur binaire « Flux RTSP H.264 disponible », inverse exact de
**Caméra indisponible**, a été retiré : il est supprimé des installations
existantes au chargement de l'intégration.

Les miniatures (image demandée à une taille donnée : cartes, badges) sont
prises par le FFmpeg de HA sur le sous-flux 360p `_sd` tant que le pont le dit
connecté, puis réduites par HA : une carte affiche au plus du 640×360. Une
image demandée sans taille (action `camera.snapshot`, notifications) vient du
flux principal, par le go2rtc de HA ; de même toute image sans sous-flux (SD
seulement, `NETVUE_SUB_STREAM=0`, sous-flux coupé). Pour le petit badge 80×80
à côté du nom, l'image entière est inscrite sur fond noir, sans déformation ;
les autres captures ne sont pas modifiées. Sans vidéo, cadence et débit
valent 0. Pendant les reconnexions automatiques,
la session reste `supervising` : c'est le **Diagnostic caméra** qui montre la
reprise.

### États du Diagnostic caméra

| État | Signification |
|---|---|
| Fonctionnement normal | Flux publié |
| Flux vidéo ralenti ou interrompu | Plus de 10 s sans image ; la session reste ouverte |
| Reconnexion en cours | Le pont réessaie, de plus en plus espacé ([délais](./netvue-connections-and-reconnection.md#reconnexion)) |
| Caméra indisponible, nouvelles tentatives en cours | Trois échecs de suite ; le pont continue |
| Direct refusé par la caméra | La caméra répond par une erreur à la demande de direct (`A=11`), le plus souvent sa limite de sessions ; le pont réessaie. Code dans `last_error` ou `details` |
| Flux vidéo rétabli | Pendant 35 s après une reprise |
| Flux vidéo indisponible | Session active mais pas de flux RTSP H.264 |
| Pont Netvue indisponible | API du pont injoignable |
| Authentification refusée | Échec définitif : login refusé |
| Connexion à la caméra impossible | Échec définitif de connexion |
| Publication RTSP impossible | Échec définitif côté RTSP |
| Données caméra invalides | Protocole ou H.264 invalide |
| Flux vidéo interrompu ou pas prêt | Échec définitif du flux vidéo |
| Arrêt en cours, Session arrêtée, Échec de la session, État de session inconnu | État de la session |

Attributs : `connection_state`, `reconnection_count`, `last_error`,
`details` (diagnostic technique), et si le
pont les fournit `connection_port`, `wifi_ssid` et `capabilities`
(`audio`, `flip`, `light`, `sd_card` ; une capacité absente est inconnue, pas
fausse). Ces valeurs ne sont pas journalisées. L'heure de la dernière image et
la durée de coupure, qui changent à chaque interrogation, ne sont pas reprises :
l'état n'est écrit dans l'historique que lorsqu'il change (statut du pont pour
les consulter).

Après un échec définitif, le pont relance la session toutes les minutes
([supervision](./fonctionnement.md#supervision-et-reconnexions)) ; corriger la
cause puis appuyer sur **Relancer la session du pont** pour ne pas attendre.
Voir [Dépannage](./depannage.md).

### Fiche appareil

Si le pont les fournit, l'appareil indique le fabricant **Netvue**, le numéro
de série et le firmware ; aucun modèle n'est déduit. Une valeur absente d'une
réponse ne remplace pas la dernière valeur connue. Le numéro de série ne
désigne pas l'appareil (deux caméras de même série restent deux appareils) ;
il nomme son flux et sert à la suivre quand elle change d'adresse (voir plus haut).

## Appareil du pont

L'appareil **Netvue Bridge** porte la version du pont : `X.Y.Z` pour une
image stable, le commit pour `edge`, `dev` pour une compilation locale. Elle
est mise à jour quand elle change ; pendant une coupure du pont, la dernière
connue reste affichée. Il a une entité :

| Entité | Type | Contenu |
|---|---|---|
| Connectivité | Capteur binaire (connectivité, diagnostic) | `on` quand la dernière lecture de l'API du pont (toutes les 30 s) a réussi ; pratique pour une alerte « pont injoignable » |

## Regarder et parler

Le lecteur est celui de Home Assistant (carte **Image** ou **Entité**, boîte
de dialogue de la caméra) ; vidéo, son et micro passent par le **go2rtc intégré
à HA** à partir du flux RTSP du pont. Pour une chronologie Frigate dans un
tableau de bord, [Advanced Camera Card](https://github.com/dermotduffy/advanced-camera-card)
fonctionne aussi.

Pour le micro :

1. Activer **Paramètres → Système → Labs → Two-way audio** (HA 2026.11 ou plus).
2. Ouvrir Home Assistant en **HTTPS** (le navigateur refuse le micro sinon).
3. Appuyer sur le micro du lecteur et autoriser le navigateur.

Comportement :

- La caméra est en **demi-duplex** : son micro est coupé pendant qu'on parle.
- Plusieurs personnes peuvent regarder en même temps, mais **une seule parle**
  à la fois.
- La parole s'ouvre dès qu'on parle et se referme après un court silence ;
  une parole continue est bornée. Un micro coupé dans le navigateur compte
  comme du silence ([valeurs](./netvue-connections-and-reconnection.md#direct-et-push-to-talk)).
- Appuyer sur le micro ne recrée jamais la session caméra ; une erreur de
  parole ne coupe pas la vidéo.

Validé en réel le 09/12/2026 : son audible sur le haut-parleur depuis le
navigateur et l'iPhone, sur le LAN. Hors du domicile, le relais est celui de
HA ([Accès distant](./acces-distant.md)), pas encore essayé en réel avec le
micro. Le micro est proposé pour toute caméra mais n'est confirmé que sur des
Vigil, en alternat : le duplex simultané n'est pas démontré et les messages
vocaux préenregistrés ne sont pas prévus.

## Exemple : alerte « caméra indisponible »

Netvue Bridge n'envoie aucune notification (depuis 0.23.0). Le capteur
**Caméra indisponible** sert directement de déclencheur. Un délai évite les
fausses alertes pendant une reconnexion courte :

```yaml
alias: Alerte caméra Entrée indisponible
triggers:
  - trigger: state
    entity_id: binary_sensor.entree_camera_indisponible
    to: "on"
    for:
      minutes: 2
actions:
  - action: notify.notify
    data:
      title: Caméra Entrée
      message: >-
        Flux indisponible depuis 2 minutes
        ({{ states('sensor.entree_diagnostic_camera') }}).
```

Adapter les `entity_id` à ceux affichés dans la fiche de la caméra.

## Réparations

Dans **Paramètres → Système → Réparations**, seulement ce qui demande une
action ; chaque réparation disparaît d'elle-même une fois le problème réglé :

- **Pont Netvue à mettre à jour** : le pont est plus ancien que l'intégration.
  Mettre le pont à jour : stack Portainer, Docker Compose ou application HA OS
  (voir [Installation](./installation.md#mettre-à-jour)).
- **Choisir l'instance Frigate de Netvue Bridge** : entrée d'avant 0.25 avec
  plusieurs instances Frigate ; en choisir une (ou aucune) par ⋮ →
  **Reconfigurer** de Netvue Bridge, section **Frigate**.
- **_Caméra_ non ajoutée à Frigate** : Frigate a refusé la caméra, voir
  [Ajout automatique des caméras](./frigate.md#ajout-automatique-des-caméras).
- **Entrée Netvue Local restante** : une entrée Netvue Local existe à côté de
  Netvue Bridge. Supprimer celle qui n'a pas les caméras (en général l'entrée
  Netvue Local vide) ; voir
  [Migration depuis Netvue Local](./migration-netvue-local.md#cas-particuliers).

Un pont injoignable n'en crée pas : un redémarrage normal du pont dure de 5 à
40 s, et le capteur **Diagnostic caméra** (**Pont Netvue
indisponible**) et le capteur **Caméra indisponible** le signalent déjà.

## Diagnostics

Sur l'entrée Netvue Bridge : ⋮ → **Télécharger les diagnostics**. Le fichier
contient la version du pont et, par caméra, l'état de la session, la santé du
flux et les métadonnées. Si le pont est injoignable, il ne
contient que la liste des caméras configurées. Les adresses
IPv4, les numéros de série et les SSID sont masqués. Les messages d'erreur du
pont sont gardés tels quels : les relire avant de partager le fichier.

## Délais de l'intégration

| Élément | Valeur |
|---|---:|
| Requête courante à l'API du pont | 5 s |
| Requête de recherche LAN (le pont écoute 2 s) | 30 s |
| Sonde RTSP d'un flux (`DESCRIBE`) | 4 s |
| Mise à jour du coordinateur (état, sonde RTSP) | toutes les 30 s |
| Recherche d'une caméra déplacée | au plus toutes les 5 min |
| Requête à l'API de Frigate | 10 s |

## Ce que l'intégration ne fait pas

Ni détection d'objets, ni enregistrement, ni relecture : c'est le rôle de
[Frigate](./frigate.md), à qui chaque caméra est proposée automatiquement.
Ni notifications : les alertes Frigate sur les téléphones se font avec le
blueprint BP2 « Frigate Smart Notifications » de
[`mtx26/ha-blueprints`](https://github.com/mtx26/ha-blueprints) (voir
[Alertes sur les téléphones](./frigate.md#alertes-sur-les-téléphones)).

## Voir aussi

- [Installation](./installation.md)
- [Accès distant](./acces-distant.md)
- [Dépannage](./depannage.md)
- [Fonctionnement](./fonctionnement.md)
