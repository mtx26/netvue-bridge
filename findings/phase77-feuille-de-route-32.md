# Phase 77 — Feuille de route #32 : pont autonome, HA et Frigate facultatifs

Objectif : mettre en œuvre localement les chantiers de
[#32](https://github.com/mtx26/netvue-bridge/issues/32), sans publication ni
action en production. Ce rapport consigne décisions, tests et limites par
chantier.

## #21 — Dépôt renommé `netvue-bridge`

- Module Go, imports, symbole `-X …/internal/manager.Version`, label OCI,
  manifeste HA, lien du guide TURN et guides pointent vers
  `mtx26/netvue-bridge`. Domaine `netvue_local`, identifiants et image
  `ghcr.io/mtx26/netvue-bridge-go` inchangés. `findings/` et `archive/`
  gardent les anciens noms comme historique ; l'image locale de test
  `netvue-ha-test` garde son nom.
- L'ancienne adresse GitHub redirige (301) ; la page de wiki du guide TURN
  répond.
- HACS 2.x suit un dépôt par son identifiant GitHub et reprend son nouveau nom
  (`HacsRepositories.register`, `common_update_data` : lecture du code, pas
  d'essai). Récupération documentée dans
  [installation.md](../docs/installation.md#dépôt-renommé-netvue-ha--netvue-bridge).
- Tests : contrôles Go, HA et stack locaux réussis. Reste : installation HACS
  neuve et mise à jour depuis l'ancienne adresse après publication.

## #22 — Produit public et configuration privée

Audit de l'arbre et des 243 commits (motifs de secrets, entropie, adresses,
MAC, chemins, identifiants, zones, prompts ; rapport détaillé hors dépôt).

- Aucun secret (clé, jeton, mot de passe) dans l'arbre ni dans l'historique :
  aucune rotation nécessaire.
- Corrigé dans l'arbre : adresses du LAN réel remplacées par un sous-réseau
  d'exemple de même forme, nom d'hôte, chemins personnels, deux MAC de
  répéteurs, un numéro de série de caméra, une zone Frigate réelle.
- Restent dans l'historique public : ces mêmes valeurs (adresses privées non
  routables, numéro de série non modifiable). Une réécriture d'historique est
  une décision séparée, d'intérêt limité sans secret.

Frontière retenue :

| Public (`netvue-bridge`) | Privé (`netvue-home`, sans secret) | Hors Git |
|---|---|---|
| Pont, Netvue Local, tests, guides, `deployment/go-stack.yaml` et `.env.example` génériques, preuves anonymisées | Valeurs réelles de la stack (nœud, IPv4 source, digest épinglé), configuration Frigate (caméras, zones, masques, prompts, modèle), automatisations et tableaux de bord HA, procédure d'exploitation du serveur | Jetons TURN, clés IA, mots de passe : secrets Docker ou stockage HA |

Le dépôt privé référence une version publiée (tag ou digest), jamais une copie
du code.

## #24 — Migration réversible

Inventaire, destinations et retours arrière : [migration.md](../docs/migration.md).
Nouveau test : mise à niveau multicaméra rejouée (TURN, options d'alertes,
sans Frigate ni MQTT ; rechargement, redémarrage du pont, migration relancée).

## #16 — Image `amd64` et `arm64`

- Décision : tout `RUN` s'exécute sur la machine de construction
  (`--platform=$BUILDPLATFORM`) et compile pour `TARGETARCH` : Go avec
  `GOARCH`, FFmpeg avec la chaîne croisée Debian (`gcc-aarch64-linux-gnu`) ou
  le compilateur natif. L'étage final n'a plus de `RUN` (certificats copiés
  depuis l'image Go épinglée, `/data` créé avec son propriétaire) : aucune
  émulation QEMU nécessaire.
- Vérifié localement : les deux images se construisent ; binaires Go et
  FFmpeg statiques `x86-64` et `aarch64` ; `/data` à 10001:10001. En amd64,
  hors réseau et sur volume jetable : healthcheck, ajout d'une caméra
  synthétique, caméra retrouvée après recréation du conteneur, encodage AAC.
- CI : le job Docker tourne aussi sur un runner `ubuntu-24.04-arm` (démarrage
  et encodage natifs) ; la publication pousse `linux/amd64,linux/arm64` et
  échoue si l'index n'a pas les deux. Non exécutée (pas de push). Limite :
  le runner arm64 compile FFmpeg nativement, la publication (runner amd64)
  par la chaîne croisée ; même gcc 12 et glibc 2.36, mais l'arm64 publié
  n'est exécuté nulle part avant la livraison.
- Exemple `deployment/compose.yaml` : pont seul, sans HA ni Frigate.
- Reste : exécution arm64 réelle (CI ou appareil), mise à jour et retour
  arrière d'une installation de test (#28).

## Limites

Aucune action externe : ni push, ni release, ni HACS réel, ni caméra, ni
production. Les validations réelles restent listées dans la
[roadmap](../docs/roadmap.md).
