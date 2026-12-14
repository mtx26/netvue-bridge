# Migration depuis Netvue Local

L'intégration s'appelait **Netvue Local** (domaine `netvue_local`) jusqu'à
0.21.0. Depuis 0.22.0, elle s'appelle **Netvue Bridge** (domaine
`netvue_bridge`, dossier `custom_components/netvue_bridge`, [#21](https://github.com/mtx26/netvue-bridge/issues/21)). Le dépôt
`mtx26/netvue-ha` est devenu `mtx26/netvue-bridge` (l'ancienne adresse
redirige) et l'image reste `ghcr.io/mtx26/netvue-bridge-go`. Le passage est
**définitif** : aucun retour vers Netvue Local.

Cette page donne d'abord la procédure, puis la référence développeur
([#24](https://github.com/mtx26/netvue-bridge/issues/24)) : déroulement, règles et inventaire des réglages déplacés.

## Procédure

1. Faire une sauvegarde de Home Assistant.
2. Installer Netvue Bridge, puis redémarrer Home Assistant. Le Marketplace
   (ex-HACS) de HA 2026.12 refuse la simple mise à jour (« changed its domain
   from netvue_local to netvue_bridge, uninstall it and install it again »,
   constaté le 14/12/2026) : **désinstaller** l'ancienne version, puis
   installer Netvue Bridge (au besoin, ajouter
   `https://github.com/mtx26/netvue-bridge` comme dépôt personnalisé,
   catégorie **Intégration**). Désinstaller retire le code, pas l'entrée :
   **ne jamais supprimer l'entrée Netvue Local**, ses appareils ni ses
   entités, la migration les reprend. Lors de l'essai réel, l'entrée a
   disparu pendant cette manipulation, sans cause établie : d'où la
   sauvegarde de l'étape 1, à restaurer si l'entrée n'est plus là.
3. **Paramètres → Appareils et services → Ajouter une intégration → Netvue
   Bridge** : l'assistant trouve l'entrée Netvue Local et propose de la
   migrer. Il reprend l'entrée, les caméras, les appareils et leurs noms, les
   `entity_id` et leurs réglages. Ni la clé TURN (retirée en 0.24.0) ni les
   options d'alertes ne sont reprises : voir
   [Frigate](./frigate.md#alertes-sur-les-téléphones). Automatisations,
   tableaux de bord et historique continuent de fonctionner ; les sessions du
   pont et les flux lus par Frigate ne s'arrêtent pas.
4. Après la migration, supprimer le dossier `custom_components/netvue_local` :
   il laisserait ajouter une entrée Netvue Local vide.

Une copie de l'ancienne entrée, de ses appareils et de ses entités est gardée
dans `.storage/netvue_bridge.migration` (lisible par Home Assistant seul).
Elle peut contenir une ancienne clé TURN : la supprimer une fois la migration
terminée. Si la migration s'interrompt, Netvue Bridge la reprend à chaque
démarrage, sans doublon ; les entités et appareils restent tous rattachés à
l'une ou l'autre entrée.

Une fois l'ancienne version désinstallée, Home Assistant peut afficher une
réparation « intégration introuvable » pour `netvue_local` : **ne pas**
utiliser son bouton de suppression des anciennes configurations, qui efface
l'entrée, ses appareils et ses entités (cause possible, non vérifiée, de la
disparition observée). Ajouter Netvue Bridge : la migration reprend l'entrée
et retire cette réparation.

Ensuite, mettre le pont à la même version que l'intégration
([Installation › Mettre à jour](./installation.md#mettre-à-jour)) : Netvue
Local 0.21.0 retirerait en silence d'un pont 0.24.0 ou plus les caméras
ajoutées par sa page web.

### Cas particuliers

- **Entrée antérieure à Netvue Local 0.6** (une entrée par caméra) : mettre
  d'abord Netvue Local à jour en 0.21.0, qui la convertit, puis migrer.
- **Entrée Netvue Bridge déjà créée à côté de Netvue Local**, ou entrée
  Netvue Local ajoutée après la migration : rien n'est déplacé et la
  réparation **Entrée Netvue Local restante** le signale. Supprimer l'entrée
  en trop (Netvue Bridge pour migrer ensuite, ou l'entrée Netvue Local vide).
- Redémarrée avec l'ancien dossier avant la fin d'une migration interrompue,
  l'ancienne version recrée les entités déjà déplacées (`camera.garage_2`…) :
  la reprise les supprime. Si une autre entrée utilise un identifiant, la
  migration s'arrête avant tout déplacement et l'entrée Netvue Bridge liste
  les entités en cause, chacune suivie entre parenthèses de celle qui occupe
  déjà son identifiant : supprimer celle entre parenthèses, puis recharger
  Netvue Bridge.
- Automatisations qui citent le domaine `netvue_local` (rare : l'intégration
  n'a ni service ni déclencheur d'appareil) : remplacer par `netvue_bridge`,
  par exemple un filtre de journal `custom_components.netvue_local`.

## Référence développeur

Migration **à sens unique** de `netvue_local` vers `netvue_bridge`, avec
sauvegarde préalable et reprise après interruption, sans domaine parallèle ni
chemin inverse : implémentée en 0.22.0
(`custom_components/netvue_bridge/migration.py`), testée hors ligne sur les
registres d'une installation 0.21.0 produits par le vrai code 0.21.0
(`tests/ha/test_migration.py`), essayée en réel le 14/12/2026 ([#24](https://github.com/mtx26/netvue-bridge/issues/24)).

Déroulement :

1. L'utilisateur ajoute Netvue Bridge ; l'assistant trouve l'entrée
   `netvue_local` (HA ne charge pas une intégration sans entrée : rien ne
   démarre seul).
2. Sauvegarde de l'entrée, de ses appareils et entités
   (`.storage/netvue_bridge.migration`, 0600), puis déchargement de l'ancienne
   entrée : les sessions du pont continuent.
3. Nouvelle entrée avec les mêmes données, options et sous-entrées (mêmes
   identifiants de sous-entrée, donc mêmes `unique_id` de caméra).
4. À chaque mise en place de la nouvelle entrée, avant ses entités : les
   entités passent sur `netvue_bridge` (même `entity_id`, nom, état
   désactivé), puis les appareils (même identifiant d'appareil, nom donné par
   l'utilisateur), puis l'ancienne entrée est vidée de ses caméras et
   supprimée. Les entités passent avant les appareils : HA supprime les
   entités restées sur l'ancienne entrée d'un appareil déplacé.
5. Une erreur laisse chaque élément rattaché à l'une des deux entrées ; la
   mise en place suivante reprend. Une entrée Netvue Bridge qui ne contient pas
   toutes les caméras de l'ancienne n'en reçoit rien (réparation
   `old_entry_left`).

D'autres chantiers ont aussi déplacé des réglages : [#52](https://github.com/mtx26/netvue-bridge/issues/52) (pont, référence
des caméras, 0.24.0), [#53](https://github.com/mtx26/netvue-bridge/issues/53) (TURN retiré, 0.24.0), [#15](https://github.com/mtx26/netvue-bridge/issues/15) (instance Frigate
choisie dans l'intégration, 0.25.0), [#26](https://github.com/mtx26/netvue-bridge/issues/26) (IA réglée dans Frigate, 0.22.0),
[#34](https://github.com/mtx26/netvue-bridge/issues/34) (marquage des faux positifs, BP1) et [#25](https://github.com/mtx26/netvue-bridge/issues/25) (notifications, BP2,
0.23.0). L'inventaire ci-dessous donne l'ancien et le nouvel emplacement de
chacun.

### Règles

- Le domaine change une seule fois, de `netvue_local` vers `netvue_bridge`.
  Les identifiants des appareils, les `entity_id`, les noms personnalisés et
  les noms de flux RTSP sont préservés.
- En cas de conflit, la migration s'arrête avant toute perte, dit ce qui
  reste à corriger et reprend vers `netvue_bridge` ; à l'issue, seul
  `netvue_bridge` reste actif.
- Une seule source pilote chaque réglage ; l'autre côté le lit ou le reçoit.
- Une migration est rejouable : relancée, elle ne change rien
  (`tests/ha/test_migration.py`).
- Aucune automatisation, aucun tableau de bord externe n'est modifié
  automatiquement. Rien n'est supprimé dans Frigate.
- Une ancienne option et son code ne sont retirés qu'après validation du
  remplacement ; s'il manque un comportement indispensable, l'option reste et
  l'écart est noté dans la [roadmap](./roadmap.md).

### Inventaire (Netvue Local 0.21.0, entrée version 2.2)

| Réglage | Ancien emplacement | Copie ou lecteur | Emplacement actuel (version) | Reprise |
|---|---|---|---|---|
| Entrée « Netvue Bridge » | Entrée HA, version 2.2 (`config_flow.py`) | — | Inchangée | Sauvegarde HA |
| Caméras : adresse, qualité HD/SD, nom affiché | Sous-entrées `camera` de HA (`unique_id` = IPv4) jusqu'à 0.23.0 | Fichier du pont `NETVUE_CAMERAS_FILE` (`/data/cameras.json`) | #52 fait (0.24.0) : le pont tient la liste, HA la suit dans les deux sens (`unique_id` = nom de flux) | À la mise à jour, HA donne au pont le titre (ou le nom de l'appareil) de chaque caméra sans nom, sans action ; garder le volume `/data` (avec `bridge_id`) : un pont vidé reçoit les caméras de HA |
| Numéro de série | Sous-entrée (`serial_number`), appris du pont | Pont (métadonnées LAN) | Inchangé | Réappris au rafraîchissement |
| Nom de flux RTSP (`stream_name`, `_sd`) | Sous-entrée, fixé à l'ajout (migration 2.2 pour les anciennes) | Fichier du pont ; Frigate et go2rtc le lisent | Inchangé, jamais renommé | — |
| Identifiants appareils et entités | `(netvue_local, <subentry_id>)`, `<subentry_id><suffixe>` | Registres HA, automatisations | Réassociés à `netvue_bridge` (#21), `entity_id` et identifiants préservés | Sauvegarde HA ; migration relancée |
| TURN Cloudflare | `data` de l'entrée (`turn_key_id`, `turn_api_token`), ou variables `NETVUE_CLOUDFLARE_TURN_*` de la stack, jusqu'à 0.23.0 | Pont, en mémoire seulement | #53 fait (0.24.0) : retiré de Netvue ; relais distant réglé dans HA ([Accès distant](./acces-distant.md)) | Clés `turn_*` retirées au premier chargement, sans action |
| Liaison Frigate | Sous-entrée (`frigate_offered`, `frigate_camera`) ; caméra et flux go2rtc écrits dans Frigate à l'ajout, `friendly_name` suivi ; jusqu'à 0.24, première entrée Frigate de HA | Configuration de Frigate | #15 fait (0.25.0) : instance choisie dans l'entrée (`frigate_entry`), seule écrivaine ; la liaison du pont (0.24, `NETVUE_FRIGATE_URL`) est retirée | Au premier chargement de 0.25.0, la seule entrée Frigate est choisie ; avec plusieurs, réparation pour choisir. Rien n'est supprimé dans Frigate |
| IA de Frigate : objets, prompt, schéma JSON | Configuration de Frigate (écrite par Netvue Local jusqu'à 0.21 ; depuis 0.22.0, réglée par l'utilisateur) | Fournisseur choisi dans Frigate | #26 fait : l'intégration n'écrit plus, les réglages déjà écrits restent dans Frigate | Sauvegarder la configuration de Frigate avant la mise à jour |
| Alertes : téléphones, caméras, objets, heures, absence, délai, attente IA, page | `options` de l'entrée (`alert_*`) jusqu'à 0.22.0 | MQTT de Frigate, services `notify` | #25 fait (0.23.0) : BP2 « Frigate Smart Notifications » de [`mtx26/ha-blueprints`](https://github.com/mtx26/ha-blueprints), seul ou avec BP1 (#34). L'intégration n'envoie plus rien | Options `alert_*` supprimées au premier chargement de 0.23.0 et non reprises de Netvue Local : régler BP2 |
| « Fausse alerte » en sous-étiquette | Écrite dans l'objet Frigate par les alertes jusqu'à 0.22.0 | Frigate, galerie ([#33](https://github.com/mtx26/netvue-bridge/issues/33)) | BP1 (#34), seul à écrire la marque | Marques déjà écrites gardées dans Frigate |
| Alertes de perte et retour du flux | Netvue Local et Netvue Bridge jusqu'à 0.22.0 | Services `notify` | Retirées en 0.23.0 : automatisation sur le capteur **Caméra indisponible** ([exemple](./home-assistant.md#exemple--alerte--caméra-indisponible-)) | — |
| Variables du pont (`NETVUE_SUB_STREAM`, `NETVUE_SOURCE`…) | Stack Portainer | — | [#16](https://github.com/mtx26/netvue-bridge/issues/16) : exemples publics, valeurs réelles dans le dépôt privé `mtx26-home-assistant/infrastructure` ([#22](https://github.com/mtx26/netvue-bridge/issues/22)) | Version précédente de la stack |

Les entrées d'avant 0.6 (une par caméra, version 1) ne sont plus fusionnées
par Netvue Bridge : Netvue Local 0.21.0 les convertit d'abord. Les noms de
flux d'avant 0.18 (version 2.1) sont fixés pendant la migration.

### Avant de déplacer un autre réglage

1. Sauvegarder HA (entrées, registres), le volume `/data` du pont et la
   configuration de Frigate.
2. Écrire le test de la bascule : installation neuve, mise à niveau
   multicaméra, rechargement, redémarrage, migration rejouée, sans Frigate,
   MQTT ni TURN.
3. Vérifier qu'une activité ne produit qu'une alerte et que les noms ne sont
   écrits qu'une fois dans Frigate.
4. Documenter ici l'ancien et le nouvel emplacement, puis la procédure de
   reprise après incident.
