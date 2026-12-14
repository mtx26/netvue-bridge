# Alertes : Netvue Bridge et blueprint SgtBatten

Étude du ticket [#25](https://github.com/mtx26/netvue-bridge/issues/25). Elle
compare les alertes de Netvue Bridge (`custom_components/netvue_bridge/alerts.py`,
options de l'entrée **Netvue Bridge**) au blueprint
[Frigate Notifications de SgtBatten](https://github.com/SgtBatten/HA_blueprints/tree/main/Frigate_Camera_Notifications),
fichier `Stable.yaml`, version **0.14.0.2y** (Frigate 0.14+, intégration
Frigate 5.7+).

Depuis le nouveau découpage de #32, la cible est **Frigate Smart
Notifications** (BP2, #25), seul ou avec le marquage des faux positifs (BP1,
#34), tous deux dans le dépôt [`mtx26-home-assistant/ha-blueprints`](https://github.com/mtx26-home-assistant/ha-blueprints). SgtBatten reste une référence
de comparaison : ses écarts et le rejeu ci-dessous servent à définir et à
valider BP2.

Niveaux de preuve :

- **testé** : un test de `tests/ha/test_alerts.py` le vérifie ;
- **YAML** : lu dans `Stable.yaml` ;
- **rejoué** : observé en rejouant le blueprint (section [Rejeu](#rejeu)) ;
- **à vérifier** : vu seulement dans la partie du YAML lue par résumé, à
  confirmer en rejouant le blueprint.

## Tableau des écarts

| Fonction | Netvue Bridge | Blueprint 0.14.0.2y | Décision |
|---|---|---|---|
| Destinataires | Téléphones Companion choisis (testé) | `notify_device`, `notify_group`, Telegram (YAML) | Blueprint suffisant |
| Caméras | Caméras Netvue choisies (testé) | `camera`, toute caméra Frigate (YAML) | Blueprint suffisant, et pas seulement pour Netvue |
| Objets | `alert_objects` (testé) | `labels` (YAML) | Équivalent |
| Zones Frigate | Absentes | `zones`, `zone_multi`, `zone_order_enforced` (YAML) | Blueprint, ou `review.alerts.required_zones` de Frigate |
| Présence HA | « Personne à la maison » : `zone.home` à 0 (testé) | `presence_filter` : toutes les entités choisies absentes (YAML) | Équivalent, le blueprint est plus souple |
| Plage horaire | Début et fin à la minute, plage qui peut passer minuit (testé) | `disable_times` : heures entières à exclure, plage passant minuit possible (rejoué) | Blueprint à l'heure près ; `custom_filter` (modèle) pour la minute |
| Délai entre alertes | Par type d'objet, toutes caméras ; une activité continue donne une seule alerte (testé) | `cooldown` **par automatisation** : une autre caméra de la même automatisation est réduite au silence (rejoué), malgré la description « pour cette caméra » | Écart : une automatisation par caméra pour un délai par caméra |
| Accès au clip | Clip de l'objet ou page choisie, avec `{camera}` (testé) | `tap_action`, trois boutons, `{{camera}}` (YAML) | Blueprint plus riche |
| Pièces jointes | Instantané de l'objet | Miniature, instantané, GIF, clip (YAML) | Blueprint plus riche |
| Mises à jour silencieuses | `alert_once` et niveau passif après la première sonnerie (testé) | Une mise à jour de la revue (objet ajouté) ne renotifie pas par défaut (rejoué) ; `alert_once` (YAML) | Équivalent |
| Texte de l'IA | Description d'objet (`tracked_object_update`) qui remplace le texte (testé) | Message `genai` de la revue : seconde notification **muette**, même étiquette, titre `metadata.title` (rejoué) ; description d'objet non lue | Écart : sources différentes |
| Attente de l'IA | `alert_ai_wait` pour une alerte de personnes, envoi sans l'IA à l'échéance (testé) | Aucune attente : l'alerte part au `new`, le résumé GenAI suit à part (rejoué) | Écart |
| Verdict JSON (#26) | Champ du label et `delivery`, quel que soit le fournisseur (testé) | Titre du résumé seul, aucun champ JSON lu (rejoué) | Écart principal |
| Retrait d'une fausse alerte | `clear_notification` si l'IA ne voit aucune des personnes ; une personne vue ou indéterminée garde l'alerte (testé) | Absent (à vérifier) | Écart |
| Livraison prioritaire | Sonne une fois malgré horaires, présence et délai, sur les caméras et téléphones choisis (testé) | Absent ; `critical` contourne le silencieux, pas les filtres (YAML) | Écart |
| Sous-label « fausse alerte » dans Frigate | Posé puis retiré selon l'IA (testé) | Absent | Écart, utile sans téléphones |
| Doublons, plusieurs caméras | Une notification par revue (étiquette), réponses tardives rangées par objet (testé) | Mode parallèle : deux caméras simultanées notifiées (rejoué) ; un `new` répété **sonne de nouveau** (même étiquette) ; un `update` sans `new` ou un résumé GenAI arrivé avant `new` : pas de nouvelle sonnerie (rejoué) | Netvue Bridge plus robuste aux doublons |
| Perte et retour du flux | Notifiés sans Frigate (testé) | Absents (YAML : aucune entrée) | **Garder dans Netvue Bridge** |

## Décision

1. **Alertes classiques, sans IA** : SgtBatten couvre le besoin et va plus
   loin (zones, pièces jointes, boutons, Telegram, TV). Ses mécanismes
   éprouvés sont à réutiliser dans BP2 (#25), pas à installer à sa place. Les
   alertes de Netvue Bridge restent actives tant que la bascule n'est pas
   validée (#24) ; `alerts.py` n'est pas retiré en bloc.
2. **Alertes décidées par l'IA** : ni le blueprint ni une automatisation
   simple ne gèrent ces fonctions :
   - le verdict JSON par objet ;
   - le retrait d'une fausse alerte déjà envoyée ;
   - l'attente bornée de l'IA ;
   - la livraison prioritaire.

   Elles restent dans Netvue Bridge jusqu'à leur remplacement validé : marque
   écrite et confirmée par BP1 (#34), notification, priorité et retrait par
   BP2 (#25). Elles ne dépendent d'aucun fournisseur :
   l'intégration lit le JSON publié par Frigate, quel que soit le modèle (#26).
   Le même verdict, compact ou indenté, mène à la même décision (testé).
3. **Perte et retour du flux** : ces alertes restent dans Netvue Bridge, qui
   seul connaît l'état du pont.
4. Une proposition au blueprint (par exemple lire un champ JSON de la
   description) ne vaut que pour une lacune reproduite par rejeu.

## Rejeu

Le 14/12/2026, le blueprint `Stable.yaml` « Frigate Notifications
(0.14.0.2y) » (SHA-256 `b4e7cbf688b8ec55…`) a été chargé dans un vrai processus
HA 2026.11.2 (image de test, hors Internet). Le montage :

- Mosquitto sur un réseau Docker interne ;
- un téléphone `mobile_app` factice ;
- des services `notify.<groupe>` qui enregistrent les appels : aucun envoi
  réel ;
- des caméras portant l'attribut `camera_name`.

Les messages `frigate/reviews` synthétiques (`new`, `update`, `genai`,
`end`) ont été publiés par `mosquitto_pub`. Aucune erreur HA.

| Scénario | Résultat |
|---|---|
| Personne, caméra choisie | Une notification, clip `…/api/frigate/notifications/<détection>/<caméra>/…` |
| Voiture, `labels: [person]` | Aucune |
| Présence : personne absente, puis à la maison | Notifiée, puis aucune |
| Heure exclue ; plage 22 h → heure courante | Aucune ; aucune |
| Zone requise : `new` hors zone, puis `update` dans `porch` | Rien au `new`, notification à l'entrée en zone |
| `cooldown` 60 s, deux caméras dans une automatisation | Seconde caméra réduite au silence |
| `genai` après `new` ; `genai` avant `new` | Seconde notification muette au même tag ; notification muette seule |
| `new` répété | Seconde sonnerie |
| `update` sans `new` | Aucune |
| Deux caméras simultanées | Deux notifications |

Les décisions ci-dessus sont inchangées.

Le montage de rejeu n'est pas versionné : il dépend du blueprint, à
télécharger, et d'un téléphone factice. Le retrait d'une fausse alerte et la
livraison prioritaire n'ont pas d'équivalent à rejouer.

## Reste à faire

- Rejouer `frigate/tracked_object_update` (descriptions d'objets), que le
  blueprint 0.14.0.2y n'écoute pas dans les déclencheurs lus.
- Bascule vers BP1 et BP2 : après leur validation et celle de #24.
