# Migration des réglages Netvue Local

> Référence développeur ([#24](https://github.com/mtx26/netvue-bridge/issues/24)) —
> voir l'[accueil du wiki](./README.md). Procédures utilisateur :
> [Installation › Mettre à jour](./installation.md#mettre-à-jour).

Les chantiers #23 (pont qui gère ses caméras), #15 (liaison Frigate par le
pont), #26 (IA réglée dans Frigate) et #25 (alertes) déplacent des réglages.
Chaque bascule se fait seule, après validation de son remplacement ; jusque-là
l'emplacement actuel reste la seule source.

## Règles

- Le domaine `netvue_local`, l'identifiant de l'entrée, les identifiants des
  sous-entrées caméra, des appareils et des entités, et les noms de flux RTSP
  ne changent jamais.
- Une seule source pilote chaque réglage ; l'autre côté le lit ou le reçoit.
- Une migration est rejouable : relancée, elle ne change rien
  (`MigrationTests` de `tests/ha/test_integration.py`).
- Aucune automatisation, aucun tableau de bord externe n'est modifié
  automatiquement. Rien n'est supprimé dans Frigate.
- Une ancienne option et son code ne sont retirés qu'après validation du
  remplacement ; s'il manque un comportement indispensable, l'option reste et
  l'écart est noté dans la [roadmap](./roadmap.md).

## Inventaire (Netvue Local 0.21.0, entrée version 2.2)

| Réglage | Emplacement actuel (source) | Copie ou lecteur | Destination prévue | Retour arrière |
|---|---|---|---|---|
| Entrée « Netvue Bridge » | Entrée HA, version 2.2 (`config_flow.py`) | — | Inchangée | Sauvegarde HA |
| Caméras : adresse, qualité HD/SD, nom affiché | Sous-entrées `camera` de HA (`unique_id` = IPv4) | Fichier du pont `NETVUE_CAMERAS_FILE` (`/data/cameras.json`), tenu d'après les caméras que HA lui envoie | #23 : le pont autonome ou HA, un seul pilote déclaré | HA renvoie ses caméras au pont ; garder le volume `/data` |
| Numéro de série | Sous-entrée (`serial_number`), appris du pont | Pont (métadonnées LAN) | Inchangé | Réappris au rafraîchissement |
| Nom de flux RTSP (`stream_name`, `_sd`) | Sous-entrée, fixé à l'ajout (migration 2.2 pour les anciennes) | Fichier du pont ; Frigate et go2rtc le lisent | Inchangé, jamais renommé | — |
| Identifiants appareils et entités | `(netvue_local, <subentry_id>)`, `<subentry_id><suffixe>` | Registres HA, automatisations | Inchangés | Sauvegarde HA |
| TURN Cloudflare | `data` de l'entrée (`turn_key_id`, `turn_api_token`), ou variables `NETVUE_CLOUDFLARE_TURN_*` de la stack | Pont, en mémoire seulement | #13 et #23 : à décider avec l'administration du pont | Ressaisir dans **Reconfigurer** |
| Liaison Frigate | Sous-entrée (`frigate_offered`, `frigate_camera`) ; caméra et flux go2rtc écrits dans Frigate à l'ajout, `friendly_name` suivi | Configuration de Frigate | #15 : pont Go, liaison facultative et désactivée par défaut | Désactiver la liaison ne supprime rien dans Frigate |
| IA de Frigate : objets, prompt, schéma JSON | Configuration de Frigate (écrite par Netvue Local jusqu'à 0.21 ; depuis 0.22.0, réglée par l'utilisateur) | Fournisseur choisi dans Frigate | #26 fait : Netvue Local n'écrit plus, les réglages déjà écrits restent dans Frigate | Revenir à 0.21 les réécrit ; sauvegarder la configuration de Frigate avant |
| Alertes : téléphones, caméras, objets, heures, absence, délai, attente IA, page | `options` de l'entrée (`alert_*`) | MQTT de Frigate, services `notify` | #25 : blueprint pour les alertes sans IA après rejeu ; IA, livraisons et retraits gardés ([comparaison](./alerts-comparison.md)) | Options gardées jusqu'à validation |
| « Fausse alerte » en sous-étiquette | Écrite dans l'événement Frigate par les alertes | Frigate | #25 | — |
| Alertes de perte et retour du flux | Netvue Local, sans Frigate | Services `notify` | #25 : conservées | — |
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
   retour : restaurer la sauvegarde et la version précédente.
