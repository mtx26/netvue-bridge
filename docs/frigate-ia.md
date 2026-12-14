# Descriptions par IA dans Frigate (facultatif)

Frigate peut faire décrire chaque objet suivi par une IA générative ; BP2
met alors cette description dans la notification, et BP1 lit son verdict
(voir [Alertes sur les téléphones](./frigate.md#alertes-sur-les-téléphones)). La
description arrive après quelques secondes de mouvement, une fois par objet.

Le fournisseur, le modèle, les objets décrits, le prompt et le format de la
réponse se règlent **dans Frigate** ([configuration GenAI de
Frigate](https://docs.frigate.video/configuration/genai/genai_config/)).
Netvue Bridge ne les modifie pas et ne lit pas les descriptions ; les
blueprints les reçoivent par MQTT (`frigate/tracked_object_update`, type
`description`). Frigate n'a pas de bascule automatique d'un fournisseur à
l'autre : si l'IA locale est en panne, rien ne part vers un service distant
(un seul fournisseur par rôle, code de Frigate 0.18.4).

## Trois parcours

| Parcours | Images | Ce qu'il faut régler |
|---|---|---|
| **Sans IA générative** | Restent sur le serveur | Rien : `objects.genai` absent ou `enabled: false`. Les alertes partent sans description |
| **IA locale** (Ollama, llama.cpp) | Restent sur le réseau local | Un serveur d'IA avec un modèle de vision, par exemple Ollama, et son adresse dans `genai` |
| **Fournisseur distant** (Gemini, OpenAI, Azure OpenAI) | Quittent le réseau local | Un compte chez le fournisseur, choisi explicitement, et sa clé en secret Docker |

## IA locale : Ollama

Ollama sur une autre machine du réseau, avec une réponse JSON imposée
(`format` reçoit le schéma ; exemple non essayé, le modèle doit lire les
images et suivre un schéma) :

```yaml
genai:
  local:
    provider: ollama
    base_url: http://192.168.1.30:11434 # exemple : la machine d'Ollama
    model: qwen2.5vl:7b
    roles: [descriptions]
    runtime_options:
      format:
        type: object
        properties:
          person: {type: boolean}
          delivery: {type: boolean}
          description: {type: string}
        required: [person, delivery, description]
```

## Fournisseur distant : Google Gemini

Parcours essayé sur les caméras réelles :

1. Créer une clé sur [Google AI Studio](https://aistudio.google.com/apikey)
   et activer la facturation du projet : l'offre gratuite limite trop les
   requêtes pour Frigate, et Google peut y utiliser les images.
2. Dans Portainer, **Secrets > Add secret** : nom `FRIGATE_GEMINI_API_KEY`,
   valeur la clé. Frigate lit seul les secrets dont le nom commence par
   `FRIGATE_` ; la clé n'apparaît ni dans la configuration ni dans
   l'environnement.
3. Donner ce secret au service `frigate` de la stack, puis la mettre à jour :

   ```yaml
   services:
     frigate:
       secrets:
         - FRIGATE_GEMINI_API_KEY
   secrets:
     FRIGATE_GEMINI_API_KEY:
       external: true
   ```

   Il n'est pas dans `deployment/go-stack.yaml`, qui ne démarrerait plus sans
   ce secret : le rajouter après chaque reprise du fichier.
4. Dans l'éditeur de configuration de Frigate, ajouter le fournisseur :

   ```yaml
   genai:
     gemini:
       provider: gemini
       api_key: "{FRIGATE_GEMINI_API_KEY}"
       # gemini-2.5-flash est refusé aux nouveaux comptes. Mesuré dans Frigate :
       # 4 s par description avec flash-lite et une réflexion « low » (chien et
       # objets portés vus), 40 s avec gemini-3.5-flash, sans gain net.
       model: gemini-3.5-flash-lite
       roles: [descriptions]
       runtime_options:
         thinking_config:
           thinking_level: low
         response_mime_type: application/json
         response_json_schema:
           type: object
           properties:
             person: {type: boolean, description: "Une vraie personne est visible."}
             delivery: {type: boolean, description: "Livreur ou facteur avec colis ou courrier."}
             description: {type: string, description: "La phrase demandée, en français."}
           required: [person, delivery, description]
           propertyOrdering: [person, delivery, description]
   ```

## Autres fournisseurs

OpenAI et Azure OpenAI reçoivent de même `runtime_options.response_format`
(`type: json_schema`, avec `strict: true` et `additionalProperties: false`) ;
non essayé. llama.cpp ignore `runtime_options` pour les descriptions dans
Frigate 0.18.4 : le JSON n'y est demandé que par le prompt. La réponse JSON
s'applique à toutes les requêtes du fournisseur au rôle `descriptions`, y
compris les résumés de revue : ne pas lui donner aussi le rôle `chat`, ni
activer `review.genai` sur une caméra, sinon ces réponses en texte
casseraient.

## Réponse JSON lue par les blueprints

Frigate publie chaque description sur MQTT
(`frigate/tracked_object_update`) : `{"type": "description", "id",
"description", "camera"}`, sans le label de l'objet, qui vient de
l'événement (code de Frigate 0.18.4). Le schéma de réponse réglé dans Frigate
doit donc produire :

- `description` (texte) : la phrase affichée dans la notification ;
- un booléen par type d'objet décrit (`person`, `car`…) : le verdict ;
- au choix, d'autres booléens de priorité, comme `delivery`.

Les blueprints ne décident qu'avec de vrais booléens, jamais d'après la
phrase. Ce que chacun fait de chaque champ, et les réponses synthétiques qui
le vérifient (`tests/fixtures/contract-26.json`), sont décrits dans
[`mtx26/ha-blueprints`](https://github.com/mtx26/ha-blueprints) : guides de
[BP1](https://github.com/mtx26/ha-blueprints/blob/main/docs/bp1.fr.md#réponse-json-attendue)
([#34](https://github.com/mtx26/netvue-bridge/issues/34)), qui publie le
verdict, et de
[BP2](https://github.com/mtx26/ha-blueprints/blob/main/docs/frigate_smart_notifications.fr.md)
([#25](https://github.com/mtx26/netvue-bridge/issues/25)), qui le lit.

## Prompt d'exemple

Exemple de configuration, avec le prompt réglé sur les caméras réelles pour
les personnes (Netvue Local 0.21, Gemini). `objects.genai` se place à côté du
fournisseur. Frigate remplace `{label}` par le type de l'objet décrit : toute
autre accolade du prompt doit être doublée (`{{`), sinon Frigate refuse la
description.

```yaml
objects:
  genai:
    enabled: true
    objects: [person]
    send_triggers:
      # À la fin du suivi : un passage court (moins de 10 images en
      # mouvement) n'est jamais décrit sans elle. Une personne qui reste est
      # décrite dès 10 images, puis à sa sortie ; ce second texte remplace
      # le premier sans faire sonner.
      tracked_object_end: true
      after_significant_updates: 10
    prompt: |
      Un détecteur automatique a signalé : {label}, sur ces images d'une caméra de surveillance de maison, dans l'ordre chronologique. Il se trompe parfois : reflets, brouillard, pluie, phares ou autre objet.
      person : true si une vraie personne est visible sur au moins une image, même floue ou blanchie par l'éclairage infrarouge de nuit ; sinon false, même si une voiture, un tas de bois, un sac ou un autre objet occupe l'image.
      delivery : true seulement si un livreur ou un facteur apporte ou dépose un colis ou du courrier : tenue, gilet ou logo de transporteur, camionnette de livraison, colis déposé devant la porte, courrier mis dans la boîte aux lettres. Quelqu'un de la maison qui porte un carton ou charge sa voiture n'est pas une livraison. En cas de doute, false.
      description : une phrase courte en français (moins de 120 caractères) qui dit ce que fait l'objet signalé. Pour une personne : son geste principal, ce qu'elle porte ou manipule, nommé précisément s'il est reconnaissable (bûches, seau, carton…), l'animal qui l'accompagne, le véhicule qu'elle utilise. Dis « une personne » ou « des personnes », sans deviner le genre ni décrire les vêtements. Ne mentionne un élément du décor (voiture garée, serre, abri) que si elle s'en sert, et rien de ce qui est absent. N'invente rien : si un geste n'est pas clair, décris ce qui se voit. Si le champ de l'objet signalé ({label}) est false, dis en quelques mots ce qui a trompé le détecteur.
```

Dans le schéma des exemples, `delivery` peut être retiré ou d'autres champs
ajoutés. Pour un autre objet décrit (`car`…), ajouter son booléen au schéma et
sa ligne au prompt. Seul le prompt des personnes a été réglé sur les caméras réelles,
avec Gemini.

## Depuis Netvue Local 0.21

Netvue Local 0.21 et les versions antérieures écrivaient elles-mêmes
le prompt, le schéma et `objects.genai.objects` dans Frigate. Ces réglages
restent dans sa configuration et continuent de fonctionner ; ils se modifient
désormais dans l'éditeur de Frigate.

## Explorer et recherche par texte

Dans **Explorer**, Frigate montre la réponse JSON, et la recherche par texte
l'indexe telle quelle. Son éditeur de description ne change que Frigate : la
version 0.18.4 ne publie pas le texte modifié sur MQTT, et les blueprints ne
le voient pas.

Pour retrouver un passage par sa description (« colis »), activer la
recherche par texte de Frigate, calculée sur le serveur : ajouter

```yaml
semantic_search:
  enabled: true
  model_size: small
  # true une seule fois pour indexer les passages déjà enregistrés.
  reindex: true
```

puis, après le redémarrage, remettre `reindex: false`. La recherche se fait
dans **Explorer**. Le modèle (jina-clip-v1, téléchargé au premier démarrage)
occupe environ 1,5 Go de mémoire.

## Flux HD et descriptions

Le flux HD n'améliore pas nettement les descriptions : Frigate découpe la
personne dans les images de détection, et c'est le flou de mouvement, pas la
définition, qui limite les détails. Détecter sur le flux HD en 1280×720 donne
en revanche des captures de notification plus nettes et voit les objets plus
petits. Mesuré : décoder le flux HD coûte 8 % d'un cœur par caméra contre 1 %
pour le sous-flux, et environ 30 Mo de `/dev/shm` par caméra (256 Mo dans la
stack) :

```yaml
cameras:
  garage:
    ffmpeg:
      inputs:
        - path: rtsp://127.0.0.1:8554/netvue_ab12cd34
          roles: [detect, record]
    detect:
      width: 1280
      height: 720
```

Une caméra réglée en « SD seulement » n'a pas de flux HD : elle reste en
640×360.

## Coût

Chaque objet décrit coûte une requête, de l'ordre d'un dixième de centime
avec `gemini-3.5-flash-lite`. Sans `objects.genai.objects`, Frigate décrit
tous les objets suivis (personne, voiture, chien et chat sur une caméra ajoutée
par Netvue Bridge) : une requête par voiture qui se gare ou chat qui passe.
Quand Google est surchargé (erreur 503), Frigate
réessaie jusqu'à trois fois ; si la description manque malgré tout, BP2
notifie à la fin de son attente, sans elle. Les descriptions apparaissent aussi
dans Frigate (**Explorer**).

## Voir aussi

- [Frigate](./frigate.md)
- [Dépannage : alerte sans la phrase de l'IA](./depannage.md#lalerte-affiche-seulement--person--au-lieu-de-la-phrase-de-lia)
- [Configuration GenAI de Frigate](https://docs.frigate.video/configuration/genai/genai_config/)
