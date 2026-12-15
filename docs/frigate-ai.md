# AI descriptions in Frigate (optional)

Frigate can have a generative AI describe each tracked object; BP2 then puts
this description in the notification, and BP1 reads its verdict (see
[Phone alerts](./frigate.md#phone-alerts)). The description
arrives after a few seconds of motion, once per object.

The provider, the model, the described objects, the prompt and the response
format are all set **in Frigate** ([Frigate GenAI
configuration](https://docs.frigate.video/configuration/genai/genai_config/)).
Netvue Bridge does not change them and does not read the descriptions; the
blueprints receive them over MQTT (`frigate/tracked_object_update`, type
`description`). Frigate has no automatic switch from one provider to
another: if the local AI is down, nothing is sent to a remote service (one
provider per role, Frigate 0.18.4 code).

## Three paths

| Path | Images | What to set |
|---|---|---|
| **No generative AI** | Stay on the server | Nothing: `objects.genai` absent or `enabled: false`. Alerts are sent without a description |
| **Local AI** (Ollama, llama.cpp) | Stay on the local network | An AI server with a vision model, for example Ollama, and its address in `genai` |
| **Remote provider** (Gemini, OpenAI, Azure OpenAI) | Leave the local network | An account with the provider, chosen explicitly, and its key as a Docker secret |

## Local AI: Ollama

Ollama on another machine of the network, with a forced JSON response
(`format` receives the schema; example not tried, the model must read the
images and follow a schema):

```yaml
genai:
  local:
    provider: ollama
    base_url: http://192.168.1.30:11434 # example: the Ollama machine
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

## Remote provider: Google Gemini

Path tried on the real cameras:

1. Create a key on [Google AI Studio](https://aistudio.google.com/apikey)
   and enable billing for the project: the free tier limits requests too much
   for Frigate, and Google may use the images there.
2. In Portainer, **Secrets > Add secret**: name `FRIGATE_GEMINI_API_KEY`,
   value the key. Frigate reads only the secrets whose name starts with
   `FRIGATE_`; the key appears neither in the configuration nor in the
   environment.
3. Give this secret to the stack's `frigate` service, then update it:

   ```yaml
   services:
     frigate:
       secrets:
         - FRIGATE_GEMINI_API_KEY
   secrets:
     FRIGATE_GEMINI_API_KEY:
       external: true
   ```

   It is not in `deployment/go-stack.yaml`, which would no longer start
   without this secret: add it back each time the file is taken over again.
4. In Frigate's configuration editor, add the provider:

   ```yaml
   genai:
     gemini:
       provider: gemini
       api_key: "{FRIGATE_GEMINI_API_KEY}"
       # gemini-2.5-flash is refused for new accounts. Measured in Frigate:
       # 4 s per description with flash-lite and "low" thinking (dog and
       # carried objects seen), 40 s with gemini-3.5-flash, no clear gain.
       model: gemini-3.5-flash-lite
       roles: [descriptions]
       runtime_options:
         thinking_config:
           thinking_level: low
         response_mime_type: application/json
         response_json_schema:
           type: object
           properties:
             person: {type: boolean, description: "A real person is visible."}
             delivery: {type: boolean, description: "Delivery person or mail carrier with a package or mail."}
             description: {type: string, description: "The requested sentence, in English."}
           required: [person, delivery, description]
           propertyOrdering: [person, delivery, description]
   ```

## Other providers

OpenAI and Azure OpenAI likewise receive `runtime_options.response_format`
(`type: json_schema`, with `strict: true` and `additionalProperties: false`);
not tried. llama.cpp ignores `runtime_options` for descriptions in
Frigate 0.18.4: JSON is requested only by the prompt there. The JSON response
applies to all the provider's requests for the `descriptions` role, including
review summaries: do not give it the `chat` role as well, and do not enable
`review.genai` on a camera, otherwise those text responses would break.

## JSON response read by the blueprints

Frigate publishes each description on MQTT
(`frigate/tracked_object_update`): `{"type": "description", "id",
"description", "camera"}`, without the object label, which comes from the
event (Frigate 0.18.4 code). The response schema set in Frigate must
therefore produce:

- `description` (text): the sentence shown in the notification;
- one boolean per described object type (`person`, `car`…): the verdict;
- optionally, other priority booleans, such as `delivery`.

The blueprints decide only on real booleans, never from the sentence. What
each one does with each field, and the synthetic responses that check it
(`tests/fixtures/contract-26.json`), are described in
[`mtx26/ha-blueprints`](https://github.com/mtx26/ha-blueprints): guides of
[BP1](https://github.com/mtx26/ha-blueprints/blob/main/docs/bp1.fr.md#réponse-json-attendue)
([#34](https://github.com/mtx26/netvue-bridge/issues/34)), which publishes
the verdict, and of
[BP2](https://github.com/mtx26/ha-blueprints/blob/main/docs/frigate_smart_notifications.fr.md)
([#25](https://github.com/mtx26/netvue-bridge/issues/25)), which reads it.

## Example prompt

Example configuration, with the prompt tuned on the real cameras for people
(Netvue Local 0.21, Gemini). `objects.genai` goes next to the provider.
Frigate replaces `{label}` with the type of the described object: any other
brace in the prompt must be doubled (`{{`), otherwise Frigate refuses the
description.

```yaml
objects:
  genai:
    enabled: true
    objects: [person]
    send_triggers:
      # At the end of tracking: a short pass (fewer than 10 frames in
      # motion) is never described without it. A person who stays is
      # described from 10 frames, then on leaving; this second text replaces
      # the first without ringing.
      tracked_object_end: true
      after_significant_updates: 10
    prompt: |
      An automatic detector reported: {label}, on these images from a home surveillance camera, in chronological order. It is sometimes wrong: reflections, fog, rain, headlights or another object.
      person: true if a real person is visible on at least one image, even blurred or washed out by night infrared lighting; otherwise false, even if a car, a woodpile, a bag or another object fills the image.
      delivery: true only if a delivery person or mail carrier is bringing or leaving a package or mail: carrier uniform, vest or logo, delivery van, package left in front of the door, mail put in the mailbox. Someone from the house carrying a box or loading their car is not a delivery. When in doubt, false.
      description: a short sentence in English (fewer than 120 characters) saying what the reported object is doing. For a person: their main action, what they carry or handle, named precisely if recognizable (logs, bucket, box…), the animal with them, the vehicle they use. Say "a person" or "people", without guessing the gender or describing the clothes. Mention an element of the scene (parked car, greenhouse, shelter) only if they use it, and nothing that is absent. Invent nothing: if an action is not clear, describe what can be seen. If the field of the reported object ({label}) is false, say in a few words what fooled the detector.
```

In the example schemas, `delivery` can be removed or other fields added. For
another described object (`car`…), add its boolean to the schema and its line
to the prompt. Only the prompt for people was tuned on the real cameras,
with Gemini.

## Since Netvue Local 0.21

Netvue Local 0.21 and earlier versions wrote the prompt, the schema and
`objects.genai.objects` into Frigate themselves. These settings stay in its
configuration and keep working; they are now edited in Frigate's editor.

## Explore and text search

In **Explore**, Frigate shows the JSON response, and text search indexes it
as is. Its description editor changes Frigate only: version 0.18.4 does not
publish the edited text on MQTT, and the blueprints do not see it.

To find a passage by its description ("package"), enable Frigate's text
search, computed on the server: add

```yaml
semantic_search:
  enabled: true
  model_size: small
  # true once to index the passages already recorded.
  reindex: true
```

then, after the restart, set `reindex: false` again. Search is done in
**Explore**. The model (jina-clip-v1, downloaded at first start) takes about
1.5 GB of memory.

## HD stream and descriptions

The HD stream does not clearly improve descriptions: Frigate crops the person
from the detection images, and it is motion blur, not resolution, that limits
details. Detecting on the HD stream at 1280×720 does, however, give sharper
notification snapshots and sees smaller objects. Measured: decoding the HD
stream costs 8% of one core per camera against 1% for the substream, and
about 30 MB of `/dev/shm` per camera (256 MB in the stack):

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

A camera set to "SD only" has no HD stream: it stays at 640×360.

## Cost

Each described object costs one request, around a tenth of a cent with
`gemini-3.5-flash-lite`. Without `objects.genai.objects`, Frigate describes
all tracked objects (person, car, dog and cat on a camera added by Netvue
Bridge): one request per car that parks or cat that passes. When Google is
overloaded (error 503), Frigate retries up to three times; if the description
is still missing, BP2 notifies at the end of its wait, without it. The
descriptions also appear in Frigate (**Explore**).

## See also

- [Frigate](./frigate.md)
- [Troubleshooting: alert without the AI sentence](./troubleshooting.md#the-alert-only-shows-person-instead-of-the-ais-sentence)
- [Frigate GenAI configuration](https://docs.frigate.video/configuration/genai/genai_config/)
