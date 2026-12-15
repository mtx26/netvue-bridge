# Tests et développement

Cette page explique comment compiler, tester et contribuer. Aucun compte
Netvue ni caméra réelle n'est nécessaire : tout repose sur le simulateur
synthétique ci-dessous, des ports éphémères et des réseaux isolés. Ces tests
ne prouvent ni la compatibilité matérielle ni la stabilité prolongée ;
expurger les journaux avant de les partager.

## Démarrer

Go 1.26+ et, pour l'intégration HA, Python ≥ 3.14.2 (ou Docker). Depuis la
racine :

```sh
git config core.hooksPath .githooks   # une fois par clone
go build ./cmd/netvue-bridge
go test ./...
```

Le hook `pre-commit` augmente de un la révision du pont (`revision` dans
`internal/manager/http.go` et `BRIDGE_REVISION` dans l'intégration) au premier
commit qui modifie son code depuis `origin/main` : une fois par version, sans
autre action. Sans hook, la CI refuse le changement et dit quoi augmenter.

Organisation du code : [Fonctionnement](./fonctionnement.md). Règles de
contribution (ordre REUSE → REPLACE → SIMPLIFY → IMPLEMENT, tests,
protocole, sécurité) : [AGENTS.md](../AGENTS.md).

| Catégorie | Emplacement | Outils requis |
|---|---|---|
| Go (unitaires, concurrence, fuzzing) | `internal/`, `cmd/` | Go 1.26+ |
| Home Assistant | `tests/ha/`, `tests/test_home_assistant_*.py` | Python ≥ 3.14.2 |
| Bout en bout | `tests/e2e/`, `internal/netvue/*_integration_test.go`, `tests/ha_go_e2e_synthetic.py` | FFmpeg (+ Docker pour HA↔Go) |
| Endurance et performances | `internal/manager/endurance_test.go`, workflow `endurance.yml` | Go |

## Tests Go

```sh
go test ./...
go test -race ./...
go vet ./...
```

Les tests qui exigent FFmpeg sont ignorés (`SKIP`) s'il est absent. Variables :
`NETVUE_TEST_FFMPEG`, `NETVUE_TEST_FFPROBE`. Avec `NETVUE_REQUIRE_INTEGRATION=1`, un outil manquant
devient un échec : c'est le mode de la CI.

Les tests `tests/e2e` compilent le pont une seule fois en local.
`NETVUE_TEST_GO_BRIDGE` permet de fournir un exécutable déjà construit :
la CI utilise `/ci/netvue-bridge`, sans installer Go dans le conteneur HA.
Un chemin explicitement configuré mais invalide fait échouer le test.

Fuzzing natif (toutes les cibles `Fuzz*`, durée par cible) :

```sh
bash scripts/ci/fuzz.sh 10s
go test ./internal/netvue -run='^$' -fuzz='^FuzzParseDatagram$' -fuzztime=30s
```

## Tests Home Assistant

```sh
python -m pip install -r tests/requirements-homeassistant.txt   # Python ≥ 3.14.2
python -m pytest tests/ha tests/test_home_assistant_integration.py tests/test_ha_go_e2e_synthetic.py tests/test_portainer_config.py tests/test_image_tags.py -q
```

`requirements-homeassistant.txt` épingle la version minimale supportée
(`hacs.json`), `requirements-homeassistant-2026.12.txt` la dernière version
testée ; chaque fichier reprend les versions de dépendances de sa version de HA
(`package_constraints.txt`).

Sans environnement Python local, utiliser l'image HA de la CI (Home Assistant
et ses dépendances déjà installés) :

```sh
cat > /tmp/Dockerfile.netvue-ha <<'DOCKERFILE'
FROM ghcr.io/home-assistant/home-assistant:2026.11.2
RUN pip install --no-cache-dir pytest==9.2.0 ruff==0.14.6
DOCKERFILE
docker build -t netvue-ha-test -f /tmp/Dockerfile.netvue-ha /tmp
docker run --rm --network none -v "$PWD:/repo" -w /repo \
  -e PYTHONDONTWRITEBYTECODE=1 --entrypoint python netvue-ha-test \
  -m pytest -q -p no:cacheprovider tests/ha tests/test_home_assistant_integration.py \
  tests/test_ha_go_e2e_synthetic.py tests/test_portainer_config.py tests/test_image_tags.py
```

`--network none` garantit qu'aucun test ne sort de la machine ; les tests
n'écoutent que sur la boucle locale du conteneur.

`tests/ha/harness.py` démarre un vrai `HomeAssistant` par test (dossier
temporaire, aucun listener, aucun accès à une HA de production) avec un faux
gestionnaire HTTP local. C'est l'unique système de fixtures, avec les
registres d'une installation Netvue Local 0.21.0
(`tests/ha/fixtures/netvue_local_0_21_0.json`) que la migration reprend ; le
script voisin les régénère avec le code du tag `v0.21.0`.
`pytest-homeassistant-custom-component` n'est pas utilisé : sa dernière version
exige `homeassistant==2026.2.3` et échoue à l'import avec 2026.11.2. À
réévaluer à chaque montée de version HA.

Couverture : entrée Netvue Bridge (clés TURN d'avant 0.24 retirées), ajout
de caméra (découverte LAN, saisie), reconfiguration, validation, entités,
image caméra, disponibilité, panne du gestionnaire, rechargement,
suppression, suivi de la liste du pont dans les deux sens (ajout, retrait,
modification, renommage, migration 0.23, pont vidé ou trop ancien), direct et
micro laissés au go2rtc de HA avec ses propres serveurs ICE, migration des
entrées antérieures à la 0.6.0, Frigate, diagnostics.

## Simulateur Netvue

Package Go [`internal/netvue/netvuetest`](../internal/netvue/netvuetest) :
découverte UDP, authentification par clé, TCP, sélection LIVE, vidéo H.264,
audio AAC, talkback, paquets incorrects, coupures (`Drop`), changements de
résolution, plusieurs instances indépendantes. Fixtures déterministes. Dans un
test Go, l'importer directement ; hors Go (HA E2E), utiliser le binaire :

```sh
go build -o netvue-sim ./tests/simulator/netvue-sim
```

## Bout en bout

```sh
export NETVUE_REQUIRE_INTEGRATION=1 NETVUE_TEST_FFMPEG=$(which ffmpeg)
go test -race -count=1 ./tests/e2e/ ./internal/netvue/
```

`tests/e2e` vérifie pont → lecteur RTSP (vidéo et audio décodables,
synchronisation, reconnexion, changement de résolution, nettoyage), l'isolation
d'une panne entre deux caméras et le micro par backchannel RTSP → Go → AAC → caméra (directions
`1 → 3 → 1`) sans nouvelle authentification ni sélection LIVE. Ces tests
servent sur le port local 8554, qui doit être libre.

Le scénario HA → Go → caméras simulées → RTSP → HA
(`tests/ha_go_e2e_synthetic.py`) s'exécute dans des conteneurs sur un réseau
Docker `--internal` ; la séquence de commandes de référence est le job
`integration` de [ci.yml](../.github/workflows/ci.yml).
L'injection HTTP d'une panne (`/fault-next/{stage}/{fault}`) coupe toujours la
session courante : une nouvelle authentification est attendue avant la panne,
y compris pour une panne média. Une reconnexion supplémentaire après une erreur
fatale reste un échec.

Lecteur sur une autre machine (API et RTSP authentifiés, flux HD et SD,
utilisateur en lecture seule) : `scripts/remote-rtsp-check.sh <image du
pont>` place une caméra simulée, le pont, des lecteurs FFmpeg et un go2rtc
dans des conteneurs distincts, sur un réseau Docker interne, puis supprime
tout.

Application HA OS ([#17](https://github.com/mtx26/netvue-bridge/issues/17)) : `scripts/ha-app-check.sh <image du pont>` construit
l'application comme le Supervisor, avec un `/data` en root contenant
`options.json` et une caméra simulée sur un réseau interne. Il vérifie que le
pont tourne sous son propre utilisateur et que la caméra est retrouvée après
un redémarrage.

Sauvegarde et restauration ([#22](https://github.com/mtx26/netvue-bridge/issues/22)) : `scripts/restore-check.sh <image du pont>`
vérifie que l'exemple public `deployment/compose.yaml` se rend, lance le pont
avec ses réglages (utilisateur, racine en lecture seule, volume `/data`) et deux
caméras simulées sur un réseau interne, archive le volume, le supprime, le
restaure dans un volume neuf, retrouve les mêmes caméras et l'administrateur,
puis vérifie qu'une caméra supprimée après la restauration est enregistrée.

## Endurance

Workflow [endurance.yml](../.github/workflows/endurance.yml) (nuit ou
`workflow_dispatch`, jamais sur PR) : race répété sur la suite générale, fuzzing
long (`fuzztime`) et tests d'endurance multi-caméra répétés. Les tests
`TestManagerEndurance` sont exclus du job race général et restent exécutés par
le job multi-caméra, sans supprimer de scénario. En local :

```sh
go test -race -run '^TestManagerEndurance' -count=10 ./internal/manager
```

## Interpréter les erreurs

- `SKIP` en local : outil manquant, relancer avec les variables ci-dessus.
- `SKIP` ou échec « required » en CI : un outil d'intégration a disparu, le test
  n'a pas réellement tourné.
- Échec `-race` : course de données ; le rapport donne les deux piles.
- Un fuzz en échec écrit son entrée dans `testdata/fuzz/…` : la relancer avec
  `go test`, corriger, conserver le fichier comme test de régression.
- La CI rapide utilise `10000x` plutôt qu'un délai pour éviter l'échec
  intermittent du lanceur Go à l'expiration du fuzzing
  ([golang/go#76901](https://github.com/golang/go/issues/76901)).
  Les erreurs restent bloquantes et le fuzzing long conserve sa durée.
- Tests E2E : la sortie du simulateur et du bridge est incluse dans le log.

## Docker et déploiement

`Dockerfile` construit l'image du pont ; `.dockerignore` limite le contexte
aux sources Go requises. `tests/test_portainer_config.py` protège les
principaux réglages de sécurité de la stack (pont et Frigate). Le rendu de la
stack sans déploiement est décrit dans
[Versions et vérification](#versions-et-vérification).

## Ce que vérifie la CI

[ci.yml](../.github/workflows/ci.yml), jobs parallèles : `bridge_revision`
(code du pont modifié → `revision` augmentée, `BRIDGE_REVISION` de
l'intégration égale ; [script](../scripts/ci/bridge_revision.sh), aussi lancé
localement par `.claude/skills/verify/check.sh` et, pour augmenter la
révision, par le hook `pre-commit`), `go` (test, race, vet,
build, fuzz 10 000 exécutions par cible, actionlint, `govulncheck`), `ha`
(ruff + pytest, sous HA 2026.11 et 2026.12), `build` + `integration`
(binaires compilés une fois ; RTSP/FFmpeg, backchannel/audio, E2E ; aucun `SKIP`
toléré), `docker` (image construite, démarrée, `/api/v1/status`, rendu de la
stack Portainer sans déploiement, sur amd64 et arm64). `publish` n'a lieu
qu'après succès de tous les jobs : sur `main` (images `edge`, `sha-<commit>`)
et sur un tag `vX.Y.Z` (image `X.Y.Z`, `latest`, puis job `release` qui crée
la release que suit le Marketplace de HA ; voir
[Versions et vérification](#versions-et-vérification)). Jamais sur PR, aucun
déploiement automatique.

Sur une PR, les jobs `build`, `integration` et `docker` sont ignorés uniquement
si tous les fichiers modifiés sont sous `docs/`, `findings/` ou `README.md`.
Tout autre changement, ainsi que chaque push sur `main` et lancement manuel,
conserve la validation complète avant publication. Les tests Go et HA rapides
restent exécutés sur chaque PR.

`govulncheck` échoue si du code appelé est touché par une vulnérabilité
connue, y compris de la bibliothèque standard de la version de Go installée
depuis `go.mod` : une nouvelle publication peut donc faire échouer la CI sans
changement du dépôt. [Dependabot](../.github/dependabot.yml) propose chaque
semaine une PR groupée par écosystème (actions, modules Go, images du
`Dockerfile`, pytest) ; Home Assistant et ses dépendances épinglées, l'image
Frigate et la version de Go de `go.mod` se mettent à jour à la main (pour
l'image `golang`, Dependabot ne propose que les correctifs).

## Versions et vérification

Le [workflow CI](../.github/workflows/ci.yml) teste le Go et l'intégration HA
avant toute publication de `ghcr.io/mtx26/netvue-bridge-go` (amd64 et arm64).
Il y a deux canaux :

| Canal | Déclencheur | Tags d'image | Version du pont (`/api/v1/status`) | Intégration |
|---|---|---|---|---|
| **Stable** | Tag `vX.Y.Z` sur un commit de `main`, égal à la version du manifeste | `X.Y.Z`, et `latest` s'il n'existe pas de version plus haute | `X.Y.Z` | Release GitHub `vX.Y.Z`, créée par la CI après l'image ; le Marketplace la propose |
| **Développement** | Push sur `main` | `edge`, `sha-<commit>` | `<commit>` | Branche par défaut, si le Marketplace est réglé dessus |

Une PR ou un échec des tests ne publient rien. Un tag invalide non plus, et
son exécution CI échoue.

Pour **livrer** une version :

1. Monter la version du manifeste sur `main`, et celle de l'application HA OS
   (`deployment/home-assistant-app/netvue_bridge/config.yaml`, vérifiée par
   un test).
2. Pousser le tag `vX.Y.Z` juste après.

La CI publie alors l'image et la release. Côté application HA OS, le
Supervisor construit l'application sur l'appareil à partir de l'image publiée
`X.Y.Z` de sa version ; il lit les fichiers de l'application sur `main`
toutes les trois heures. La nouvelle version y apparaît donc dès que le
manifeste est monté : tant que l'image `X.Y.Z` n'est pas publiée,
l'installation et la mise à jour échouent, mais l'ancienne version continue
de tourner. La première version de l'application est `0.22.0`.

Utilisateurs : mise à jour, canaux et retour arrière dans
[Installation](./installation.md#mettre-à-jour). Pour revenir à une version
antérieure au canal stable : `…:sha-<commit>` d'un commit poussé sur `main`
dont la CI a réussi (vérifier sur GHCR).

Vérifier la version d'une image téléchargée (`docker pull`) avant de la
déployer ; le label est posé par la CI depuis la première release stable :

```sh
docker image inspect --format '{{index .Config.Labels "org.opencontainers.image.version"}}' <image>
```

Vérifier le rendu de la stack sans rien déployer, depuis la racine du dépôt :

```sh
NETVUE_NODE=validation-node \
NETVUE_SOURCE=192.168.1.10 \
docker stack config -c deployment/go-stack.yaml
```

Cette commande vérifie l'interpolation, pas l'accès au registre ni le
démarrage des services.

### Notes par version

Étapes propres à une version, en plus de la
[mise à jour habituelle](./installation.md#mettre-à-jour) :

- **0.24.0** : mettre à jour l'intégration avant le pont. L'intégration
  0.24.0 ne fait que lire un pont plus ancien (réparation **Pont Netvue à
  mettre à jour**), puis suit sa liste une fois le pont mis à jour. Dans
  l'autre ordre, l'intégration 0.23 retirerait du pont 0.24 les caméras
  ajoutées dans sa page web. Les flux RTSP et Frigate ne s'arrêtent pas.
- **0.25.0** : avec plusieurs instances Frigate dans HA, choisir la sienne
  (réparation **Choisir l'instance Frigate de Netvue Bridge**).
- **0.27.0** : la page web copie des URL RTSP en lecture seule
  (`netvue-view`). Les URL déjà données avec `netvue` marchent toujours, micro
  compris : les remplacer là où le micro ne sert pas.

## Voir aussi

- [Pont Go : commandes et API](./bridge.md)
- [Fonctionnement](./fonctionnement.md)
- [Accueil du wiki](./README.md)
