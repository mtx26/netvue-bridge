# Netvue Bridge — instructions communes aux agents

Source unique des instructions partagées par Claude Code, GitHub Copilot et
Codex. Les fichiers propres à un outil y renvoient au lieu de les répéter.

## Projet

Passerelle locale Netvue Vigil LAN → serveur RTSP du pont → Home Assistant
(go2rtc) et Frigate.

- Go : `cmd/netvue-bridge/` (commandes), `internal/netvue/` (protocole et
  médias, simulateur `netvuetest`), `internal/manager/` (sessions
  multi-caméra, API, TURN, talkback par backchannel RTSP).
- Python : intégration HA `custom_components/netvue_local/` (lecteur et micro
  natifs de HA). Détection, enregistrement et relecture : Frigate (stack).
- Déploiement Docker/Portainer : `deployment/`, `Dockerfile`.
- `archive/` : code retiré (ancienne passerelle Python, WebRTC du pont, IA
  et enregistrement maison), historique uniquement.
- `docs/` : documentation active ; `findings/` : rapports de phase.

Le logiciel doit rester simple et lisible, fiable et performant, économe,
facile à configurer et à installer avec Portainer, multi-caméra, facile à
maintenir et à faire évoluer.
**Objectif : la solution la plus simple qui répond correctement au besoin ;
qualité et fiabilité prioritaires.**

## Principes de développement

Ordre de décision : **REUSE → REPLACE → SIMPLIFY → IMPLEMENT**.

1. **Reuse** : réutiliser ce qui existe (code du dépôt, bibliothèque standard,
   dépendances présentes, capacités natives de Go, HA, go2rtc, Frigate, FFmpeg).
2. **Replace** : remplacer une logique maison complexe par une bibliothèque
   spécialisée fiable ou une capacité native lorsque c'est plus simple.
3. **Simplify** : examiner ce qui peut être supprimé, fusionné ou simplifié
   avant d'ajouter quoi que ce soit.
4. **Implement** : écrire seulement ensuite le code nécessaire, au plus simple.

- Rechercher la cause profonde ; ne pas contourner un symptôme, masquer une
  erreur ni rendre récupérable une erreur critique sans justification.
- Minimiser abstractions, constantes, dépendances, duplications et états.
  Toute complexité nouvelle doit être justifiée par un besoin démontré.
- Une seule implémentation par responsabilité : migrer les appelants puis
  supprimer réellement l'ancien code ; pas de couche de compatibilité interne
  permanente. Les compatibilités expérimentales ne sont pas obligatoires.
- Ne pas refactoriser pour rendre différent : chaque changement apporte un
  bénéfice concret (simplicité, fiabilité, performance, lisibilité,
  maintenabilité).
- Ne pas reproduire automatiquement les anciennes architectures, budgets,
  superviseurs et mécanismes expérimentaux.
- Commenter uniquement les comportements non évidents.

## Tests et vérification

- Vérifier le comportement existant avant de le modifier. Un correctif
  commence, si possible, par un test qui reproduit le défaut (simulateur
  `internal/netvue/netvuetest`, faux gestionnaire HA de `tests/ha/harness.py`,
  fuzzing).
- Tester les erreurs, cas limites et comportements concurrents pertinents ;
  vérifier l'intégration lorsque plusieurs composants sont concernés.
- Stratégie et commandes : [docs/testing.md](docs/testing.md). Avant de
  conclure, exécuter au minimum les contrôles CI des zones modifiées : Go
  (`go vet`, `go test`, `go test -race`), HA (`ruff`, `pytest`), workflows
  (`actionlint`).
- Ne pas ignorer un test intermittent parce qu'un rejeu réussit. Un fuzz en
  échec conserve son entrée `testdata/fuzz/…` comme test de régression.
- Un test synthétique ne prouve ni la compatibilité réelle ni la stabilité
  prolongée.

## Autonomie

Sans nouvelle confirmation, l'agent peut lire et modifier le dépôt, développer,
créer ou supprimer des fichiers du projet, installer des outils de
développement, faire des recherches techniques, exécuter les tests locaux et
synthétiques, utiliser des sous-agents et corriger les problèmes identifiés.

- Une demande d'implémentation autorise les modifications locales
  nécessaires : ne pas s'arrêter à un diagnostic.
- Vérifier l'état Git avant de travailler ; préserver les changements non
  commités de l'utilisateur.
- Ne pas multiplier les confirmations pour les choix techniques ordinaires ;
  poursuivre les étapes sûres et autorisées.

## Sécurité et opérations réelles

Protections proportionnées aux risques réels (authentification des caméras,
secrets, réseau, sessions concurrentes, ressources, processus, erreurs
critiques), sans protections redondantes.

Une **autorisation explicite** est nécessaire pour :

- contacter une caméra réelle ou un compte/service cloud Netvue ;
- modifier un firmware ou les paramètres permanents d'une caméra ;
- modifier, redémarrer ou déployer un service de production (stack
  Portainer, Docker, Home Assistant installé) ;
- supprimer ou remplacer des données réelles ;
- publier du code ou des images (un push sur `main` publie les images GHCR).

L'autorisation désigne les caméras, les opérations et les limites ; elle peut
couvrir une tâche ou une phase. Tests réels : durée et tentatives bornées, une
seule session à la fois, aucune reconnexion illimitée, arrêt propre.
Diagnostics passifs du serveur via l'accès SSH configuré : lecture seule.

Ne jamais contourner une restriction d'accès, publier ou journaliser un
secret (clés, mots de passe, jetons), exposer un flux sur Internet sans
autorisation. Masquer identifiants, Device IDs, adresses MAC et clés dans les
rapports. Préserver les données expérimentales tant que leur abandon n'est
pas autorisé.

## Protocole Netvue

Références : `docs/netvue-protocol.md` (protocole, commandes, paquets,
formats audio/vidéo), `docs/netvue-lan-client-spec.md` (spécification d'un
client LAN), `docs/netvue-connections-and-reconnection.md`.

Avant toute modification touchant la découverte, l'authentification, les
connexions TCP/UDP, le protocole, la réception audio ou vidéo, le talkback,
la publication RTP/RTSP/WebRTC, la synchronisation, les sessions ou les
reconnexions : lire les sections pertinentes de ces documents, les tests et
les rapports existants. Distinguer :

1. les comportements confirmés par l'analyse APK ;
2. les comportements confirmés sur une caméra réelle ;
3. les choix propres à l'implémentation Go ;
4. les hypothèses non vérifiées.

Préserver les comportements de protocole vérifiés. Ne jamais remplacer une
information vérifiée par une supposition ni inventer
un champ, une constante ou une structure. Une chaîne trouvée dans un binaire
est un indice, pas une communication observée. Si une découverte vérifiée
contredit la documentation, mettre à jour les documents concernés.

## Reprendre un chantier GitHub

La [feuille de route #32](https://github.com/mtx26/netvue-bridge/issues/32)
oriente vers les chantiers et leurs sous-issues. Lire le corps actuel de la tâche,
son parent et ses dépendances. Les [états vérifiés](docs/roadmap.md) et les
rapports de phase permettent de distinguer les travaux locaux des fonctions livrées.

1. Relever dépôt, branche, révision, `git status -sb`, diff et commits locaux.
   Conserver ce qui est déjà engagé. Vérifier les PR et les tests existants
   avant de commencer un autre lot. Signaler les recouvrements.
2. Choisir une tranche vérifiable. Pour une étude, livrer mesures et décision.
   Pour une modification, décrire les effets attendus et les non-régressions.
   Un choix métier encore ouvert reste explicite. Avancer sur la partie indépendante.
3. Vérifier le dépôt cible avant d’écrire. Les noms ci-dessous décrivent la cible
   de [#22](https://github.com/mtx26/netvue-bridge/issues/22). Ne pas créer de
   copie d’un dépôt manquant. Les tests de données synthétiques peuvent avancer.

| Dépôt cible | Responsabilité | Vérification |
|---|---|---|
| `netvue-bridge` | Pont Go, web local, intégration HA, installation, guides | [Tests et CI](docs/testing.md), contrôles par zone |
| `ha-blueprints` | Automatisations Frigate, exemples, prérequis REST, tests | Import HA, rejeu MQTT et API simulées, sans téléphone réel |
| `advanced-camera-card` | Galerie, filtre et vidéo par revue | Scripts du dépôt de la carte, tests du moteur Frigate et de la pagination |
| `infrastructure` privé | Paramètres du foyer et références aux versions | Restauration isolée, sans secrets dans Git |

### Contrats à préserver

- [#21](https://github.com/mtx26/netvue-bridge/issues/21) et [#24](https://github.com/mtx26/netvue-bridge/issues/24)
  définissent la cible HA `netvue_bridge`. Préserver l’identité des entités et
  tester la reprise à sens unique avant la bascule. Vérifier quel composant gère
  chaque réglage à la révision travaillée. Un seul écrivain par réglage.
- [#15](https://github.com/mtx26/netvue-bridge/issues/15) concerne les noms et
  associations Frigate. [#26](https://github.com/mtx26/netvue-bridge/issues/26)
  définit le JSON par objet et la configuration IA côté Frigate.
- [BP1 #34](https://github.com/mtx26/netvue-bridge/issues/34) gère seul la
  marque cible. Après vérification, il signale le traitement sur
  `{mqtt_prefix}/blueprints/objects/evaluated`. Le contrat et les cas d’erreur
  sont dans l’issue. [BP2 #25](https://github.com/mtx26/netvue-bridge/issues/25)
  traite les revues, les descriptions et, en option, cette confirmation.
  Le signal invite à relire l’état Frigate via l’API de l’instance associée.
- [#33](https://github.com/mtx26/netvue-bridge/issues/33) gère la vidéo par
  revue. Les notifications ne redécoupent aucun média. Lors du transfert des
  alertes, vérifier séparément journal HA, disponibilité des flux et synchronisation.
- Si une preuve contredit une décision, documenter la révision, le cas reproductible
  et ses conséquences dans le suivi avant de modifier le contrat partagé.

Dans la PR, citer la tâche précise, les commandes, les résultats obtenus,
les cas non testés et les limites. Un test local ou une case cochée ne vaut
pas autorisation de publier, de déployer ou de modifier une installation réelle.

## Documentation et roadmap

`docs/roadmap.md` est la référence de l’état vérifié. L’ordre des chantiers et les décisions à venir sont suivis dans [#32](https://github.com/mtx26/netvue-bridge/issues/32).

- La consulter avant une tâche importante ; tenir compte des fonctionnalités
  existantes, prévues et de leurs dépendances.
- La mettre à jour lorsque l'avancement change réellement, avec les nouveaux
  besoins ou problèmes importants.
- Distinguer implémenté, testé hors ligne et validé en conditions réelles ;
  ne jamais déclarer une fonctionnalité terminée sans preuve.
- La garder concise : état réel, pas journal des modifications.

Pour une phase importante, créer ou actualiser un seul
`findings/phaseXX-description.md` : objectif, décisions, modifications,
tests, état final, limites. Documentation concise, fidèle au code, sans
répétition entre fichiers.

## Communication

Répondre en français clair. Distinguer faits vérifiés et hypothèses ; ne
jamais inventer un résultat ni présenter un test non exécuté comme réussi.
Bilans courts orientés résultat, avec un verdict distinct pour le code hors
ligne et pour la validation réelle ou le déploiement.

## graphify

This project has a knowledge graph at graphify-out/ with god nodes, community structure, and cross-file relationships.

When the user types `/graphify`, use the installed graphify skill or instructions before doing anything else.

Rules:
- When graphify-out/graph.json exists, run `graphify query "<question>"` before your first grep, search or source-file read for a codebase question, and put this rule in every subagent prompt that explores code. Read raw files only for lines the graph or an earlier read already located. Use `graphify path "<A>" "<B>"` for relationships and `graphify explain "<concept>"` for focused concepts. When the answer is under a Markdown heading, `graphify section "<heading>"` prints that section's text, so the .md need not be opened. These return a scoped subgraph, usually much smaller than GRAPH_REPORT.md or raw grep output.
- Dirty graphify-out/ files are expected after hooks or incremental updates; dirty graph files are not a reason to skip graphify. Only skip graphify if the task is about stale or incorrect graph output, or the user explicitly says not to use it.
- If graphify-out/wiki/index.md exists, use it for broad navigation instead of raw source browsing.
- Read graphify-out/GRAPH_REPORT.md only for broad architecture review or when query/path/explain do not surface enough context.
- After modifying code, run `graphify update .` to keep the graph current (AST-only, no API cost, about 10 s). The graph is local (graphify-out/ is git-ignored); `.graphifyignore` excludes archived and third-party content.
