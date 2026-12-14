# Migration des réglages Netvue Local

> Référence développeur ([#24](https://github.com/mtx26/netvue-bridge/issues/24)) —
> voir l'[accueil du wiki](./README.md). Procédures utilisateur :
> [Installation › Mettre à jour](./installation.md#mettre-à-jour).

Cible : migration **à sens unique** de `netvue_local` (Netvue Local) vers
`netvue_bridge` (Netvue Bridge, #21), avec sauvegarde préalable et reprise
après interruption, sans domaine parallèle ni chemin inverse. Elle n'est pas
encore implémentée : rien n'a basculé.

Les chantiers #23 (pont qui gère ses caméras), #15 (liaison Frigate par le
pont), #26 (IA réglée dans Frigate), #34 (marquage des faux positifs, BP1) et
#25 (notifications, BP2) déplacent aussi des réglages. Chaque bascule se fait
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
  (`MigrationTests` de `tests/ha/test_integration.py`).
- Aucune automatisation, aucun tableau de bord externe n'est modifié
  automatiquement. Rien n'est supprimé dans Frigate.
- Une ancienne option et son code ne sont retirés qu'après validation du
  remplacement ; s'il manque un comportement indispensable, l'option reste et
  l'écart est noté dans la [roadmap](./roadmap.md).

## Inventaire (Netvue Local 0.21.0, entrée version 2.2)

| Réglage | Emplacement actuel (source) | Copie ou lecteur | Destination prévue | Reprise |
|---|---|---|---|---|
| Entrée « Netvue Bridge » | Entrée HA, version 2.2 (`config_flow.py`) | — | Inchangée | Sauvegarde HA |
| Caméras : adresse, qualité HD/SD, nom affiché | Sous-entrées `camera` de HA (`unique_id` = IPv4) | Fichier du pont `NETVUE_CAMERAS_FILE` (`/data/cameras.json`), tenu d'après les caméras que HA lui envoie | #23 : le pont autonome ou HA, un seul pilote déclaré | HA renvoie ses caméras au pont ; garder le volume `/data` |
| Numéro de série | Sous-entrée (`serial_number`), appris du pont | Pont (métadonnées LAN) | Inchangé | Réappris au rafraîchissement |
| Nom de flux RTSP (`stream_name`, `_sd`) | Sous-entrée, fixé à l'ajout (migration 2.2 pour les anciennes) | Fichier du pont ; Frigate et go2rtc le lisent | Inchangé, jamais renommé | — |
| Identifiants appareils et entités | `(netvue_local, <subentry_id>)`, `<subentry_id><suffixe>` | Registres HA, automatisations | Réassociés à `netvue_bridge` (#21), `entity_id` et identifiants préservés | Sauvegarde HA ; migration relancée |
| TURN Cloudflare | `data` de l'entrée (`turn_key_id`, `turn_api_token`), ou variables `NETVUE_CLOUDFLARE_TURN_*` de la stack | Pont, en mémoire seulement | #13 et #23 : à décider avec l'administration du pont | Ressaisir dans **Reconfigurer** |
| Liaison Frigate | Sous-entrée (`frigate_offered`, `frigate_camera`) ; caméra et flux go2rtc écrits dans Frigate à l'ajout, `friendly_name` suivi | Configuration de Frigate | #15 : pont Go, liaison facultative et désactivée par défaut | Désactiver la liaison ne supprime rien dans Frigate |
| IA de Frigate : objets, prompt, schéma JSON | Configuration de Frigate (écrite par Netvue Local jusqu'à 0.21 ; depuis 0.22.0, réglée par l'utilisateur) | Fournisseur choisi dans Frigate | #26 fait : Netvue Local n'écrit plus, les réglages déjà écrits restent dans Frigate | Sauvegarder la configuration de Frigate avant la mise à jour |
| Alertes : téléphones, caméras, objets, heures, absence, délai, attente IA, page | `options` de l'entrée (`alert_*`) | MQTT de Frigate, services `notify` | BP2 Frigate Smart Notifications (#25), seul ou avec BP1 (#34), dans le dépôt `ha-blueprints` ; SgtBatten sert de [comparaison](./alerts-comparison.md) | Options et `alerts.py` gardés jusqu'à validation |
| « Fausse alerte » en sous-étiquette | Écrite dans l'événement Frigate par les alertes | Frigate, galerie (#33) | BP1 (#34), seul à écrire la marque et à confirmer par MQTT ; anciennes marques gardées pour la galerie | Couper l'ancien marquage avant d'activer BP1 |
| Alertes de perte et retour du flux | Netvue Local, sans Frigate | Services `notify` | Conservées, hors BP2 (#25, #30) | — |
| Variables du pont (`NETVUE_SUB_STREAM`, `NETVUE_SOURCE`…) | Stack Portainer | — | #16 : exemples publics, valeurs réelles dans le dépôt privé (#22) | Version précédente de la stack |

Migrations déjà en place, retirées quand plus aucune installation ne les
utilise : entrées par caméra d'avant 0.6 (version 1 → 2, `migration.py`) et
noms de flux d'avant 0.18 (version 2.1 → 2.2).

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
