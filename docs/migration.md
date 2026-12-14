# Migration des réglages Netvue Local

> Référence développeur ([#24](https://github.com/mtx26/netvue-bridge/issues/24)) —
> voir l'[accueil du wiki](./README.md). Procédures utilisateur :
> [Installation › Mettre à jour](./installation.md#mettre-à-jour).

Migration **à sens unique** de `netvue_local` (Netvue Local) vers
`netvue_bridge` (Netvue Bridge, #21), avec sauvegarde préalable et reprise
après interruption, sans domaine parallèle ni chemin inverse : implémentée en
0.22.0 (`custom_components/netvue_bridge/migration.py`), testée hors ligne
sur les registres d'une installation 0.21.0 produits par le vrai code 0.21.0
(`tests/ha/test_migration.py`). Procédure utilisateur :
[Installation](./installation.md#passage-de-netvue-local-à-netvue-bridge-0220).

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

Les chantiers #23 (pont qui gère ses caméras), #15 (instance Frigate choisie
dans l'intégration), #26 (IA réglée dans Frigate), #34 (marquage des faux positifs, BP1) et
#25 (notifications, BP2, fait en 0.23.0) déplacent aussi des réglages. Chaque bascule se fait
seule, après validation de son remplacement ; jusque-là l'emplacement actuel
reste la seule source.

## Règles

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

## Inventaire (Netvue Local 0.21.0, entrée version 2.2)

| Réglage | Emplacement actuel (source) | Copie ou lecteur | Destination prévue | Reprise |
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
| « Fausse alerte » en sous-étiquette | Écrite dans l'objet Frigate par les alertes jusqu'à 0.22.0 | Frigate, galerie (#33) | BP1 (#34), seul à écrire la marque | Marques déjà écrites gardées dans Frigate |
| Alertes de perte et retour du flux | Netvue Local et Netvue Bridge jusqu'à 0.22.0 | Services `notify` | Retirées en 0.23.0 : automatisation sur le capteur **Caméra indisponible** ([exemple](./home-assistant.md#exemple--alerte--caméra-indisponible-)) | — |
| Variables du pont (`NETVUE_SUB_STREAM`, `NETVUE_SOURCE`…) | Stack Portainer | — | #16 : exemples publics, valeurs réelles dans le dépôt privé `mtx26-home-assistant/infrastructure` (#22) | Version précédente de la stack |

Les entrées d'avant 0.6 (une par caméra, version 1) ne sont plus fusionnées
par Netvue Bridge : Netvue Local 0.21.0 les convertit d'abord. Les noms de
flux d'avant 0.18 (version 2.1) sont fixés pendant la migration.

## Avant chaque bascule

1. Sauvegarder HA (entrées, registres), le volume `/data` du pont et la
   configuration de Frigate.
2. Écrire le test de la bascule : installation neuve, mise à niveau
   multicaméra, rechargement, redémarrage, migration rejouée, sans Frigate,
   MQTT ni TURN.
3. Vérifier qu'une activité ne produit qu'une alerte et que les noms ne sont
   écrits qu'une fois dans Frigate.
4. Documenter ici l'ancien et le nouvel emplacement, puis la procédure de
   reprise après incident.
