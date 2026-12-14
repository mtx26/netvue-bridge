# Alertes : Netvue Local et blueprint SgtBatten

Étude du ticket [#25](https://github.com/mtx26/netvue-bridge/issues/25). Elle
compare les alertes de Netvue Local (`custom_components/netvue_local/alerts.py`,
options de l'entrée **Netvue Bridge**) au blueprint
[Frigate Notifications de SgtBatten](https://github.com/SgtBatten/HA_blueprints/tree/main/Frigate_Camera_Notifications),
fichier `Stable.yaml`, version **0.14.0.2y** (Frigate 0.14+, intégration
Frigate 5.7+). Elle doit décider ce qui peut passer à la configuration
standard.

Niveaux de preuve :

- **testé** : un test de `tests/ha/test_alerts.py` le vérifie ;
- **YAML** : lu dans `Stable.yaml` ;
- **à vérifier** : vu seulement dans la partie du YAML lue par résumé, à
  confirmer en rejouant le blueprint.

Aucun événement n'a encore été rejoué dans le blueprint.

## Tableau des écarts

| Fonction | Netvue Local | Blueprint 0.14.0.2y | Décision |
|---|---|---|---|
| Destinataires | Téléphones Companion choisis (testé) | `notify_device`, `notify_group`, Telegram (YAML) | Blueprint suffisant |
| Caméras | Caméras Netvue choisies (testé) | `camera`, toute caméra Frigate (YAML) | Blueprint suffisant, et pas seulement pour Netvue |
| Objets | `alert_objects` (testé) | `labels` (YAML) | Équivalent |
| Zones Frigate | Absentes | `zones`, `zone_multi`, `zone_order_enforced` (YAML) | Blueprint, ou `review.alerts.required_zones` de Frigate |
| Présence HA | « Personne à la maison » : `zone.home` à 0 (testé) | `presence_filter` : toutes les entités choisies absentes (YAML) | Équivalent, le blueprint est plus souple |
| Plage horaire | Début et fin à la minute, plage qui peut passer minuit (testé) | `disable_times` : heures entières à exclure (YAML) | Blueprint à l'heure près ; `custom_filter` (modèle) pour la minute |
| Délai entre alertes | Par type d'objet, toutes caméras ; une activité continue donne une seule alerte (testé) | `cooldown` par caméra (YAML) | Écart de sens, acceptable |
| Accès au clip | Clip de l'objet ou page choisie, avec `{camera}` (testé) | `tap_action`, trois boutons, `{{camera}}` (YAML) | Blueprint plus riche |
| Pièces jointes | Instantané de l'objet | Miniature, instantané, GIF, clip (YAML) | Blueprint plus riche |
| Mises à jour silencieuses | `alert_once` et niveau passif après la première sonnerie (testé) | `alert_once` (YAML) | Équivalent |
| Texte de l'IA | Description d'objet (`tracked_object_update`) qui remplace le texte (testé) | Résumé d'une revue GenAI : `genai_title`, `potential_threat_level` (YAML) ; description d'objet (à vérifier) | Écart : sources différentes |
| Attente de l'IA | `alert_ai_wait` pour une alerte de personnes, envoi sans l'IA à l'échéance (testé) | Pas d'attente bornée connue (à vérifier) | Écart |
| Verdict JSON (#26) | Champ du label et `delivery`, quel que soit le fournisseur (testé) | Texte seul, pas de lecture de champ JSON (à vérifier) | Écart principal |
| Retrait d'une fausse alerte | `clear_notification` si l'IA ne voit aucune des personnes ; une personne vue ou indéterminée garde l'alerte (testé) | Absent (à vérifier) | Écart |
| Livraison prioritaire | Sonne une fois malgré horaires, présence et délai, sur les caméras et téléphones choisis (testé) | Absent ; `critical` contourne le silencieux, pas les filtres (YAML) | Écart |
| Sous-label « fausse alerte » dans Frigate | Posé puis retiré selon l'IA (testé) | Absent | Écart, utile sans téléphones |
| Doublons, plusieurs caméras | Une notification par revue (étiquette), réponses tardives rangées par objet (testé) | Une exécution par revue, mode parallèle (à vérifier) | À rejouer |
| Perte et retour du flux | Notifiés sans Frigate (testé) | Absents (YAML : aucune entrée) | **Garder dans Netvue Local** |

## Décision

1. **Alertes classiques, sans IA** : le blueprint couvre le besoin et va plus
   loin (zones, pièces jointes, boutons, Telegram, TV). La documentation le
   proposera comme voie standard, une fois les rejeux faits. Les alertes de
   Netvue Local restent actives tant que la bascule n'est pas validée (#24).
2. **Alertes décidées par l'IA** : ni le blueprint ni une automatisation
   simple ne gèrent ces fonctions :
   - le verdict JSON par objet ;
   - le retrait d'une fausse alerte déjà envoyée ;
   - l'attente bornée de l'IA ;
   - la livraison prioritaire.

   Elles restent dans Netvue Local. Elles ne dépendent d'aucun fournisseur :
   l'intégration lit le JSON publié par Frigate, quel que soit le modèle (#26).
   Le même verdict, compact ou indenté, mène à la même décision (testé).
3. **Perte et retour du flux** : ces alertes restent dans Netvue Local, qui
   seul connaît l'état du pont.
4. Une proposition au blueprint (par exemple lire un champ JSON de la
   description) ne vaut que pour une lacune reproduite par rejeu.

## Reste à faire

- Rejouer des messages MQTT synthétiques (`frigate/reviews`,
  `frigate/tracked_object_update`) dans le blueprint 0.14.0.2y, chargé dans
  le Home Assistant de test, sans envoi réel :
  - destinataires, caméras, objets, zones, présence, plage qui passe minuit,
    délai, clip ;
  - doublons, réponses tardives ou dans le désordre, plusieurs caméras.
- Confirmer les lignes « à vérifier ».
