# Accès distant

Netvue Bridge n'a plus de réglage TURN (retiré en 0.24.0). Le direct et le
micro passent par le WebRTC de Home Assistant (go2rtc), ou de Frigate : le
relais qui les rend joignables hors du domicile (4G/5G) se règle dans Home
Assistant, une fois pour toutes les caméras, Frigate compris :

- l'intégration communautaire
  [Cloudflare TURN](https://github.com/luiscast84/ha-cloudflare-turn) (sans
  port ouvert ni VPN) ;
- ou `web_rtc: ice_servers` dans `configuration.yaml`
  ([documentation](https://www.home-assistant.io/integrations/web_rtc/)) ;
- ou Home Assistant Cloud (Nabu Casa).

À la mise à jour vers la 0.24.0, l'intégration retire seule la clé TURN
enregistrée ; la clé reste à supprimer dans le tableau de bord Cloudflare si
elle ne sert plus.

Le RTSP et l'API du pont restent sur le LAN : ne jamais les exposer sur
Internet.
