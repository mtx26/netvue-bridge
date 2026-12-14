# Phase 77 — Feuille de route #32 : pont autonome, HA et Frigate facultatifs

Objectif : mettre en œuvre localement les chantiers de
[#32](https://github.com/mtx26/netvue-bridge/issues/32), sans publication ni
action en production. Ce rapport consigne décisions, tests et limites par
chantier.

## #21 — Dépôt renommé `netvue-bridge`

- Module Go, imports, symbole `-X …/internal/manager.Version`, label OCI,
  manifeste HA, lien du guide TURN et guides pointent vers
  `mtx26/netvue-bridge`. Image `ghcr.io/mtx26/netvue-bridge-go` inchangée.
  Domaine définitif `netvue_bridge` (dossier `custom_components/netvue_bridge`,
  manifeste, `DOMAIN`, nom « Netvue Bridge » dans HA et HACS), avec la
  migration #24. `findings/` et `archive/`
  gardent les anciens noms comme historique ; l'image locale de test
  `netvue-ha-test` garde son nom.
- L'ancienne adresse GitHub redirige (301) ; la page de wiki du guide TURN
  répond.
- HACS 2.x suit un dépôt par son identifiant GitHub et reprend son nouveau nom
  (`HacsRepositories.register`, `common_update_data` : lecture du code, pas
  d'essai). Récupération documentée dans
  [migration-netvue-local.md](../docs/migration-netvue-local.md#procédure).
- 14/12 : dépôt transféré vers `mtx26-home-assistant/netvue-bridge` puis,
  à la demande de l'utilisateur, rendu à `mtx26/netvue-bridge` (même
  identifiant GitHub ; issues, workflows et image
  `ghcr.io/mtx26/netvue-bridge-go` inchangés). `ha-blueprints` et `advanced-camera-card` rendus aussi à
  `mtx26` ; l'organisation ne garde que le dépôt privé `infrastructure`.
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

| Public (`netvue-bridge` ; blueprints dans `mtx26/ha-blueprints`) | Privé (`mtx26-home-assistant/infrastructure`, sans secret) | Hors Git |
|---|---|---|
| Pont, intégration Netvue Bridge, tests, guides, `deployment/go-stack.yaml` et `.env.example` génériques, preuves anonymisées | Valeurs réelles de la stack (nœud, IPv4 source, digest épinglé), configuration Frigate (caméras, zones, masques, prompts, modèle), automatisations et tableaux de bord HA, procédure d'exploitation du serveur | Jetons TURN, clés IA, mots de passe : secrets Docker ou stockage HA |

Le dépôt privé référence une version publiée (tag ou digest), jamais une copie
du code.

Restauration isolée (14/12, consigne d'ordre de #32) : `scripts/restore-check.sh`
rend l'exemple public `deployment/compose.yaml`, lance le pont avec ses
réglages et deux caméras simulées sur un réseau interne, archive le volume
`/data`, le supprime, le restaure dans un volume neuf : mêmes caméras, noms et
qualités, administrateur gardé, création du compte refusée (409), aucun reste.
Procédure documentée dans `installation.md` et le guide anglais. Non fait :
inventaire et restauration des données réelles (privées, autorisation
requise).

## #24 — Migration définitive

Nouveau découpage de #32 (14/12) : migration à sens unique `netvue_local` →
`netvue_bridge` (#21), avec sauvegarde et reprise, sans domaine parallèle.
Inventaire, destinations et reprise : [migration-netvue-local.md](../docs/migration-netvue-local.md).

Décisions :

- HA ne charge pas une intégration sans entrée : la migration est lancée par
  « Ajouter Netvue Bridge », qui reprend l'entrée `netvue_local` (données,
  options, sous-entrées avec leurs identifiants). L'achèvement (entités puis
  appareils, puis suppression de l'ancienne entrée) est rejoué au début de
  chaque mise en place jusqu'à réussite.
- Les entités passent avant les appareils : HA 2026.11 supprime les entités
  restées sur l'ancienne entrée d'un appareil déplacé (constaté en test).
- Sauvegarde dans `.storage/netvue_bridge.migration` (0600) avant tout
  changement. HACS laisse le dossier `netvue_local` : son `async_remove_entry`
  supprimerait les sessions du pont, d'où le retrait des sous-entrées avant
  celui de l'entrée.
- Fusion des entrées d'avant 0.6 retirée : Netvue Local 0.21.0 les convertit.

Tests (`tests/ha/test_migration.py`) sur les registres d'une installation
0.21.0 produits par le vrai code `v0.21.0`
(`tests/ha/fixtures/make_netvue_local_0_21_0.py`) : identifiants, noms donnés
par l'utilisateur, entités désactivées, options, TURN et flux conservés ;
second passage sans effet ; automatisations sur entité et appareil ;
interruption au milieu puis reprise ; ancien dossier HACS présent (sessions du
pont gardées) ; entrée Netvue Bridge préexistante (rien déplacé). E2E HA↔Go
local réussi après renommage. Non essayé : vrai HA mis à jour par HACS.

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

## #13 — Pont sur une autre machine

- Contre-analyse indépendante : jeton porteur en fichier (secret Docker)
  plutôt que le compte administrateur de #23 ; pas de TLS intégré (proxy
  inverse ou VPN documentés) ; flux d'un HA distant par une option RTSP du
  pont avec identifiants, car un relais go2rtc ne transmet pas de façon
  prouvée le backchannel du micro (Q3 : option A appliquée, désactivée par
  défaut).
- Pont : `NETVUE_API_TOKEN_FILE` (16 caractères au moins) rend le jeton
  obligatoire sur toutes les routes, boucle locale comprise (un proxy inverse
  rend tout client local) ; `--listen` hors boucle locale refusé sans jeton ;
  le healthcheck envoie le jeton.
- HA : section repliée « Connexion au pont » (URL `http(s)://hôte:port`, jeton
  masqué) à l'ajout et dans Reconfigurer ; absente, le pont de la machine
  (`127.0.0.1:8765`) reste utilisé sans reconfiguration. Erreurs distinctes :
  injoignable, jeton refusé, URL invalide. Jeton et URL absents des
  diagnostics et des états.
- Flux (option A de la question Q3, désactivée par défaut) : `--rtsp-listen`
  (port 8554 imposé) hors boucle locale seulement avec le jeton ; les lecteurs
  distants donnent `netvue` et un mot de passe HMAC dérivé du jeton, distinct
  de lui (un lecteur ne peut pas administrer le pont) et sans second secret à
  saisir ; la boucle locale (Frigate de la pile) en est dispensée. HA lit, sonde
  et miniaturise les flux sur l'hôte du pont ; Frigate garde ses chemins locaux.
- Revue indépendante appliquée : suppression de l'intégration envoyée au pont
  de l'entrée (et non au pont local) ; jeton gardé seulement pour la même URL
  et caractères de contrôle refusés ; sessions de l'ancien pont arrêtées lors
  d'un déplacement, après déchargement de l'entrée (sinon le coordinateur les
  recrée) et avec journal en cas d'échec ; TURN précédent non renvoyé à un
  nouveau pont ; `--rtsp-listen` limité à la boucle locale ou à toutes les
  interfaces (Frigate de la machine lit la boucle locale). Contrat gortsplib
  v5.7.0 vérifié : aucune méthode ne lit un flux sans authentification.
- Tests : Go (adresses d'écoute API et RTSP, jeton, 401/200 sur l'API réelle,
  healthcheck, 401 RTSP hors boucle locale, Basic/Digest et backchannel avec
  identifiants, mot de passe figé identique en Go et en Python) ; HA (pont
  distant, erreurs, suppression, déplacement aller-retour, URL et sonde
  authentifiée). Image `--network` interne, pont et clients dans des
  conteneurs distincts : API 401 sans jeton, 200 avec ; DESCRIBE 401 sans ou
  avec de mauvais identifiants, 404 (chemin vide) avec les bons.
- Limites : micro d'un HA distant par go2rtc avec identifiants non prouvé
  (testé avec le client gortsplib seulement) ; pas de lecture réelle à travers
  deux machines ; un 401 en
  fonctionnement n'ouvre pas la réauthentification native de HA ; RTSP non
  chiffré (LAN ou VPN).

## #14 — Lecteurs RTSP sur une autre machine

- Pas de relais go2rtc : l'option `--rtsp-listen` de #13 répond déjà au besoin
  (lecture authentifiée, sans accès à l'API), sans nouvelle instance.
- Essai sur un réseau Docker interne : simulateur `netvue-sim -audio`, image
  du pont avec jeton, lecteurs FFmpeg 8.1.3 de l'image HA 2026.12.2, chacun dans
  son conteneur.
  - Sans identifiants ou avec de mauvais : 401.
  - HD : H.264 + AAC ; SD : H.264.
  - Deux lecteurs simultanés de 5 s : aucune erreur.
  - Session de la caméra connectée, aucun panic.
- Rejouable : `scripts/remote-rtsp-check.sh` (vérifications 401, HD et SD).
- Le guide d'installation donne les URL HD et SD et le calcul du mot de passe
  avec `openssl` (même valeur que le pont, espaces et CRLF du fichier ignorés).
- Limites :
  - VLC, OBS et un NAS réel n'ont pas été essayés ;
  - le mot de passe est commun à tous les lecteurs distants (révocation =
    changement de jeton) ;
  - la reprise côté lecteur et la matrice #18 restent à faire.

## #26 — IA choisie dans Frigate

- Recherche dans le code de Frigate 0.18.4 : `runtime_options` est transmis
  à Gemini, Ollama, OpenAI et Azure, mais ignoré par llama.cpp ; Frigate
  n'impose aucun schéma aux descriptions d'objets et ne bascule pas d'un
  fournisseur à l'autre.
- Netvue Bridge 0.22.0 n'écrit plus l'IA de Frigate (prompt, objets, schéma) :
  `_ai_updates`, ses constantes et l'écouteur d'options sont supprimés. Les
  réglages écrits par 0.21 restent dans Frigate et continuent de fonctionner.
  Les alertes lisent le même JSON quel que soit le fournisseur.
- `docs/frigate.md` : trois parcours (Ollama local, Gemini, OpenAI/Azure),
  exemples de schéma, champs lus et mise à jour depuis 0.21.
- Tests : aucune écriture dans Frigate, ni à la synchronisation ni au
  changement des objets d'alerte ; le même verdict, compact ou indenté, mène
  à la même décision.
- Limite : seul le prompt des personnes a été réglé sur caméras réelles, avec
  Gemini ; Ollama n'a pas été essayé.

## #25 — Alertes et blueprint SgtBatten

Nouveau découpage (14/12) : #25 devient BP2 Frigate Smart Notifications (37
champs) et #34 BP1 (marquage et confirmation MQTT), dans `ha-blueprints`.
SgtBatten reste la référence de comparaison ; les résultats ci-dessous sont
conservés.

- Tableau des écarts avec le blueprint 0.14.0.2y (`Stable.yaml` lu), avec
  le niveau de preuve de chaque ligne (`docs/alerts-comparison.md`, retiré en
  0.23.0, dans l'historique Git).
- Décision, remplacée par le retrait ci-dessous :
  - le blueprint pour les alertes classiques ;
  - dans l'intégration : verdict JSON, retrait d'une fausse alerte, attente
    bornée de l'IA, livraison prioritaire et alertes de perte de flux.
- Rejeu MQTT synthétique du blueprint SgtBatten fait.

Retrait des alertes de l'intégration (14/12, 0.23.0) : BP2, publié dans
`ha-blueprints`, envoie désormais les alertes, et l'intégration plus aucune
notification. Retirés : `alerts.py` (revues, objets et descriptions de
Frigate par MQTT, notifications, journal, sous-étiquettes `fausse alerte`,
alertes « caméra hors ligne »), le formulaire d'options, ses traductions et
`docs/alerts-comparison.md`, devenu sans objet. Les options `alert_*` des
entrées existantes sont supprimées au premier chargement (les autres
gardées) et la migration depuis `netvue_local` ne les reprend plus ; pas de
montée de version d'entrée ni d'`async_migrate_entry`, que Netvue Bridge n'a pas. Seul l'abonnement
MQTT à `frigate/available` reste, déplacé dans `frigate.py` : il retrouve les
noms des caméras à chaque démarrage de Frigate. Testé hors ligne (chargement
d'une entrée avec d'anciennes options, migration 0.21.0, démarrage de
Frigate) ; à faire : régler BP2 en production après la mise à jour.

## #29 — Guides français et anglais (début)

- `docs/en/README.md` : parcours pont seul, Portainer, HACS, HA et lecteurs
  distants, trois parcours d'IA, dépannage, mises à jour, licence.
- Licences tierces relevées dans le cache des modules Go (MIT ou BSD) et la
  configuration FFmpeg de l'image (sans `--enable-gpl` : LGPL 2.1+).
- Limites : pages détaillées non traduites ; guide non suivi sur une
  installation vierge.

## #23 — Interface web locale

- Décisions :
  - l'interface est dans le pont (`internal/manager/web.go`, une page
    `web/index.html` intégrée, sans dépendance ni outil de build) ;
  - un seul administrateur. Le mot de passe est en PBKDF2-SHA256 de la
    bibliothèque standard, dans `admin.json` à côté de
    `NETVUE_CAMERAS_FILE`. Les sessions sont en mémoire ;
  - la création du compte exige le jeton d'API quand il existe ; sans jeton,
    l'API n'écoute que la boucle locale ;
  - contre la CSRF, `http.CrossOriginProtection` de la bibliothèque standard
    (il remplace un en-tête maison après la revue) ; le cookie est
    `SameSite=Strict` et la page a une CSP ;
  - sans jeton, l'API de la boucle locale reste ouverte (HA, Frigate) : le
    compte protège l'interface et le direct seulement.
- Pilotage (remplacé en 0.24.0 par #52, ci-dessous) :
  - une caméra porte `managed_by: web` quand elle vient de l'interface. HA
    ne la supprime pas ;
  - l'interface refuse d'arrêter ou de supprimer une caméra de HA (409) ;
  - HA prend en charge une caméra de l'interface qu'il configure : il la
    rajoute, ce qui retire `managed_by` (test HA).
  - Les modifications se font en supprimant puis en rajoutant la caméra,
    l'ancien réglage étant restauré si l'ajout échoue.
- Direct : FFmpeg de l'image, élargi à RTSP sur TCP, au muxer MP4 et aux
  parseurs H.264 et AAC (LGPL, environ 2 Mo de plus). Il copie le flux de la
  boucle locale en MP4 fragmenté, sans réencodage.
  - Au plus 4 directs, processus tué à la fermeture.
  - Le direct utilise les horodatages d'arrivée : sans eux, le sous-flux du
    simulateur arrivait avec des DTS nuls et FFmpeg n'en finissait pas de
    l'analyser (constaté, cause côté flux non instruite).
  - Écarté : multiplexeur fMP4 en Go (plus de code), WebRTC (retiré, #13).
- Tests Go :
  - compte : création, mauvais jeton, mot de passe court, en-tête manquant,
    connexion, déconnexion, changement de mot de passe qui ferme les autres
    sessions, persistance du compte mais pas des sessions ;
  - propriété des caméras ;
  - direct avec un faux FFmpeg : arguments, fin à la fermeture, flux perdu
    (502), limite (503), refus après déconnexion.
- Test HA : une caméra `web` absente de HA n'est pas supprimée.
- Bout en bout dans un réseau Docker interne : deux caméras simulées, l'image
  du pont et Chromium (Playwright). Parcours de l'issue :
  - création du compte, ajout de deux caméras, sessions connectées ;
  - URL RTSP avec identifiants, direct en MP4 (`ftyp`) ;
  - modification SD → HD ;
  - aucun FFmpeg restant ;
  - flux `live.mp4` lus par ffprobe (HD H.264 + AAC, SD H.264) ;
  - redémarrage du pont : caméras et réglages conservés, nouvelle connexion
    demandée ;
  - mobile 390 px en anglais, changement de mot de passe, 401 après
    déconnexion.
- Corrections après revue :
  - pas de contournement trouvé avec jeton ;
  - le direct exige une session même sans jeton ;
  - prise en charge réelle par HA ;
  - échéance d'écriture de 10 s et `-timeout` RTSP ;
  - une vérification de mot de passe à la fois (429) ;
  - hachage calculé seulement si aucun compte n'existe ;
  - `fsync` de `admin.json` ;
  - erreur de restauration affichée.
- Limites :
  - le Chromium libre n'a pas de décodeur H.264 : la lecture à l'écran reste
    à voir dans Chrome ou Firefox ; Safari et iOS (MP4 continu sans `Range`)
    probablement non pris en charge ;
  - essai réel non fait ;
  - le script Playwright n'est pas versionné (paquet non disponible hors
    ligne).

## #30 — Diagnostics par caméra

Contre-analyse indépendante (HA 2026.11.2 lu dans l'image de test) : elle
corrige le plan initial.

| Donnée | Source | Décision |
|---|---|---|
| Cadence (Images par seconde) | `health.frame_rate` | Gardée active : seul signal des « images-clés seules », cité par le dépannage |
| Débit, résolution | `health` | Diagnostic, désactivés par défaut |
| État de la session | `state` | Désactivé par défaut : le Diagnostic caméra montre ces états |
| Sous-flux SD | `sub_stream.state` | Déjà « Détection Frigate indisponible » dans HA ; l'interface web explique ce qui reste utilisable, seulement quand le flux principal tourne |
| Dernière image, durée de coupure | `health` | Pas d'entité (historique écrit à chaque interrogation) ; déjà dans les diagnostics téléchargeables |
| Reconnexions, dernière erreur | `health` | Déjà attributs du Diagnostic |
| Durée de session, lecteurs RTSP | — | Non ajoutés : utilité faible (les lecteurs ne chargent pas la caméra) |

- `entity_registry_enabled_default` ne touche que les nouvelles entités :
  - les entités existantes restent actives ;
  - elles changent seulement de section (Diagnostic) ;
  - un test le vérifie.
- Le bouton s'appelle désormais « Relancer la session du pont ».
  - L'`unique_id` est inchangé.
  - Sur une nouvelle installation, l'`entity_id` suit le nom anglais
    (`…_restart_bridge_session`), et aucune carte ni blueprint du dépôt ne
    s'y réfère.
  - « Gestionnaire Netvue indisponible » devient « Pont Netvue indisponible ».
- Le test E2E HA↔Go de la CI lisait le capteur de session : il lit
  désormais le Diagnostic. La revue a reproduit l'échec hors CI, puis le
  succès après correction.
- Commandes matérielles : aucune n'est exposée.
  - Le micro est proposé à toute caméra (`two_way_audio`), mais n'est
    confirmé que sur des Vigil, en alternat (preuves 1 + 2).
  - Ne pas conditionner le micro sur `P[5]`, dont le sens n'est pas établi.
- Limites :
  - pas d'essai réel ;
  - la perte du sous-flux dans l'interface n'est testée que par lecture du
    code (le simulateur ne coupe pas le sous-flux seul).

## #17 — Application Home Assistant OS

- Sources : la documentation des contributeurs HA (`contributors.home-assistant.io/apps`)
  et le code du Supervisor (`supervisor/apps/`, `supervisor/docker/app.py`),
  lus par un sous-agent. Points établis :
  - `environment` est transmis au conteneur ;
  - `host_network` donne `network_mode: host`, et Core est lui aussi en
    réseau hôte ;
  - aucun `user=` n'est imposé : le `USER` de l'image est gardé ;
  - le dossier de données est créé par `mkdir`, sans `chown` vu (lecture
    partielle) ;
  - en construction locale, `BUILD_VERSION` est passé ; sans `build.yaml`,
    le Dockerfile porte son propre `FROM` ; le Supervisor ajoute ses labels.
- Choix :
  - construction locale (`FROM ghcr.io/mtx26/netvue-bridge-go:${BUILD_VERSION}`,
    `USER root`, `run.sh`) plutôt qu'une seconde image publiée ;
  - `run.sh` lit `source` dans `/data/options.json` (format vérifié par le
    schéma), donne `/data` à l'uid 10001, puis lance le pont par `setpriv`
    sans droits root ;
  - réseau de l'hôte (diffusion UDP), API et RTSP sur la boucle locale, que
    HA lit sans jeton ;
  - pas de découverte Supervisor : l'URL par défaut de Netvue Local suffit.
- Tests :
  - test `HomeAssistantAppTest` : version de l'application égale au
    manifeste, `FROM` de la version, réseau de l'hôte, environnement ;
  - Supervisor simulé entre conteneurs (construction locale depuis l'image
    du pont, `/data` en root avec `options.json`, `--init`, réseau interne) :
    - sans source, arrêt avec un message ;
    - le pont tourne en uid 10001 (seul `docker-init` reste root) ;
    - caméra ajoutée, connectée, `cameras.json` en 10001 ;
    - caméra retrouvée après redémarrage.
- Revue indépendante, avec le validateur du Supervisor exécuté sur
  `config.yaml` et `repository.yaml` : aucun bloquant. Corrections faites :
  - la fenêtre entre la montée du manifeste et la publication de l'image
    est documentée (pousser le tag aussitôt) ;
  - les ports 8554 et 8765 doivent être libres sur l'hôte ;
  - le `HEALTHCHECK` a un `--start-interval` de 2 s ;
  - libellés de l'option ;
  - contrôle de source vide retiré (le schéma la refuse) ;
  - accès sans jeton documenté ;
  - simulation versionnée : `scripts/ha-app-check.sh`.
- Limites :
  - aucun essai sur un vrai HA OS (installation, mise à jour, restauration,
    sauvegarde) ;
  - seul amd64 est essayé ;
  - l'application Frigate (hors réseau de l'hôte) ne lit pas la boucle
    locale ;
  - la propriété de `/data` sur HA OS reste à confirmer (le script couvre
    les deux cas).

## #15 — Liaison Frigate depuis le pont : étude de l'API

Essai sur un Frigate 0.18.4-e078001 jetable (image `stable`, `--network none`,
configuration d'essai à deux caméras, port interne 5000) :

| Opération (`PUT /api/config/set`) | Résultat |
|---|---|
| Ajout comme Netvue Local (`update_topic` `config/cameras/<clé>/add`, `requires_restart: 1`) | 200, caméra écrite dans `config.yml`, visible dans `GET /api/config` |
| `friendly_name` seul (`requires_restart: 0`) | 200, appliqué sans redémarrage |
| Second ajout sur la même clé, autre URL | 200 **sans conflit** : fusion profonde, la liste `inputs` est remplacée, `friendly_name` gardé |
| `friendly_name` d'une caméra absente | 400 (configuration invalide) : un renommage ne crée pas de caméra fantôme |
| Port authentifié 8971 sans connexion | 401 |
| Redémarrage | Clé, nom et entrées conservés ; l'autre caméra et sa zone intactes |

Conséquences :
- aucune écriture ciblée n'est atomique (pas de `If-Match`) ;
- l'appelant doit lire puis écrire, et seulement sur une clé qu'il a créée
  ou qu'on lui a associée explicitement ;
- un renommage par `friendly_name` est sûr.

La comparaison avec une version de Frigate plus récente n'est pas faite : il
n'y a pas d'autre image locale, et un téléchargement ne servirait qu'à cette
comparaison.

Implémentation (Q6 levée pour le développement isolé) :

- Pont : `internal/manager/frigate.go`, activé par `NETVUE_FRIGATE_URL` ;
  par caméra `link` ou `adopt`, une seule boucle d'écriture, relecture avant
  et après chaque écriture, conflits codés sans écriture, nouvel essai toutes
  les 60 s si Frigate ne répond pas. `adopt` reprend la caméra qui lit le
  flux (clé de HA, `entree`) et garde sa clé dans `cameras.json`.
- HA : quand le pont lie Frigate, l'intégration n'écrit plus dans Frigate ;
  elle envoie au pont le nom et le choix « Ajouter à Frigate » de chaque
  caméra (`adopt` si elle l'avait déjà ajoutée) et retient la clé liée.
- #47 : une caméra de HA est refusée (409) à tout changement depuis
  l'interface web, y compris un nouvel ajout (auparavant 200 sans effet).
- Tests : faux Frigate `httptest` à fusion profonde (création une fois,
  rejeu sans écriture, renommage ne touchant que `friendly_name` avec la
  configuration entière comparée, conflits de clé et de flux, adoption,
  indisponibilité puis reprise, changement d'adresse, retrait sans
  suppression, nom changé dans Frigate) ; côté HA, seul écrivain, adoption
  d'une caméra ajoutée par HA, caméra décochée.
- Essai contre un vrai Frigate 0.18.4 jetable (image épinglée par la stack,
  réseau Docker interne, Frigate partageant l'espace réseau du pont, un
  simulateur) : sans URL aucune requête ; `link` crée la caméra (une
  lecture, une écriture, une relecture) et Frigate lit le flux (5 i/s) ;
  renommage par `friendly_name` seul, sans redémarrage de Frigate ; rejeu
  après redémarrage sans écriture ; conflits `key_exists` et
  `renamed_in_frigate` sans écriture ; `adopt` d'une caméra sous une autre
  clé ; Frigate arrêté puis relancé : `unavailable`, liaison 60 s plus tard,
  sans boucle ; lien retiré et caméras supprimées : configuration identique.
  Défaut trouvé et corrigé : Frigate 0.18 laisse `detect.enabled` à faux,
  les caméras ajoutées (pont et HA) ne détectaient rien. Non couverts :
  `stream_in_use` et qualité `sd` en réel.
- Revue : une relecture impossible faisait planifier la caméra suivante sur
  une configuration vide (écrasement d'une caméra de Frigate), et une course
  de données sur la clé : corrigées avec tests.
- Non fait : flux go2rtc créé par le pont, bascule de l'installation réelle
  (#24).

Décision du propriétaire (0.25.0) : deux liaisons Frigate faisaient la même
chose ; seule celle de l'intégration reste, le pont redevient générique.

- Retiré : `internal/manager/frigate.go` et ses tests, `NETVUE_FRIGATE_URL`
  (stack, Compose, `.env.example`, certificats CA de l'image, devenus
  inutiles), champ `frigate` des caméras (API, `cameras.json`, `POST` et
  `PATCH`, qui le refusent désormais comme tout champ inconnu),
  `frigate_link` du statut, champ et étiquettes Frigate de la page web ;
  côté HA, `bridge_links`, le mode envoyé au pont, la réparation
  `frigate_conflict` et l'identité `+frigate`. Révision du pont : 4.
- Chargement tolérant : un `cameras.json` de 0.24 (`frigate` en chaîne ou en
  objet, `frigate_name`, `frigate_key`) se charge, les champs sont ignorés
  puis effacés au prochain enregistrement (test Go). Rien n'est retiré de
  Frigate.
- Ajouté : section repliable « Frigate » des réglages du pont (ajout et
  Reconfigurer), sélecteur `config_entry` de l'intégration `frigate`, comme
  BP1 et BP2 ; donnée `frigate_entry` (`""` : aucune). Vide, rien n'est
  ajouté ni renommé et « Ajouter à Frigate » disparaît du formulaire de
  caméra ; choisie, `frigate.py` utilise son URL. La seule instance est
  proposée à l'ajout.
- Migration : au chargement, une entrée sans `frigate_entry` (0.24 ou avant,
  ou reprise de Netvue Local) prend la seule entrée Frigate active avec URL ;
  avec plusieurs, aucune et une réparation persistante « Choisir l'instance
  Frigate », retirée à l'enregistrement des réglages.
- Corrigé : la description de Reconfigurer affichait « Jeton … enregistré :
  — » ; reformulée, sans valeur non traduite.
- Tests rouges puis verts : Go (`cameras.json` hérité, statut sans Frigate,
  `PATCH {"frigate"}` refusé) ; HA (formulaire, sélecteur vide, instance
  choisie parmi deux faux Frigate, migration à une et à deux instances,
  réparation puis choix, faux pont qui refuse tout champ inconnu).
- Audit (même version) :
  - D1 : l'intégration écrivait toujours `rtsp://127.0.0.1:8554/…` dans
    Frigate. Elle écrit désormais l'URL où HA lit le flux : l'hôte du pont de
    **Connexion au pont** avec `netvue:<mot de passe dérivé>` (utilisateur
    gardé pour le micro du go2rtc de Frigate), `127.0.0.1` pour le pont de la
    machine de HA. Ce dernier cas reste lisible par un Frigate sur le réseau de
    la machine du pont seulement (choix le plus simple, documenté) ; la
    production (pont et Frigate sur la même machine) ne change pas, et les
    caméras déjà proposées ne sont pas réécrites. Un pont distant n'empêche
    plus l'ajout. Test rouge puis vert.
  - Démarrage : l'ajout à Frigate tournait en tâche suivie, que HA attend
    avant d'avoir démarré ; un Frigate lent le retardait (test rouge avec un
    faux Frigate bloqué). Il tourne en tâche de fond.
  - D4 : candidat `stun:8555` dans la configuration de départ de Frigate
    (stack, test), documenté ; il n'ouvre aucun port.
  - Preuves citées : réel du 14/12 en 4G (commentaire de #53) : direct de
    Frigate en environ 0,5 s par le chemin direct grâce à `stun:8555`, micro
    par le go2rtc de Frigate ; essai isolé du 14/12 (réseau Docker interne,
    simulateur, pont 0.24.0 avec jeton, Frigate 0.18.4 sur sa propre IP) :
    détection à 5 i/s, enregistrement, export, relecture HLS, micro par le
    go2rtc 1.9.14 de Frigate (47 trames de talkback en 6 s), reconnexion.
  - D5 et D3 : micro par le go2rtc de Frigate constaté en réel, qualité SD en
    production, parcours du Marketplace de HA 2026.12 (désinstaller puis
    installer, sans jamais supprimer l'entrée) corrigés dans la doc.
- Reste à vérifier en production : chargement du `cameras.json` réel par le
  pont 0.25, instance choisie d'office, aucune caméra rajoutée ni renommée à
  tort dans Frigate.

## #28 — Canaux stable et développement

- Contre-analyse indépendante :
  - tout reste dans `ci.yml` ;
  - `main` ne publie plus `latest` ;
  - un tag ne publie pas `sha-<commit>`, pour éviter une course avec `main` ;
  - pas de tag mobile `X.Y` ;
  - la version vaut `X.Y.Z`, sans `v` ;
  - la release est créée par la CI après l'image : HACS ne propose jamais une
    version dont l'image manque.
- `scripts/ci/image_tags.py` vérifie le tag avant la connexion au registre :
  semver strict, égal au manifeste, commit ancêtre de `origin/main`.
- Le job `release` a seul `contents: write`.
- Tests : `tests/test_image_tags.py` couvre main, un tag valide, des tags
  invalides, un tag différent du manifeste, un tag hors de main et une PR,
  ainsi que les dépendances et droits des jobs `publish` et `release`.
  actionlint passe.
- Limites :
  - aucun déclenchement réel ;
  - il reste deux décisions à l'utilisateur : protéger les tags `v*` et quand
    taguer `v0.22.0` (Q5) ;
  - le comportement de HACS face à un tag sans release n'est pas vérifié.
- Revue indépendante sans point bloquant. Corrections faites :
  - `latest` n'est jamais rendu à une version plus ancienne (cas d'une
    relance ou de deux tags) ;
  - le déclencheur sur tag est testé ;
  - `AGENTS.md` compte le tag parmi les publications.

## #18, #19, #20 — Compatibilité, commandes, ONVIF

- #18 : [compatibility.md](../docs/compatibility.md), avec une preuve par
  ligne (réel, CI, synthétique, non testé) et la procédure de reproduction.
  Les lignes Frigate restent « en production, validation prolongée en cours ».
- #19 : [netvue-commands.md](../docs/netvue-commands.md), rédigé avec un
  sous-agent protocole en lecture seule et 5 tests hors ligne relancés.
  - Corrigé au passage : `netvue-protocol.md` et la spécification
    annonçaient encore le niveau Wi-Fi retiré en phase 75.
  - Le sens de `P[5]` (capacité ou état) reste une hypothèse.
- #20 : pas de serveur ONVIF dans le pont. La sortie `onvif` de go2rtc
  (documentation lue) couvre les clients qui l'exigent, sans micro ni
  WS-Discovery.

## #31 — Images précédant le suivi (étude du prototype)

Le prototype a été étudié en lecture seule dans la copie d'origine
(`deployment/frigate/`, non commité). Il n'est pas repris : aucune image ni
donnée privée n'est copiée.

- **Fonctionnement :**
  - une image Frigate 0.18.4 modifie `object_descriptions.py` ; une empreinte
    SHA-256 bloque la construction si Frigate change ;
  - seule la description finale d'une personne est concernée, sur les caméras
    de `NETVUE_PREVIEW_CAMERAS` ;
  - au plus trois aperçus du cache `preview_frames` de la même caméra sont
    ajoutés, pris dans les 4 s qui précèdent le suivi et espacés d'au moins
    1 s ;
  - ils passent avant les vignettes natives, gardées dans l'ordre, sans
    dépasser 10 images ;
  - aucun appel supplémentaire au fournisseur.
- **Vérifié hors réseau** dans l'image `frigate:stable` locale :
  - version `0.18.4-e078001` ;
  - empreinte du fichier modifié identique ;
  - les 4 tests de sélection passent : même caméra, fenêtre de 4 s, cache
    absent ou partiel, espacement.
- **Constat :** les aperçus du cache font 180 px de haut (`PREVIEW_HEIGHT`
  de Frigate). Un colis vu brièvement y est petit. Le gain dépend du modèle et
  n'est pas mesuré.
- **Recommandation :**
  - ne pas livrer d'image Frigate modifiée (maintenance à chaque version) ;
  - mesurer d'abord, à prompt et modèle constants, livraisons manquées, faux
    positifs, latence et coût, sur un lot jour et nuit avec un quota de test
    séparé. Cette mesure demande des médias réels et un fournisseur d'IA,
    deux actions externes non autorisées ici ;
  - si le gain est confirmé, proposer aux mainteneurs de Frigate une option
    native, désactivée par défaut, avec durée et nombre d'images réglables.
    Les aperçus en plus quitteraient le réseau avec un fournisseur distant.

## #52 — Le pont, référence des caméras (0.24.0)

- Décisions du propriétaire (14/12) : une seule liste, celle du pont ; HA
  la suit dans les deux sens ; un seul nom par caméra ; migration sans
  action ; un pont vidé ou autre reçoit les caméras de HA sans suppression ;
  supprimer l'intégration laisse les caméras ; nom de flux fixe ; un pont trop
  ancien est seulement lu. Ordre de mise à jour retenu après la revue :
  l'intégration d'abord (le pont d'abord, HA 0.23 retirerait les caméras de la
  page web, qui n'ont plus `managed_by`).
- Pont : `managed_by` et le 409 de l'interface retirés ; `PATCH
  /api/v1/cameras/{host}` modifie sur place (adresse, qualité, nom, lien
  Frigate), sans retrait-ajout, donc sans `key_exists` ; `instance_id` dans
  le statut (`bridge_id` à côté de `cameras.json`) ; un `cameras.json`
  illisible empêche le démarrage (un pont vide ferait retirer les caméras
  de HA). Révision 3.
- HA : le coordinateur lit la liste et crée, met à jour ou retire les
  sous-entrées (connues par le nom de flux) ; seuls les flux, le renommage
  d'appareil et la suppression d'une sous-entrée écrivent dans le pont.
  Aucune boucle : ce qui est recopié du pont n'est jamais renvoyé (testé),
  et une caméra en cours de suppression n'est pas recréée. Un pont d'une
  autre identité (autre pont, volume perdu, entrée 0.23) reçoit les caméras
  de HA et les noms manquants ; il n'est suivi qu'une fois complet. Pont
  trop ancien : lu seulement, avec réparation.
- Suivi d'adresse par numéro de série gardé dans HA (le plus simple : code
  et tests existants), qui écrit l'adresse dans le pont ; deux caméras qui
  échangent leurs adresses sont retirées puis rajoutées (lien Frigate en
  `adopt`). Limite : sans HA, le pont ne suit pas une caméra qui change
  d'adresse.
- Tests : Go (`PATCH`, lien Frigate gardé, ancien `cameras.json`, fichier
  illisible, identité) ; HA avec le faux pont (ajout, retrait, modification
  et renommage des deux côtés, refus du pont, migration 0.23 simulée, pont
  vidé, pont ancien, suivi d'adresse et échange). Écrits avant le code :
  rouges sur `origin/main`, verts ensuite.
- Revue indépendante : corrigés, chacun avec son test rouge puis vert,
  un échange d'adresses interrompu (les caméras retirées du pont ne sont plus
  retirées de HA : l'entrée cesse de suivre le pont et les lui renvoie), deux
  `PATCH` simultanés (le second annulait la qualité du premier), un `PATCH`
  abandonné par l'appelant (caméra laissée arrêtée), la suppression d'une
  caméra par une adresse périmée, et un refus du pont journalisé toutes les
  30 s. Restent : un nom vidé dans le pont n'est pas recopié dans HA ; un
  renommage par la page de l'appareil pendant une lecture du pont peut
  revenir à l'ancien nom (fenêtre de quelques ms).
- Reste : mise à jour réelle (trois caméras, noms poussés, `entity_id` et
  flux inchangés), page web en navigateur, `scripts/restore-check.sh`.

## #53 — TURN retiré de Netvue (0.24.0)

- Constat du propriétaire (14/12, production) : le TURN du pont ne servait
  qu'au lecteur natif de HA ; la page Caméras de Frigate ne l'a jamais
  utilisé. Décision : retirer tout le TURN ; le relais distant de toutes les
  caméras se règle dans HA (intégration communautaire Cloudflare TURN,
  `web_rtc: ice_servers` ou Nabu Casa).
- Retirés : client Cloudflare et `webrtc/config`, `webrtc/ice` du pont,
  variables `NETVUE_CLOUDFLARE_TURN_*` ; `turn.py`, champs TURN des
  formulaires, renvoi par le coordinateur, serveurs ICE ajoutés par la
  caméra, traductions et tests de l'intégration. La caméra garde la
  configuration ICE de HA (testé : un serveur enregistré dans HA arrive au
  go2rtc).
- Migration : `without_turn`, sur le modèle de `without_alerts`, retire les
  clés `turn_*` au chargement et à la reprise de Netvue Local (testé).
- HA 0.23 ne charge plus avec un pont 0.24 (son envoi TURN reçoit 404,
  entrée « non prête ») : une raison de plus de mettre à jour HA d'abord.
- Reste : essai en 4G avant et après l'intégration Cloudflare TURN.

## Limites

Aucune action externe : ni push, ni release, ni HACS réel, ni caméra, ni
production. Les validations réelles restent listées dans la
[roadmap](../docs/roadmap.md).
