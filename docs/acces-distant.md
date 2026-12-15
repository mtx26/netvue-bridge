# Accès distant

Le direct et le micro passent par le WebRTC de Home Assistant (go2rtc) ou de
Frigate. Pour les rendre joignables hors du domicile (4G/5G), régler un
relais **dans Home Assistant**, une fois pour toutes les caméras, Frigate
compris :

- l'intégration communautaire
  [Cloudflare TURN](https://github.com/luiscast84/ha-cloudflare-turn) (sans
  port ouvert ni VPN) ;
- ou `web_rtc: ice_servers` dans `configuration.yaml`
  ([documentation](https://www.home-assistant.io/integrations/web_rtc/)) ;
- ou Home Assistant Cloud (Nabu Casa).

Netvue Bridge n'a plus de réglage TURN depuis la 0.24.0
([#53](https://github.com/mtx26/netvue-bridge/issues/53)). À la mise à jour,
l'intégration a retiré seule la clé TURN enregistrée ; la clé reste à
supprimer dans le tableau de bord Cloudflare si elle ne sert plus.

## Direct de Frigate : candidat `stun:8555`

La configuration de départ de Frigate (stack) annonce le candidat
`stun:8555` (`go2rtc: webrtc: candidates: [stun:8555]`) : son adresse
publique, trouvée par STUN, sur son port WebRTC.

- Il n'ouvre aucun port. Il sert seulement si la box redirige le port 8555
  vers la machine de Frigate, ou garde ce port en traduisant l'adresse ;
  sinon le direct passe par le relais réglé dans HA.
- Mesuré en 4G : direct démarré en environ 0,5 s, par ce chemin direct.
- Une configuration Frigate déjà écrite ne change pas : ajouter le candidat
  dans son éditeur.

Le RTSP et l'API du pont restent sur le LAN : ne jamais les exposer sur
Internet ([Réseau et sécurité](./reseau-et-securite.md)).

## Niveau de preuve

| Chemin | Preuve |
|---|---|
| Direct et micro de Frigate en 4G, chemin direct (`stun:8555`) | Réel, 14/12/2026 ; relais jamais utilisé |
| Lecteur de HA hors du domicile par le relais de HA (Cloudflare TURN, `ice_servers`, Nabu Casa) | Non testé en réel depuis le retrait du TURN du pont |
| Ancien TURN du pont (retiré en 0.24.0) | Réel en 4G le 09/12/2026, vidéo et micro |

Détail par logiciel : [Compatibilité](./compatibility.md#home-assistant).
