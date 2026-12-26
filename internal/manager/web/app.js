"use strict";
const texts = {
  fr: {
    setupTitle: "Bienvenue", setupHelp: "Protégez la page de votre pont en deux étapes.",
    setupStep1: "Choisissez votre mot de passe", setupStep2: "Prouvez que ce pont est à vous",
    pagePassword: "Mot de passe de la page", confirmPassword: "Le même, une seconde fois",
    passwordHint: "8 caractères ou plus. C'est lui que vous taperez à chaque connexion.",
    apiToken: "Jeton d'API du pont",
    apiTokenHelp: "La clé que Home Assistant utilise pour parler au pont. Elle n'est demandée qu'ici, une seule fois.",
    whereToken: "Où trouver le jeton ?",
    whereTokenHelp: "Docker ou Portainer : le contenu du fichier NETVUE_API_TOKEN_FILE (secret netvue_api_token). App Home Assistant OS : l'option « api_token » de l'app.",
    createAccount: "Créer mon compte",
    loginTitle: "Connexion", loginHelp: "Tapez le mot de passe choisi à la création de la page.", login: "Se connecter",
    forgotten: "Mot de passe oublié ?",
    forgotNetvueHelp: "Netvue vous envoie un e-mail avec un lien vers sa page, où vous choisissez un nouveau mot de passe. Tapez-le ensuite ici. L'ancien reste valable tant que vous ne l'avez pas changé.",
    sendResetEmail: "Envoyer l'e-mail",
    resetEmailSent: "Netvue a envoyé l'e-mail. Ouvrez-le, choisissez un nouveau mot de passe, puis tapez-le ici. S'il n'arrive pas, regardez dans les indésirables.",
    noNetvueAccount: "Aucun compte Netvue n'a cette adresse e-mail.",
    forgottenHelp: "Supprimez le fichier admin.json à côté de cameras.json (volume du pont), puis redémarrez le pont : la page propose de recréer le compte, avec le jeton. Les caméras sont conservées.",
    wrongPassword: "Mot de passe incorrect. C'est celui de la page web, pas le jeton d'API.",
    wrongToken: "Jeton d'API incorrect.", mismatch: "Les deux mots de passe diffèrent.",
    account: "Compte", changePasswordHelp: "Changer le mot de passe déconnecte les autres navigateurs.",
    currentPassword: "Mot de passe actuel", newPassword: "Nouveau mot de passe", changePassword: "Changer le mot de passe",
    passwordChanged: "Mot de passe changé.", logout: "Se déconnecter",
    cameras: "Caméras", openAdd: "+ Ajouter une caméra",
    summary: (n, ok) => n + (n > 1 ? " caméras · " : " caméra · ") + ok + " en ligne",
    emptyTitle: "Aucune caméra pour l'instant",
    emptyHelp: "Le pont trouve les caméras Netvue de votre réseau. Allumez-les, puis ajoutez-les ici.",
    addTitle: "Ajouter une caméra", editTitle: "Modifier la caméra", add: "Ajouter", save: "Enregistrer", cancel: "Annuler", close: "Fermer",
    searching: "Recherche des caméras sur votre réseau…", foundSome: "Caméras trouvées : choisissez-en une.",
    foundNone: "Aucune caméra trouvée. Saisissez son adresse ci-dessous.", searchAgain: "Chercher à nouveau",
    searchFailed: "Le pont n'a pas pu chercher sur votre réseau. Saisissez l'adresse de la caméra ci-dessous.",
    localSection: "Réseau local", onlineSection: "En ligne (compte Netvue)",
    onlineHelp: "Quand la caméra ne répond pas sur le réseau local, le pont la lit par le nuage Netvue, dans une seule qualité.",
    relayQuality: "Qualité par le nuage", relayHdHelp: "1080p, environ 1,6\u00a0Mbit/s par les serveurs Netvue", relaySdHelp: "360p, léger",
    viaCloud: "par le nuage Netvue",
    isNew: "nouvelle", alreadyAdded: name => "déjà ajoutée : " + name,
    host: "Adresse IPv4 de la caméra", displayName: "Nom affiché", displayNameHelp: "Facultatif, repris dans Home Assistant.",
    quality: "Qualité", hdHelp: "1080p, plus un flux léger pour la détection", sdOnly: "SD seulement", sdHelp: "360p, pour un Wi-Fi faible",
    advanced: "Options avancées", streamName: "Nom du flux",
    streamHelp: "Fin de l'adresse RTSP, rempli pour vous. Il ne change plus une fois la caméra ajoutée.",
    conflict: "Cette caméra ou ce nom de flux existe déjà.", failed: "La requête a échoué",
    badHost: "Adresse refusée. Tapez l'adresse IPv4 de la caméra sur votre réseau, pas celle du pont.",
    badStream: "Nom de flux refusé : il ne peut pas finir par « _sd », réservé au flux léger.",
    trouble: { connection: "La caméra ne répond pas. Vérifiez qu'elle est allumée et que son adresse n'a pas changé.",
      refused: "La caméra refuse la connexion du pont.", video: "La caméra n'envoie pas d'image.",
      other: "Le pont ne peut pas lire la caméra." },
    stateLine: (height, fps, kbps) => [height && height + "p", fps && fps.toFixed(1) + " i/s", kbps && Math.round(kbps) + " kbit/s"].filter(Boolean).join(" · "),
    status: { ok: "En direct", warn: "Reconnexion…", slow: "Image figée", bad: "Indisponible", stopped: "Arrêtée", asleep: "En veille" },
    offlineFor: d => "Hors ligne depuis " + d, unreachable: "Caméra injoignable",
    subLost: "Flux léger SD indisponible : la HD reste disponible.",
    watch: name => "Voir " + name + " en direct", actions: name => "Actions : " + name,
    restart: "Relancer", edit: "Modifier", urls: "Adresses RTSP", remove: "Supprimer",
    confirmRemoveTitle: "Supprimer la caméra ?", confirmRemove: name => "« " + name + " » sera retirée du pont, et de Home Assistant à sa prochaine mise à jour. Un enregistreur comme Frigate la garde : retirez-la aussi là-bas.",
    urlsHelp: "Pour un lecteur RTSP (VLC, Frigate, enregistreur). Le flux _sd est la version légère.",
    rtspHelp: "Ces adresses contiennent l'identifiant des lecteurs : gardez-les privées.", copy: "Copier", copied: "Copié",
    fullscreen: "Plein écran", liveLost: "Flux interrompu, nouvelle tentative…",
    liveOpening: "Connexion à la caméra…", liveFull: "Trop de vues en direct ouvertes sur ce pont : fermez-en une. Nouvelle tentative…",
    addToHA: "Ajouter à Home Assistant", docs: "Documentation", showPassword: "Afficher le mot de passe",
    cloudAccounts: "Comptes Netvue",
    cloudHelp: "Le pont lit et règle les caméras de chaque compte. Une caméra présente dans plusieurs comptes passe par celui qui a le plus de droits : propriétaire avant partage.",
    cloudLoginHelp: "Un compte de l'application Netvue, pour les réglages, le firmware et le signal Wi-Fi des caméras. Le propriétaire d'une caméra change tous ses réglages, un compte avec qui elle est partagée moins. Les flux n'en dépendent pas.",
    noAccounts: "Aucun compte : ajoutez celui de l'application Netvue.",
    accountStates: { connected: "Connecté", authentication_failed: "Mot de passe refusé", unreachable: "Netvue injoignable" },
    ownerOf: names => "Propriétaire de " + names, sharedWith: (names, count) => names + (count > 1 ? ", partagées" : ", partagée") + " avec ce compte",
    noCamera: "Aucune caméra du pont",
    addAccount: "Ajouter un compte", fixPassword: "Corriger", fixPasswordTitle: "Corriger le mot de passe", removeAccount: "Retirer",
    cloudEmail: "E-mail du compte Netvue", cloudPassword: "Mot de passe Netvue",
    loginRefused: "Netvue refuse cet e-mail et ce mot de passe.",
    cloudUnreachable: "Le pont n'atteint pas le cloud Netvue : vérifiez son accès à Internet.",
    removeAccountTitle: "Retirer le compte Netvue ?",
    removeAccountText: email => "Le pont oublie " + email + " ; un autre compte reprend ses caméras s'il les voit. Les flux continuent.",
    addAccountTitle: "Ajouter un compte Netvue", haveAccount: "J'ai déjà un compte", signupTab: "Créer un compte",
    netvuePasswordRule: "8 caractères au moins, avec une majuscule, une minuscule et un chiffre.",
    netvueTerms: "Créer le compte vaut acceptation des conditions d'utilisation de Netvue.", signupSubmit: "Créer le compte",
    signupErrors: { password_rule: "Le mot de passe ne suit pas la règle de Netvue : 8 caractères au moins, avec une majuscule, une minuscule et un chiffre.",
      netvue_account_exists: "Cette adresse e-mail a déjà un compte Netvue : ajoutez-le avec l'onglet « J'ai déjà un compte ».",
      netvue_signup_refused: "Netvue a refusé de créer ce compte. Vérifiez l'adresse e-mail, ou créez le compte dans l'app Netvue, puis ajoutez-le avec l'onglet « J'ai déjà un compte »." },
    sharing: "Partage",
    sharingHelp: "Ces comptes Netvue voient sa vidéo et ses notifications dans l'app Netvue. En pause, la caméra quitte leur liste dans l'app, jusqu'à la reprise.",
    noShares: "Partagée avec aucun compte.", shareStates: { true: "Actif", false: "En pause" },
    pauseShare: "Mettre en pause", resumeShare: "Reprendre", stopShare: "Arrêter",
    shareWith: "Partager avec", shareUser: "E-mail ou nom d'utilisateur Netvue", share: "Partager",
    shareHint: "Le compte doit déjà exister ; il n'a rien à accepter.",
    stopShareTitle: user => "Arrêter le partage avec " + user + " ?",
    stopShareText: camera => "Ce compte ne verra plus " + camera + ". Vous pourrez la partager à nouveau.", stopShareOk: "Arrêter le partage",
    leaveShare: "Quitter le partage", leaveShareTitle: camera => "Quitter le partage de " + camera + " ?",
    leaveShareText: camera => camera + " quitte le compte Netvue qui la sert : sauf si un autre compte du pont l'a aussi, ses réglages Netvue disparaissent de cette page et de Home Assistant. Ses flux continuent. Pour la revoir dans ce compte, son propriétaire doit la partager à nouveau.",
    shareErrors: { netvue_no_such_user: "Aucun compte Netvue ne porte ce nom.", own_account: "Ce compte est celui du propriétaire de la caméra.",
      already_shared: "La caméra est déjà partagée avec ce compte.", owner_only: "Seul le propriétaire de la caméra peut la partager.",
      not_shared: "La caméra n'est pas partagée avec le compte qui la sert.", unknown_share: "Ce partage n'existe plus.",
      user_required: "Tapez l'e-mail ou le nom d'utilisateur Netvue du compte.",
      camera_not_served: "Aucun compte Netvue du pont n'a cette caméra : ajoutez ou reconnectez le compte qui la possède, ou un compte avec qui elle est partagée." },
    owner: "Propriétaire", shared: "Partagée", wifi: dbm => "Wi-Fi " + String(dbm).replace("-", "−") + " dBm",
    firmwareCurrent: "Firmware à jour", firmwareUpdate: "Mise à jour du firmware disponible",
    duration: s => s < 90 ? Math.round(s) + " s" : s < 5400 ? Math.round(s / 60) + " min" : Math.round(s / 3600) + " h",
    settings: "Réglages Netvue",
    settingsHelp: "Changés par le compte Netvue qui sert la caméra, un à la fois. Une valeur que la caméra n'a pas encore appliquée est signalée.",
    readOnly: "Affiché seulement : le pont ne le change pas encore.", saving: "Envoi…",
    notApplied: "Envoyé, mais la caméra ne l'affiche pas encore (en veille ou hors ligne ?).",
    valueRefused: "La caméra n'accepte pas cette valeur.",
    categoryNeeded: "Cochez d'abord au moins une catégorie : sans « Tout mouvement », l'app Netvue ne notifie que les catégories cochées. Pour ne plus rien recevoir, coupez plutôt « Mouvements ».",
    accountRefused: "Netvue refuse le mot de passe du compte : corrigez-le dans « Comptes Netvue ».",
    ownerOnly: "Seul le propriétaire de la caméra peut changer ce réglage.", netvueRefused: "Le cloud Netvue refuse ce changement.",
    settingGone: "Ce réglage n'est plus proposé pour cette caméra.",
    asleepText: "En veille : la caméra ne filme pas.", wake: "Réveiller",
    firmwareInstalling: "Firmware en cours d'installation",
    commandNames: { install_firmware: "Installer le firmware", reboot: "Redémarrer la caméra", format_sd: "Formater la carte SD",
      scan_wifi: "Rechercher à nouveau", change_wifi: "Changer de réseau Wi-Fi" },
    commandConfirm: {
      install_firmware: ["Installer le firmware ?", "La caméra télécharge le nouveau firmware, l'installe puis redémarre : elle est coupée plusieurs minutes. Ne la débranchez pas pendant l'installation.", "Installer"],
      reboot: ["Redémarrer la caméra ?", "Sa vidéo est coupée environ une minute.", "Redémarrer"],
      format_sd: ["Formater la carte SD ?", "Tout le contenu de la carte SD de la caméra est effacé définitivement.", "Formater"] },
    commandGone: "Cette commande n'est plus proposée pour cette caméra.",
    wifiHelp: "Les réseaux que la caméra capte, le meilleur signal d'abord.", wifiSearching: "Recherche des réseaux…",
    wifiNone: "La caméra ne capte aucun réseau.", wifiSecured: "Protégé", wifiOpen: "Ouvert",
    wifiPassword: "Mot de passe du réseau", wifiShort: "Le mot de passe d'un réseau protégé a au moins 6 caractères.",
    wifiJoin: "Rejoindre ce réseau", wifiTitle: "Changer de réseau Wi-Fi ?",
    wifiWarn: ssid => "La caméra quitte son réseau actuel pour « " + ssid + " ». Avec un mauvais mot de passe, elle reste hors ligne jusqu'à sa nouvelle configuration dans l'application Netvue, et rien ne confirme qu'elle a rejoint le réseau.",
    codecTitle: "Passer en H.265 ?", codecOk: "Passer en H.265",
    codecWarn: "Le pont ne lit que le H.264 : en H.265, la vidéo du pont, de Home Assistant et de Frigate s'arrête jusqu'au retour en H.264.",
    addPeriod: "+ Ajouter une période", allDay: "Sans période : toute la journée, tous les jours.",
    noSchedule: "Aucun planning.", apply: "Appliquer", slotIncomplete: "Chaque période a au moins un jour, un début et une fin.",
    groups: { camera: "Caméra", image: "Image", detection: "Détection Netvue", light: "Projecteur", chime: "Carillon",
      notifications: "Notifications de l'app Netvue", other: "Autres", device: "Maintenance" },
    settingNames: { name: "Nom Netvue", time_zone: "Fuseau horaire", sleep: "Mode veille", sleep_schedule: "Planning de veille",
      speaker_volume: "Volume du haut-parleur", startup_tone: "Son au démarrage", status_light: "Voyant d'état", siren: "Sirène",
      netvue_x: "Netvue X", flip: "Retourner l'image", distortion_correction: "Correction de la distorsion",
      night_vision: "Vision nocturne", codec: "Codec vidéo", motion_detection: "Détection de mouvement",
      motion_sensitivity: "Sensibilité", human_detection: "Détection humaine", motion_zones: "Zones de détection",
      motion_schedule: "Planning de détection", sound_detection: "Détection de son", sound_sensitivity: "Sensibilité au son",
      floodlight: "Projecteur", floodlight_brightness: "Luminosité", floodlight_trigger: "Allumage sur mouvement",
      floodlight_manual_duration: "Durée allumé à la main", floodlight_motion_duration: "Durée sur mouvement",
      floodlight_schedule: "Planning du projecteur", chime_type: "Type de carillon", chime_duration: "Durée du carillon",
      motion_notifications: "Mouvements", doorbell_notifications: "Sonnette", alert_all_motion: "Tout mouvement",
      alert_other_motion: "Autres mouvements", alert_person: "Personnes", alert_pet: "Animaux domestiques", alert_animal: "Animaux",
      alert_vehicle: "Véhicules", alert_package: "Colis", alert_bird: "Oiseaux", alert_pause: "Pause entre notifications" },
    optionNames: { night_vision: { auto: "Automatique", always: "Toujours active", never: "Désactivée" },
      codec: { h264: "H.264", h265: "H.265 (coupe la vidéo du pont)" },
      floodlight_trigger: { off: "Désactivé", day_and_night: "Jour et nuit", night: "La nuit" },
      chime_type: { digital: "Numérique", mechanical: "Mécanique", none: "Aucun" } },
    days: { mon: "Lun", tue: "Mar", wed: "Mer", thu: "Jeu", fri: "Ven", sat: "Sam", sun: "Dim" },
    seconds: s => s === 0 ? "Aucune pause" : s < 60 ? s + " s" : s < 3600 ? s / 60 + " min" : s / 3600 + " h",
    installedTab: "Déjà installée", newTab: "Nouvelle caméra", addHow: "Comment l'ajouter ?",
    setupLost: "Une autre recherche a remplacé celle-ci : cherchez la caméra à nouveau.",
    stepOf: (n, total, step) => "Étape " + n + " sur " + total + " : " + step,
    stepNames: { label: "étiquette", network: "réseau", code: "code Wi-Fi", add: "ajout" },
    labelLead: "Pour une caméra neuve ou réinitialisée. Photographiez l'étiquette de la caméra : le pont lit son QR code. Ou tapez le numéro de série imprimé dessus.",
    takePhoto: "Photographier l'étiquette", serial: "Numéro de série",
    serialHelp: "Inutile avec une photo. 16 chiffres sur une Vigil ; les espaces ne comptent pas.",
    next: "Suivant", back: "Retour", newName: "Nom", link: "Connexion", linkWifiHelp: "Avec le code à lui montrer",
    linkWired: "Câble Ethernet", linkWiredHelp: "Branchée sur le réseau du pont", wifiSsid: "Réseau Wi-Fi",
    ssidFromCameras: "Le réseau de vos autres caméras.", ssidHelp: "Le Wi-Fi que la caméra rejoindra.",
    wifiPasswordHelp: "Il passe seulement dans le code : le pont ne l'enregistre pas.",
    boundTo: email => "Elle sera rattachée au compte Netvue " + email + ".",
    netvueAccount: "Compte Netvue", accountDefault: "Le compte qui reçoit la caméra ; par défaut, le premier ajouté.",
    showCode: "Afficher le code", findCamera: "Chercher la caméra",
    codeStep1: "Appuyez sur le bouton Wi-Fi de la caméra : son voyant clignote en vert.",
    codeStep2: "Montrez-lui ce code, face à l'objectif.", codeStep3: "Attendez qu'elle dise « ding-dong ».",
    qrAlt: "Code Wi-Fi à montrer à la caméra", dingDong: "Elle a dit « ding-dong »",
    setupSearching: "Le pont attend la caméra sur le réseau. Cela prend jusqu'à 2 minutes.",
    setupBinding: "Caméra trouvée : le pont la rattache au compte Netvue.",
    noneFound: "La caméra n'a pas répondu en 2 minutes. Vérifiez le réseau et son mot de passe, puis montrez-lui le code à nouveau (appuyez d'abord sur son bouton Wi-Fi si elle n'a pas dit « ding-dong »). Si le numéro de série est faux, revenez à l'étiquette.",
    noneFoundWired: "La caméra n'a pas répondu en 2 minutes. Vérifiez qu'elle est branchée sur le réseau du pont et que son numéro de série est le bon, puis réessayez.",
    labelNeeded: "Photographiez l'étiquette ou tapez son numéro de série.",
    serialInvalid: "Le numéro de série n'a que des lettres et des chiffres (16 chiffres sur une Vigil).",
    nameNeeded: "Donnez un nom à la caméra.",
    wifiInvalid: "Le nom du réseau a de 1 à 32 octets et le mot de passe 63 au plus (une lettre accentuée en compte 2), sans retour à la ligne. Comme l'app Netvue, le pont refuse les espaces dans le mot de passe.",
    setupNeedsAccount: "Le pont rattache la nouvelle caméra à un compte Netvue : ajoutez-lui d'abord un compte qui se connecte, dans « Comptes Netvue ».",
    setupErrors: { label_unreadable: "Aucun QR code lisible sur cette photo. Reprenez-la de plus près et plus nette, ou tapez le numéro de série.",
      not_a_label: "Ce QR code ne vient pas d'une étiquette de caméra Netvue (16 chiffres).",
      unsupported_image: "Le pont lit les photos JPEG et PNG, pas celle-ci (HEIC ou WebP ?). Réglez l'appareil photo en JPEG, ou envoyez une capture d'écran de la photo.",
      photo_too_large: "Photo trop grande pour le pont. Prenez-la dans la résolution habituelle de l'appareil photo (12 mégapixels), ou envoyez-en une capture d'écran.",
      owned_elsewhere: "Cette caméra est sur un autre compte Netvue : son propriétaire doit d'abord la retirer dans l'app Netvue.",
      binding_refused: "Netvue a refusé de rattacher la caméra au compte du pont. Réinitialisez-la (bouton Reset), puis recommencez.",
      "invalid camera name": "Nom refusé : 64 caractères au plus.",
      "invalid time zone": "Le pont ne connaît pas le fuseau horaire de ce navigateur.",
      "discovery already in progress": "Le pont cherche déjà des caméras (depuis un autre onglet ?) : réessayez dans un moment." },
  },
  en: {
    setupTitle: "Welcome", setupHelp: "Protect your bridge's page in two steps.",
    setupStep1: "Choose your password", setupStep2: "Prove that this bridge is yours",
    pagePassword: "Page password", confirmPassword: "The same, once more",
    passwordHint: "8 characters or more. You will type it at each login.",
    apiToken: "Bridge API token",
    apiTokenHelp: "The key Home Assistant uses to talk to the bridge. It is asked here only, once.",
    whereToken: "Where is the token?",
    whereTokenHelp: "Docker or Portainer: the content of the NETVUE_API_TOKEN_FILE file (secret netvue_api_token). Home Assistant OS app: the app's “api_token” option.",
    createAccount: "Create my account",
    loginTitle: "Log in", loginHelp: "Type the password chosen when the page was set up.", login: "Log in",
    forgotten: "Forgot the password?",
    forgotNetvueHelp: "Netvue sends you an e-mail with a link to its page, where you choose a new password. Then type it here. The old one stays valid until you change it.",
    sendResetEmail: "Send the e-mail",
    resetEmailSent: "Netvue sent the e-mail. Open it, choose a new password, then type it here. If it does not arrive, look in the spam folder.",
    noNetvueAccount: "No Netvue account has this e-mail address.",
    forgottenHelp: "Delete the admin.json file next to cameras.json (the bridge's volume), then restart the bridge: the page offers to create the account again, with the token. The cameras are kept.",
    wrongPassword: "Wrong password. It is the web page's password, not the API token.",
    wrongToken: "Wrong API token.", mismatch: "The two passwords differ.",
    account: "Account", changePasswordHelp: "Changing the password logs out the other browsers.",
    currentPassword: "Current password", newPassword: "New password", changePassword: "Change the password",
    passwordChanged: "Password changed.", logout: "Log out",
    cameras: "Cameras", openAdd: "+ Add a camera",
    summary: (n, ok) => n + (n > 1 ? " cameras · " : " camera · ") + ok + " online",
    emptyTitle: "No camera yet",
    emptyHelp: "The bridge finds the Netvue cameras of your network. Turn them on, then add them here.",
    addTitle: "Add a camera", editTitle: "Edit the camera", add: "Add", save: "Save", cancel: "Cancel", close: "Close",
    searching: "Looking for cameras on your network…", foundSome: "Cameras found: pick one.",
    foundNone: "No camera found. Type its address below.", searchAgain: "Search again",
    searchFailed: "The bridge could not search your network. Type the camera's address below.",
    localSection: "Local network", onlineSection: "Online (Netvue account)",
    onlineHelp: "When the camera does not answer on the local network, the bridge reads it through the Netvue cloud, in one quality.",
    relayQuality: "Quality through the cloud", relayHdHelp: "1080p, about 1.6\u00a0Mbit/s through Netvue's servers", relaySdHelp: "360p, light",
    viaCloud: "through the Netvue cloud",
    isNew: "new", alreadyAdded: name => "already added: " + name,
    host: "Camera IPv4 address", displayName: "Display name", displayNameHelp: "Optional, used in Home Assistant.",
    quality: "Quality", hdHelp: "1080p, plus a light stream for detection", sdOnly: "SD only", sdHelp: "360p, for weak Wi-Fi",
    advanced: "Advanced options", streamName: "Stream name",
    streamHelp: "End of the RTSP address, filled in for you. It no longer changes once the camera is added.",
    conflict: "This camera or stream name already exists.", failed: "The request failed",
    badHost: "Address refused. Type the camera's IPv4 address on your network, not the bridge's.",
    badStream: "Stream name refused: it cannot end with “_sd”, kept for the light stream.",
    trouble: { connection: "The camera does not answer. Check that it is on and that its address has not changed.",
      refused: "The camera refuses the bridge's connection.", video: "The camera sends no image.",
      other: "The bridge cannot read the camera." },
    stateLine: (height, fps, kbps) => [height && height + "p", fps && fps.toFixed(1) + " fps", kbps && Math.round(kbps) + " kbit/s"].filter(Boolean).join(" · "),
    status: { ok: "Live", warn: "Reconnecting…", slow: "Frozen image", bad: "Unavailable", stopped: "Stopped", asleep: "Asleep" },
    offlineFor: d => "Offline for " + d, unreachable: "Camera unreachable",
    subLost: "SD light stream unavailable: HD still works.",
    watch: name => "Watch " + name + " live", actions: name => "Actions: " + name,
    restart: "Restart", edit: "Edit", urls: "RTSP addresses", remove: "Remove",
    confirmRemoveTitle: "Remove the camera?", confirmRemove: name => "“" + name + "” will leave the bridge, and Home Assistant at its next update. A recorder such as Frigate keeps it: remove it there too.",
    urlsHelp: "For an RTSP player (VLC, Frigate, recorder). The _sd stream is the light version.",
    rtspHelp: "These addresses hold the players' login: keep them private.", copy: "Copy", copied: "Copied",
    fullscreen: "Full screen", liveLost: "Stream lost, retrying…",
    liveOpening: "Connecting to the camera…", liveFull: "Too many live views open on this bridge: close one. Retrying…",
    addToHA: "Add to Home Assistant", docs: "Documentation", showPassword: "Show the password",
    cloudAccounts: "Netvue accounts",
    cloudHelp: "The bridge reads and sets the cameras of each account. A camera in several accounts goes through the one with the most rights: owner before share.",
    cloudLoginHelp: "A Netvue app account, for the cameras' settings, firmware and Wi-Fi signal. A camera's owner changes all its settings, an account it is shared with fewer. The streams do not depend on it.",
    noAccounts: "No account: add the Netvue app's one.",
    accountStates: { connected: "Connected", authentication_failed: "Password refused", unreachable: "Netvue unreachable" },
    ownerOf: names => "Owner of " + names, sharedWith: names => names + ", shared with this account",
    noCamera: "No camera of the bridge",
    addAccount: "Add an account", fixPassword: "Fix", fixPasswordTitle: "Fix the password", removeAccount: "Remove",
    cloudEmail: "Netvue account e-mail", cloudPassword: "Netvue password",
    loginRefused: "Netvue refuses this e-mail and password.",
    cloudUnreachable: "The bridge cannot reach the Netvue cloud: check its Internet access.",
    removeAccountTitle: "Remove the Netvue account?",
    removeAccountText: email => "The bridge forgets " + email + "; another account takes over its cameras if it sees them. The streams keep working.",
    addAccountTitle: "Add a Netvue account", haveAccount: "I already have an account", signupTab: "Create an account",
    netvuePasswordRule: "8 characters or more, with an upper case letter, a lower case letter and a digit.",
    netvueTerms: "Creating the account means accepting Netvue's terms of use.", signupSubmit: "Create the account",
    signupErrors: { password_rule: "The password does not follow Netvue's rule: 8 characters or more, with an upper case letter, a lower case letter and a digit.",
      netvue_account_exists: "This e-mail address already has a Netvue account: add it with the “I already have an account” tab.",
      netvue_signup_refused: "Netvue refused to create this account. Check the e-mail address, or create the account in the Netvue app, then add it with the “I already have an account” tab." },
    sharing: "Sharing",
    sharingHelp: "These Netvue accounts see its video and its notifications in the Netvue app. Paused, the camera leaves their list in the app until the share resumes.",
    noShares: "Shared with no account.", shareStates: { true: "Active", false: "Paused" },
    pauseShare: "Pause", resumeShare: "Resume", stopShare: "Stop",
    shareWith: "Share with", shareUser: "Netvue e-mail or user name", share: "Share",
    shareHint: "The account must already exist; it has nothing to accept.",
    stopShareTitle: user => "Stop sharing with " + user + "?",
    stopShareText: camera => "This account will no longer see " + camera + ". You can share it again.", stopShareOk: "Stop sharing",
    leaveShare: "Leave the share", leaveShareTitle: camera => "Leave the share of " + camera + "?",
    leaveShareText: camera => camera + " leaves the Netvue account that serves it: unless another account of the bridge has it too, its Netvue settings disappear from this page and from Home Assistant. Its streams keep working. To see it in this account again, its owner must share it again.",
    shareErrors: { netvue_no_such_user: "No Netvue account has this name.", own_account: "This account is the camera's owner.",
      already_shared: "The camera is already shared with this account.", owner_only: "Only the camera's owner can share it.",
      not_shared: "The camera is not shared with the account that serves it.", unknown_share: "This share no longer exists.",
      user_required: "Type the Netvue e-mail or user name of the account.",
      camera_not_served: "No Netvue account of the bridge has this camera: add or reconnect the account that owns it, or one it is shared with." },
    owner: "Owner", shared: "Shared", wifi: dbm => "Wi-Fi " + String(dbm).replace("-", "−") + " dBm",
    firmwareCurrent: "Firmware up to date", firmwareUpdate: "Firmware update available",
    duration: s => s < 90 ? Math.round(s) + " s" : s < 5400 ? Math.round(s / 60) + " min" : Math.round(s / 3600) + " h",
    settings: "Netvue settings",
    settingsHelp: "Changed through the Netvue account that serves the camera, one at a time. A value the camera has not applied yet is pointed out.",
    readOnly: "Shown only: the bridge does not change it yet.", saving: "Sending…",
    notApplied: "Sent, but the camera does not show it yet (asleep or offline?).",
    valueRefused: "The camera does not accept this value.",
    categoryNeeded: "Tick at least one category first: without “All motion”, the Netvue app notifies only the ticked categories. To receive nothing, turn off “Motion” instead.",
    accountRefused: "Netvue refuses the account's password: fix it in “Netvue accounts”.",
    ownerOnly: "Only the camera's owner can change this setting.", netvueRefused: "The Netvue cloud refuses this change.",
    settingGone: "This setting is no longer offered for this camera.",
    asleepText: "Asleep: the camera does not film.", wake: "Wake up",
    firmwareInstalling: "Firmware installing",
    commandNames: { install_firmware: "Install the firmware", reboot: "Restart the camera", format_sd: "Format the SD card",
      scan_wifi: "Search again", change_wifi: "Change the Wi-Fi network" },
    commandConfirm: {
      install_firmware: ["Install the firmware?", "The camera downloads the new firmware, installs it and restarts: it is off for several minutes. Do not unplug it during the installation.", "Install"],
      reboot: ["Restart the camera?", "Its video stops for about a minute.", "Restart"],
      format_sd: ["Format the SD card?", "Everything on the camera's SD card is erased for good.", "Format"] },
    commandGone: "This command is no longer offered for this camera.",
    wifiHelp: "The networks the camera picks up, best signal first.", wifiSearching: "Searching for networks…",
    wifiNone: "The camera picks up no network.", wifiSecured: "Secured", wifiOpen: "Open",
    wifiPassword: "Network password", wifiShort: "A secured network's password has at least 6 characters.",
    wifiJoin: "Join this network", wifiTitle: "Change the Wi-Fi network?",
    wifiWarn: ssid => "The camera leaves its current network for “" + ssid + "”. With a wrong password it stays offline until it is set up again in the Netvue app, and nothing confirms that it joined the network.",
    codecTitle: "Switch to H.265?", codecOk: "Switch to H.265",
    codecWarn: "The bridge reads H.264 only: in H.265, the video of the bridge, Home Assistant and Frigate stops until H.264 is back.",
    addPeriod: "+ Add a period", allDay: "No period: all day, every day.",
    noSchedule: "No schedule.", apply: "Apply", slotIncomplete: "Each period needs at least one day, a start and an end.",
    groups: { camera: "Camera", image: "Image", detection: "Netvue detection", light: "Floodlight", chime: "Chime",
      notifications: "Netvue app notifications", other: "Other", device: "Maintenance" },
    settingNames: { name: "Netvue name", time_zone: "Time zone", sleep: "Sleep mode", sleep_schedule: "Sleep schedule",
      speaker_volume: "Speaker volume", startup_tone: "Startup tone", status_light: "Status light", siren: "Siren",
      netvue_x: "Netvue X", flip: "Flip image", distortion_correction: "Distortion correction",
      night_vision: "Night vision", codec: "Video codec", motion_detection: "Motion detection",
      motion_sensitivity: "Sensitivity", human_detection: "Human detection", motion_zones: "Detection zones",
      motion_schedule: "Detection schedule", sound_detection: "Sound detection", sound_sensitivity: "Sound sensitivity",
      floodlight: "Floodlight", floodlight_brightness: "Brightness", floodlight_trigger: "Turn on with motion",
      floodlight_manual_duration: "Duration when turned on", floodlight_motion_duration: "Duration on motion",
      floodlight_schedule: "Floodlight schedule", chime_type: "Chime type", chime_duration: "Chime duration",
      motion_notifications: "Motion", doorbell_notifications: "Doorbell", alert_all_motion: "All motion",
      alert_other_motion: "Other motion", alert_person: "People", alert_pet: "Pets", alert_animal: "Animals",
      alert_vehicle: "Vehicles", alert_package: "Packages", alert_bird: "Birds", alert_pause: "Pause between notifications" },
    optionNames: { night_vision: { auto: "Automatic", always: "Always on", never: "Off" },
      codec: { h264: "H.264", h265: "H.265 (stops the bridge's video)" },
      floodlight_trigger: { off: "Off", day_and_night: "Day and night", night: "At night" },
      chime_type: { digital: "Digital", mechanical: "Mechanical", none: "None" } },
    days: { mon: "Mon", tue: "Tue", wed: "Wed", thu: "Thu", fri: "Fri", sat: "Sat", sun: "Sun" },
    seconds: s => s === 0 ? "No pause" : s < 60 ? s + " s" : s < 3600 ? s / 60 + " min" : s / 3600 + " h",
    installedTab: "Already installed", newTab: "New camera", addHow: "How to add it?",
    setupLost: "Another search replaced this one: search for the camera again.",
    stepOf: (n, total, step) => "Step " + n + " of " + total + ": " + step,
    stepNames: { label: "label", network: "network", code: "Wi-Fi code", add: "adding" },
    labelLead: "For a new or reset camera. Take a photo of the camera's label: the bridge reads its QR code. Or type the serial number printed on it.",
    takePhoto: "Take a photo of the label", serial: "Serial number",
    serialHelp: "Not needed with a photo. 16 digits on a Vigil; spaces do not count.",
    next: "Next", back: "Back", newName: "Name", link: "Connection", linkWifiHelp: "With the code to show it",
    linkWired: "Ethernet cable", linkWiredHelp: "Plugged into the bridge's network", wifiSsid: "Wi-Fi network",
    ssidFromCameras: "The network of your other cameras.", ssidHelp: "The Wi-Fi the camera will join.",
    wifiPasswordHelp: "It only goes into the code: the bridge does not keep it.",
    boundTo: email => "It will be bound to the Netvue account " + email + ".",
    netvueAccount: "Netvue account", accountDefault: "The account that receives the camera; by default, the first added.",
    showCode: "Show the code", findCamera: "Find the camera",
    codeStep1: "Press the camera's Wi-Fi button: its light blinks green.",
    codeStep2: "Show it this code, facing the lens.", codeStep3: "Wait until it says “ding-dong”.",
    qrAlt: "Wi-Fi code to show the camera", dingDong: "It said “ding-dong”",
    setupSearching: "The bridge waits for the camera on the network. This takes up to 2 minutes.",
    setupBinding: "Camera found: the bridge binds it to the Netvue account.",
    noneFound: "The camera did not answer within 2 minutes. Check the network and its password, then show it the code again (press its Wi-Fi button first if it did not say “ding-dong”). If the serial number is wrong, go back to the label.",
    noneFoundWired: "The camera did not answer within 2 minutes. Check that it is plugged into the bridge's network and that its serial number is right, then try again.",
    labelNeeded: "Take a photo of the label or type its serial number.",
    serialInvalid: "The serial number has only letters and digits (16 digits on a Vigil).",
    nameNeeded: "Give the camera a name.",
    wifiInvalid: "The network name has 1 to 32 bytes and the password 63 at most (an accented letter takes 2), with no line break. Like the Netvue app, the bridge refuses a space in the password.",
    setupNeedsAccount: "The bridge binds the new camera to a Netvue account: first add an account that logs in, in “Netvue accounts”.",
    setupErrors: { label_unreadable: "No readable QR code in this photo. Take it again closer and sharper, or type the serial number.",
      not_a_label: "This QR code is not from a Netvue camera label (16 digits).",
      unsupported_image: "The bridge reads JPEG and PNG photos, not this one (HEIC or WebP?). Set the camera app to JPEG, or send a screenshot of the photo.",
      photo_too_large: "This photo is too large for the bridge. Take it at the camera app's usual resolution (12 megapixels), or send a screenshot of it.",
      owned_elsewhere: "This camera is on another Netvue account: its owner must first remove it in the Netvue app.",
      binding_refused: "Netvue refused to bind the camera to the bridge's account. Reset it (Reset button), then start again.",
      "invalid camera name": "Name refused: 64 characters at most.",
      "invalid time zone": "The bridge does not know this browser's time zone.",
      "discovery already in progress": "The bridge is already searching for cameras (from another tab?): try again in a moment." },
  },
};
const $ = id => document.getElementById(id);
let lang, t;
let timer = null;
let rtspPassword = "";
let rtspPort; // from the status (--rtsp-listen), read before the cameras
let cameras = [];
let accounts = []; // the bridge's Netvue accounts, from the status: { email, state }
let editing = null; // the camera being edited
let menuCamera = null; // the camera whose menu is open
let settingsHost = null; // the camera whose Netvue settings are open
let setup = null; // a new camera's setup in the add dialog: { step, serial, error, retry, abort, qr }
let searching = Promise.resolve(); // the add dialog's search: the bridge runs one at a time, a setup waits for it
let live = null; // one live view at a time: each one is an FFmpeg process in the bridge
// Each camera's last still, kept across the renders: { asked, img, at }.
const stills = new Map();
let stillLoading = false;

function setLanguage(choice) {
  lang = choice;
  t = texts[lang];
  document.documentElement.lang = lang;
  for (const node of document.querySelectorAll("[data-t]")) node.textContent = t[node.dataset.t];
  for (const button of document.querySelectorAll("[data-lang]")) button.setAttribute("aria-pressed", button.dataset.lang === lang);
  for (const eye of document.querySelectorAll(".eye")) eye.setAttribute("aria-label", t.showPassword);
  for (const node of document.querySelectorAll("[data-label]")) node.setAttribute("aria-label", t[node.dataset.label]);
  $("share-user").placeholder = t.shareUser;
  $("camera-title").textContent = editing ? t.editTitle : t.addTitle;
  $("camera-submit").textContent = editing ? t.save : t.add;
  drawAccounts();
  if (settingsHost) drawSettings();
}

function element(tag, text, className) {
  const node = document.createElement(tag);
  if (text !== undefined) node.textContent = text;
  if (className) node.className = className;
  return node;
}
// A list being read.
function spinner() {
  const node = element("span", undefined, "spinner");
  node.setAttribute("aria-hidden", "true");
  return node;
}

// Marks what is being sent: the stylesheet draws a spinner in its place, so
// nothing moves (a switch spins in its knob, a button keeps its width). A
// button cannot be pressed again meanwhile.
function setBusy(node, busy) {
  if (!node) return;
  node.classList.toggle("busy", busy);
  if (busy) node.setAttribute("aria-busy", "true"); else node.removeAttribute("aria-busy");
  if (node.tagName === "BUTTON") node.disabled = busy;
}

function button(text, className, action) {
  const node = element("button", text, className);
  node.type = "button";
  node.onclick = action;
  return node;
}

// A File or Blob body is sent as is (a photo), any other as JSON; an image
// answer comes back as a Blob.
async function call(method, path, body, signal) {
  const raw = body instanceof Blob;
  const response = await fetch(path, {
    method, credentials: "same-origin", signal,
    headers: body ? { "Content-Type": raw ? "application/octet-stream" : "application/json" } : {},
    body: raw ? body : body ? JSON.stringify(body) : undefined,
  });
  if (response.status === 401 && path.startsWith("/api/")) { show(); throw new Error(t.wrongPassword); }
  if (response.ok && response.headers.get("Content-Type") === "image/png") return response.blob();
  const data = response.status === 204 ? null : await response.json().catch(() => null);
  if (!response.ok) {
    // The API answers in English: what the form can get wrong is said in the page's language.
    const message = (data && data.error) || "";
    // A setting's or a command's path also starts with /api/v1/cameras: it is matched first.
    const known = /\/cloud\/(settings|commands)\//.test(path) && {
        400: message === "category_needed" ? t.categoryNeeded : t.valueRefused,
        403: message === "owner_only" ? t.ownerOnly : t.netvueRefused,
        404: message === "camera_not_served" ? t.shareErrors.camera_not_served
          : path.includes("/cloud/commands/") ? t.commandGone : t.settingGone,
        422: t.accountRefused, 502: t.cloudUnreachable }[response.status]
      || /\/cloud\/(shares|leave)/.test(path) && (t.shareErrors[message]
        || { 403: t.netvueRefused, 422: t.accountRefused, 502: t.cloudUnreachable }[response.status])
      || path.startsWith("/api/v1/cameras") && {
      400: message.includes("stream name") ? t.badStream : t.badHost, 409: t.conflict }[response.status]
      || path === "/api/v1/cloud/accounts" && { 422: t.loginRefused, 502: t.cloudUnreachable }[response.status]
      || path === "/api/v1/cloud/password-reset" && { 404: t.noNetvueAccount, 502: t.cloudUnreachable }[response.status]
      || path === "/api/v1/cloud/signup" && (t.signupErrors[message]
        || { 422: t.loginRefused, 502: t.cloudUnreachable }[response.status])
      || path.startsWith("/api/v1/setup/") && (t.setupErrors[message]
        || { 403: t.netvueRefused, 422: t.accountRefused, 502: t.cloudUnreachable }[response.status])
      || path === "/api/v1/wifi-qr" && response.status === 400 && t.wifiInvalid;
    const error = new Error(known || message || t.failed + " (" + response.status + ")");
    error.status = response.status;
    error.code = message;
    throw error;
  }
  return data;
}

// The bridge's last error of a camera, a technical text in English, said in
// the page's language.
// What the cause of an unavailable camera means for its user.
function trouble(cause) {
  return t.trouble[{ connection_failed: "connection", authentication_failed: "refused", camera_refused: "refused",
    video_interrupted: "video" }[cause] || "other"];
}

async function show() {
  clearInterval(timer);
  closeLive();
  stills.clear();
  for (const dialog of document.querySelectorAll("dialog[open]")) dialog.close();
  $("user-menu").hidePopover();
  const session = await call("GET", "/ui/session");
  for (const id of ["setup", "login", "app", "open-user"]) $(id).hidden = true;
  if (session.setup) {
    $("setup").hidden = false;
    $("setup-token-field").hidden = !session.token_required;
    $("setup-password").focus();
  } else if (!session.authenticated) {
    $("login").hidden = false;
    $("login-password").focus();
  } else {
    rtspPassword = session.rtsp_password || "";
    $("app").hidden = $("open-user").hidden = false;
    refresh();
    timer = setInterval(refresh, 5000);
  }
}

function form(id, action) {
  $(id).addEventListener("submit", async event => {
    event.preventDefault();
    const error = $(id + "-error");
    error.textContent = "";
    const submit = $(id).querySelector('button:not([type="button"])');
    setBusy(submit, true);
    try { await action(); } catch (e) {
      error.textContent = e.status === 401 ? (id === "setup" ? t.wrongToken : t.wrongPassword) : e.message;
    }
    setBusy(submit, false);
    // Disabled while busy, the button lost the focus: it gets it back, unless
    // the action gave it to a field still shown.
    const focused = document.activeElement;
    if (submit && (focused === document.body || focused.closest("[hidden]"))) submit.focus();
  });
}

form("setup", async () => {
  if ($("setup-password").value !== $("setup-confirm").value) throw new Error(t.mismatch);
  const body = { password: $("setup-password").value };
  if (!$("setup-token-field").hidden) body.api_token = $("setup-token").value.trim();
  await call("POST", "/ui/setup", body);
  $("setup").reset();
  show();
});
form("login", async () => {
  await call("POST", "/ui/login", { password: $("login-password").value });
  $("login").reset();
  show();
});
form("password", async () => {
  await call("POST", "/ui/password", { password: $("current-password").value, new_password: $("changed-password").value });
  $("password").reset();
  $("password-done").textContent = t.passwordChanged;
});
// Closed by hand, not by its button's popovertarget: the dialog then gives the
// focus back to the account button, not to a hidden menu entry.
$("open-account").onclick = () => {
  $("user-menu").hidePopover();
  $("password").reset();
  $("password-error").textContent = $("password-done").textContent = "";
  $("account-dialog").showModal();
};
$("logout").onclick = async () => { await call("POST", "/ui/logout"); show(); };

// The cameras an account serves, said by its access to them.
function accountCameras(email) {
  const served = access => cameras.filter(camera => camera.cloud && camera.cloud.access === access
    && (camera.cloud.account || "").toLowerCase() === email.toLowerCase()).map(name);
  const list = names => new Intl.ListFormat(lang, { type: "conjunction" }).format(names);
  const owned = served("owner"), shared = served("shared");
  return [owned.length && t.ownerOf(list(owned)), shared.length && t.sharedWith(list(shared), shared.length)]
    .filter(Boolean).join(" ; ") || t.noCamera;
}

// Redrawn only when it changes: the status comes back every 5 s, and a new
// list would take the keyboard's place and a busy Remove away.
let accountsDrawn = "";
function drawAccounts() {
  const rows = accounts.map(account => ({ ...account, cameras: accountCameras(account.email) }));
  const drawn = JSON.stringify([lang, rows]);
  if (drawn === accountsDrawn) return;
  accountsDrawn = drawn;
  $("accounts").replaceChildren(...rows.map(account => {
    const row = element("li"), who = element("div", undefined, "who");
    who.append(element("b", account.email), element("small", account.cameras));
    row.append(who, element("span", t.accountStates[account.state] || account.state,
      "pill " + ({ connected: "ok", authentication_failed: "bad" }[account.state] || "warn")));
    // Together, so that a narrow screen wraps them as one.
    const actions = element("span", undefined, "row-actions");
    if (account.state === "authentication_failed") actions.append(button(t.fixPassword, "", () => openLogin(account.email)));
    const remove = button(t.removeAccount, "danger", () => removeAccount(account.email, remove));
    remove.setAttribute("aria-label", t.removeAccount + " " + account.email);
    actions.append(remove);
    row.append(actions);
    return row;
  }));
  if (!accounts.length) $("accounts").append(element("li", t.noAccounts, "none"));
}
$("open-cloud").onclick = () => {
  $("user-menu").hidePopover();
  $("accounts-error").textContent = "";
  drawAccounts();
  $("cloud-dialog").showModal();
};

// Without an e-mail, an account to add or to create; with one, the new
// password of a refused one.
function openLogin(email) {
  $("cloud-login").reset();
  $("cloud-signup").reset();
  $("cloud-login-error").textContent = $("cloud-signup-error").textContent = "";
  $("cloud-login-title").textContent = email ? t.fixPasswordTitle : t.addAccountTitle;
  $("cloud-tabs").hidden = !!email;
  showTab($("tab-login"));
  if (email) $("cloud-login").removeAttribute("role"); else $("cloud-login").setAttribute("role", "tabpanel");
  $("cloud-login-submit").textContent = email ? t.save : t.add;
  $("cloud-email").value = email || "";
  $("cloud-email").readOnly = !!email;
  $("cloud-login-dialog").showModal();
  $(email ? "cloud-password" : "cloud-email").focus();
}
$("add-account").onclick = () => openLogin();
for (const tab of $("cloud-tabs").children) tab.onclick = () => showTab(tab);
form("cloud-login", async () => {
  await call("PUT", "/api/v1/cloud/accounts", { email: $("cloud-email").value.trim(), password: $("cloud-password").value });
  $("cloud-login-dialog").close();
  await refresh();
});
// Netvue writes to the new account in the page's language; the bridge checks
// the password's rule and adds the account once created.
form("cloud-signup", async () => {
  if ($("signup-password").value !== $("signup-confirm").value) throw new Error(t.mismatch);
  await call("POST", "/api/v1/cloud/signup", { email: $("signup-email").value.trim(), password: $("signup-password").value, locale: lang });
  $("cloud-login-dialog").close();
  await refresh();
});

// The same button under each password. The bridge's has no reset: the dialog
// says how to start over on the server. For a Netvue one, the bridge has
// Netvue send its e-mail; the new password is chosen on Netvue's own page.
for (const forgot of document.querySelectorAll("[data-forgot]")) forgot.onclick = () => {
  const netvue = forgot.dataset.forgot === "netvue";
  $("forgot").reset();
  $("forgot").hidden = !netvue;
  $("forgot-text").textContent = netvue ? t.forgotNetvueHelp : t.forgottenHelp;
  $("forgot-error").textContent = $("forgot-done").textContent = "";
  $("forgot-email").value = $("cloud-email").value.trim();
  $("forgot-dialog").showModal();
};
form("forgot", async () => {
  $("forgot-done").textContent = "";
  await call("POST", "/api/v1/cloud/password-reset", { email: $("forgot-email").value.trim() });
  $("forgot-done").textContent = t.resetEmailSent;
  // The new password is then typed for this e-mail.
  if (!$("cloud-email").readOnly) $("cloud-email").value = $("forgot-email").value.trim();
});

function removeAccount(email, remove) {
  $("confirm-title").textContent = t.removeAccountTitle;
  $("confirm-text").textContent = t.removeAccountText(email);
  $("confirm-ok").textContent = t.removeAccount;
  $("confirm-ok").onclick = async () => {
    $("confirm-dialog").close();
    $("accounts-error").textContent = "";
    setBusy(remove, true);
    try {
      await call("DELETE", "/api/v1/cloud/accounts/" + encodeURIComponent(email));
    } catch (e) { if (e.status !== 404) $("accounts-error").textContent = e.message; }
    setBusy(remove, false);
    refresh();
  };
  $("confirm-dialog").showModal();
}

// The camera dialog adds a camera, or edits one in place.
function openCamera(camera) {
  editing = camera || null;
  $("camera").reset();
  $("camera-error").textContent = $("camera-state").textContent = "";
  // Edited in place, the stream name stays: the address must not rewrite it.
  if (editing) $("camera-name").dataset.edited = "1"; else delete $("camera-name").dataset.edited;
  $("camera-name").readOnly = !!editing;
  $("camera-advanced").open = false;
  $("found-box").hidden = $("camera-tabs").hidden = !!editing;
  if (editing) $("camera").removeAttribute("role"); else $("camera").setAttribute("role", "tabpanel");
  $("camera-sub").textContent = editing ? name(editing) : "";
  selectTab("installed");
  if (editing) {
    $("camera-host").value = editing.host;
    $("camera-label").value = editing.name || "";
    $("camera-name").value = editing.stream_name;
    $("camera").elements.quality.value = editing.quality;
    $("camera").elements.relay_quality.value = editing.relay_quality || "hd";
    const health = editing.health || {};
    $("camera-state").textContent = t.stateLine(health.height, health.frame_rate, health.bitrate_kbps);
  }
  drawSections();
  setLanguage(lang);
  $("camera-dialog").showModal();
  if (!editing) searching = discover();
}
$("open-add").onclick = $("empty-add").onclick = () => openCamera();
// The local section is a camera's on the network, the online one a camera's
// that a Netvue account lists; a camera known both ways has both.
function drawSections() {
  const relay = $("camera-host").value.trim().startsWith("relay-");
  $("camera-local").hidden = relay;
  $("camera-online").hidden = !(relay || editing && (editing.cloud || editing.connection === "relay"));
  // How the bridge goes from one to the other only matters with both.
  $("camera-online-help").hidden = relay;
}
$("camera-host").addEventListener("input", () => {
  drawSections();
  if (!$("camera-name").dataset.edited) $("camera-name").value = "netvue_" + $("camera-host").value.trim().replaceAll(".", "_");
  for (const choice of $("found").children) choice.setAttribute("aria-pressed", choice.dataset.host === $("camera-host").value.trim());
});
$("camera-name").addEventListener("input", () => { $("camera-name").dataset.edited = "1"; });
// A stream name the browser refuses opens the advanced options, where the field is.
$("camera-name").addEventListener("invalid", () => { $("camera-advanced").open = true; });
form("camera", async () => {
  const camera = { host: $("camera-host").value.trim(), stream_name: $("camera-name").value.trim(),
    quality: $("camera").elements.quality.value, name: $("camera-label").value.trim() };
  if (!$("camera-online").hidden) camera.relay_quality = $("camera").elements.relay_quality.value;
  if (editing) {
    // Changed in place: the stream name, which players read, stays.
    delete camera.stream_name;
    if (live && live.host === editing.host) closeLive();
    await call("PATCH", "/api/v1/cameras/" + editing.host, camera);
  } else {
    await call("POST", "/api/v1/cameras", camera);
  }
  $("camera-dialog").close();
  refresh();
});

async function discover() {
  $("found-status").textContent = t.searching;
  $("found").replaceChildren();
  $("discover").disabled = true;
  try {
    const result = await call("POST", "/api/v1/discovery?relay=1");
    const added = new Map(cameras.map(camera => [camera.host, camera.name || camera.stream_name]));
    $("found").replaceChildren(...result.cameras.map(found => {
      const choice = button(undefined, undefined, () => {
        $("camera-host").value = found.host;
        $("camera-host").dispatchEvent(new Event("input"));
        $("camera-label").focus();
      });
      choice.dataset.host = found.host;
      choice.setAttribute("aria-pressed", "false");
      choice.disabled = added.has(found.host);
      choice.append(element("b", found.host), element("span", choice.disabled ? t.alreadyAdded(added.get(found.host)) : t.isNew));
      return choice;
    }), ...(result.relay || []).map(found => {
      // A camera of a Netvue account that did not answer on the network.
      const choice = button(undefined, undefined, () => {
        $("camera-host").value = found.host;
        $("camera-host").dispatchEvent(new Event("input"));
        if (!$("camera-name").dataset.edited) $("camera-name").value = serialStream(found.serial_number);
        $("camera-label").value = found.name;
        $("camera-label").focus();
      });
      choice.dataset.host = found.host;
      choice.setAttribute("aria-pressed", "false");
      choice.append(element("b", found.name || found.serial_number), element("span", t.viaCloud));
      return choice;
    }));
    $("found-status").textContent = $("found").children.length ? t.foundSome : t.foundNone;
  } catch (e) {
    // 409: a search already runs (another tab); its result is not ours to wait for.
    $("found-status").textContent = e.status === 409 ? t.foundNone : t.searchFailed;
    $("found-status").title = e.status === 409 ? "" : e.message;
  }
  $("discover").disabled = false;
}
$("discover").onclick = () => { searching = discover(); };

// A tab shows its panel and hides its neighbours'.
function showTab(tab) {
  for (const other of tab.parentElement.children) {
    const selected = other === tab;
    other.setAttribute("aria-selected", selected);
    other.tabIndex = selected ? 0 : -1;
    $(other.getAttribute("aria-controls")).hidden = !selected;
  }
}
// The tabs' keyboard: the arrows move from one to the other.
for (const list of document.querySelectorAll(".tabs")) list.addEventListener("keydown", event => {
  if (event.key !== "ArrowLeft" && event.key !== "ArrowRight") return;
  const next = list.querySelector('[aria-selected="false"]');
  next.click();
  next.focus();
});

function selectTab(tab) {
  showTab($("tab-" + tab));
  if (tab === "new") { if (!setup) startSetup(); else drawSetup(); } else if (!editing) $("camera-sub").textContent = "";
}
$("tab-installed").onclick = () => selectTab("installed");
$("tab-new").onclick = () => selectTab("new");

// A new or reset camera: its label's serial, its network, the Wi-Fi code it
// reads (not over a cable), then the bridge waits for it on the LAN, binds it
// to its Netvue account and adds it. Closing the dialog stops it all.
function wired() { return $("new-camera").elements.link.value === "wired"; }
function setupSteps() { return wired() ? ["label", "network", "add"] : ["label", "network", "code", "add"]; }

function startSetup() {
  setup = { step: "label", abort: new AbortController() };
  $("new-camera").reset();
  // The network of the cameras already added: the new one joins it too.
  const ssids = [...new Set(cameras.map(camera => camera.metadata && camera.metadata.wifi_ssid).filter(Boolean))];
  $("new-ssids").replaceChildren(...ssids.map(ssid => Object.assign(document.createElement("option"), { value: ssid })));
  $("new-ssid").value = ssids[0] || "";
  // The accounts that may receive it, as the dialog opens; the bridge takes the first by default.
  const usable = accounts.filter(account => account.state !== "authentication_failed").map(account => account.email);
  $("new-account").replaceChildren(...usable.map(email => Object.assign(document.createElement("option"), { value: email, textContent: email })));
  $("new-account-field").hidden = usable.length < 2;
  setupStep(usable.length ? "label" : "account");
}

function setupStep(step, error) {
  // After an error, Next searches again from the code, or from a cable's network.
  Object.assign(setup, { step, error: error || "", retry: !!error && (step === "code" || step === "network" && wired()) });
  drawSetup();
  const focus = { label: "label-take", network: "new-name", code: "new-next", add: "new-progress" }[step];
  if (focus) $(focus).focus();
}

function drawSetup() {
  const { step } = setup, steps = setupSteps();
  for (const section of $("new-camera").querySelectorAll("[data-step]")) section.hidden = section.dataset.step !== step;
  $("camera-sub").textContent = step === "account" ? "" : t.stepOf(steps.indexOf(step) + 1, steps.length, t.stepNames[step]);
  $("new-camera-error").textContent = setup.error;
  $("new-wifi").hidden = wired();
  $("new-ssid-hint").textContent = $("new-ssids").children.length ? t.ssidFromCameras : t.ssidHelp;
  const chosen = $("new-account").value;
  $("new-account-hint").textContent = !chosen ? "" : $("new-account-field").hidden ? t.boundTo(chosen) : t.accountDefault;
  $("new-qr").alt = t.qrAlt;
  $("new-back").hidden = step === "label" || step === "add" || step === "account";
  $("new-next").hidden = step === "add";
  if (step === "code") $("new-next").setAttribute("aria-describedby", "code-1 code-2 code-3");
  else $("new-next").removeAttribute("aria-describedby");
  $("new-next").textContent = setup.retry ? t.searchAgain : { label: t.next, network: wired() ? t.findCamera : t.showCode,
    code: t.dingDong, account: t.cloudAccounts }[step];
}
$("new-camera").elements.link.forEach(choice => choice.addEventListener("change", () => { setup.retry = false; drawSetup(); }));
$("new-back").onclick = () => setupStep(setupSteps()[setupSteps().indexOf(setup.step) - 1]);

$("label-take").onclick = () => $("label-photo").click();
$("label-photo").addEventListener("change", async () => {
  const photo = $("label-photo").files[0], own = setup;
  $("label-photo").value = "";
  if (!photo || !own) return;
  $("new-camera-error").textContent = "";
  setBusy($("label-take"), true);
  try {
    const { serial } = await call("POST", "/api/v1/setup/label", photo, own.abort.signal);
    if (setup === own && own.step === "label") { $("new-serial").value = serial; labelRead(); }
  } catch (e) {
    if (setup === own && own.step === "label") setupStep("label", e.message);
  }
  setBusy($("label-take"), false);
});

function labelRead() {
  const serial = $("new-serial").value.replace(/\s+/g, "");
  if (!serial) throw new Error(t.labelNeeded);
  if (!/^[0-9A-Za-z]{1,32}$/.test(serial)) throw new Error(t.serialInvalid);
  setup.serial = serial;
  setupStep("network");
}

async function showCode() {
  if (!$("new-name").value.trim()) throw new Error(t.nameNeeded);
  if (wired()) return setUp();
  const own = setup;
  const image = await call("POST", "/api/v1/wifi-qr",
    { ssid: $("new-ssid").value, password: $("new-password").value, language: lang }, own.abort.signal);
  if (setup !== own || own.step !== "network") return;
  if (own.qr) URL.revokeObjectURL(own.qr);
  $("new-qr").src = own.qr = URL.createObjectURL(image);
  setupStep("code");
}

// The camera's stream, named after its serial as Home Assistant names it.
function serialStream(serial) {
  const base = "netvue_" + serial.toLowerCase();
  let stream = base;
  for (let n = 2; cameras.some(camera => camera.stream_name === stream); n++) stream = base + "_" + n;
  return stream;
}

async function setUp() {
  const own = setup, signal = own.abort.signal, name = $("new-name").value.trim();
  let found = null;
  setupStep("add");
  $("new-progress").textContent = t.setupSearching;
  await searching;
  try {
    found = await call("POST", "/api/v1/setup/search", { serial: own.serial }, signal);
    $("new-progress").textContent = t.setupBinding;
    await call("POST", "/api/v1/setup/bind",
      { serial: own.serial, name, time_zone: Intl.DateTimeFormat().resolvedOptions().timeZone,
        account: $("new-account").value }, signal);
    // A reset camera may still be in the bridge, maybe at another address:
    // binding it, and following it there, is all it needs.
    const known = cameras.find(camera => camera.host === found.host
      || String((camera.metadata || {}).serial_number || "").toLowerCase() === own.serial.toLowerCase());
    if (!known) {
      await call("POST", "/api/v1/cameras", { host: found.host, stream_name: serialStream(own.serial),
        quality: $("new-camera").elements.quality.value, name }, signal);
    } else if (known.host !== found.host) {
      await call("PATCH", "/api/v1/cameras/" + known.host, { host: found.host }, signal);
    }
  } catch (e) {
    if (setup !== own) return;
    if (e.code === "cloud_account_needed") return setupStep("account");
    // Not found: back to the network, which the camera may not have joined.
    if (e.status === 404) return setupStep("network", !found ? (wired() ? t.noneFoundWired : t.noneFound) : t.setupLost);
    return setupStep(wired() ? "network" : "code", e.message);
  }
  $("camera-dialog").close();
  refresh();
}

form("new-camera", async () => {
  const own = setup;
  try {
    if (own.step === "account") {
      $("camera-dialog").close();
      $("open-cloud").onclick();
    } else if (own.step === "label") labelRead();
    else if (own.step === "network") await showCode();
    else if (own.step === "code") await setUp();
  } catch (e) {
    // Kept for coming back to the tab; form() shows it.
    if (setup === own) Object.assign(own, { error: e.message, retry: false });
    throw e;
  }
});
$("camera-dialog").addEventListener("close", () => {
  if (!setup) return;
  setup.abort.abort();
  if (setup.qr) URL.revokeObjectURL(setup.qr);
  setup = null;
  // Nothing of the Wi-Fi password stays in the page.
  $("new-camera").reset();
  $("new-qr").removeAttribute("src");
});

// ok, warn, bad or sleep, with its label: what a glance at the card must tell.
function level(camera) {
  return {
    live: ["ok", t.status.ok], degraded: ["warn", t.status.slow], reconnecting: ["warn", t.status.warn],
    asleep: ["sleep", t.status.asleep], stopped: ["bad", t.status.stopped],
  }[camera.state] || ["bad", t.status.bad];
}
function name(camera) { return camera.name || camera.stream_name; }
// The light stream, when it runs: offered as a second live view.
function subStream(camera) { return camera.sub_stream && camera.sub_stream.state !== "unavailable"; }

const playIcon = '<svg width="22" height="22" viewBox="0 0 20 20" aria-hidden="true"><path d="M6 4l10 6-10 6z" fill="#fff"/></svg>';
function card(camera) {
  const box = element("article", undefined, "camera");
  const health = camera.health || {};
  const [state, label] = level(camera);
  let tile;
  if (state === "bad") {
    // Offline, a live view could only fail.
    tile = element("div", health.downtime_seconds ? t.offlineFor(t.duration(health.downtime_seconds)) : t.unreachable, "tile off");
  } else if (state === "sleep") {
    tile = element("div", undefined, "tile off");
    tile.append(element("span", t.asleepText));
    const sleep = camera.cloud && camera.cloud.settings && camera.cloud.settings.sleep;
    if (sleep && sleep.writable) tile.append(button(t.wake, "wake", () => wake(camera)));
  } else {
    tile = button(undefined, "tile", () => openLive(camera, "hd"));
    tile.setAttribute("aria-label", t.watch(name(camera)));
    const play = element("span", undefined, "play");
    play.innerHTML = playIcon;
    tile.append(element("span", (camera.connection === "relay" ? camera.relay_quality : camera.quality) === "sd" ? "SD" : "HD", "q"), play);
    const still = stills.get(camera.host);
    // The time tells a still from the live view.
    if (still && still.img) {
      tile.prepend(still.img);
      tile.append(element("span", still.at.toLocaleTimeString(lang, { hour: "2-digit", minute: "2-digit" }), "at"));
    }
  }
  const info = element("div", undefined, "info");
  const more = button("⋯", "more", event => { event.stopPropagation(); toggleMenu(camera, box, more); });
  more.setAttribute("aria-label", t.actions(name(camera)));
  more.setAttribute("aria-haspopup", "menu");
  info.append(element("span", name(camera), "name"), element("span", label, "pill " + state), more);
  box.append(tile, info);
  // What the Netvue account reads: access, Wi-Fi signal, firmware.
  if (camera.cloud) {
    const cloud = camera.cloud, firmware = cloud.firmware || {};
    const facts = element("p", undefined, "facts");
    facts.append(element("span", cloud.access === "owner" ? t.owner : t.shared));
    if (typeof cloud.wifi_signal_dbm === "number") facts.append(element("span", t.wifi(cloud.wifi_signal_dbm)));
    // Versions are integers as text, compared as numbers as Home Assistant does.
    if (installing(firmware)) facts.append(element("span", t.firmwareInstalling, "accent"));
    else if (firmware.installed && firmware.latest) facts.append(Number(firmware.latest) > Number(firmware.installed)
      ? element("span", t.firmwareUpdate, "accent") : element("span", t.firmwareCurrent));
    box.append(facts);
  }
  if (camera.state === "unavailable" && camera.error) {
    const note = element("p", trouble(camera.cause), "note " + state);
    note.title = camera.error; // for a bug report
    box.append(note);
  }
  else if (state === "ok" && camera.sub_stream && !subStream(camera)) box.append(element("p", t.subLost, "note"));
  if (menuCamera === camera.host) { box.append($("menu")); more.setAttribute("aria-expanded", "true"); }
  return box;
}

// The Netvue states of an update in progress, as the app reads them.
function installing(firmware) { return firmware.upgrade_state >= 1 && firmware.upgrade_state <= 6; }

// Waking a camera is turning its sleep mode off: the bridge then restarts it.
async function wake(camera) {
  $("action-error").textContent = "";
  try { await writeSetting(camera.host, "sleep", false); } catch (e) { $("action-error").textContent = e.message; }
  render();
}

function toggleMenu(camera, box, more) {
  if (menuCamera === camera.host) { closeMenu(); return; }
  menuCamera = camera.host;
  const access = camera.cloud && camera.cloud.access;
  $("menu-settings").hidden = !access;
  $("menu-sharing").hidden = access !== "owner";
  $("menu-leave").hidden = access !== "shared";
  for (const open of document.querySelectorAll('[aria-expanded="true"]')) open.removeAttribute("aria-expanded");
  more.setAttribute("aria-expanded", "true");
  box.append($("menu"));
  $("menu").hidden = false;
  $("menu").firstElementChild.focus();
}
function closeMenu() {
  menuCamera = null;
  $("menu").hidden = true;
  for (const open of document.querySelectorAll('[aria-expanded="true"]')) open.removeAttribute("aria-expanded");
}
document.addEventListener("click", event => { if (menuCamera && !$("menu").contains(event.target)) closeMenu(); });
document.addEventListener("keydown", event => { if (event.key === "Escape" && menuCamera) closeMenu(); });
function menuAction(action) {
  return () => {
    const camera = cameras.find(camera => camera.host === menuCamera);
    $("action-error").textContent = "";
    closeMenu();
    if (camera) action(camera);
  };
}
$("menu-restart").onclick = menuAction(async camera => {
  try {
    // An asleep camera wakes from its sleep setting alone: the start leaves it.
    if (camera.state !== "stopped" && camera.state !== "asleep") await call("POST", "/api/v1/cameras/" + camera.host + "/stop");
    await call("POST", "/api/v1/cameras/" + camera.host + "/start");
  } catch (e) { $("action-error").textContent = e.message; }
  refresh();
});
$("menu-edit").onclick = menuAction(openCamera);
$("menu-urls").onclick = menuAction(openURLs);
$("menu-remove").onclick = menuAction(camera => {
  $("confirm-title").textContent = t.confirmRemoveTitle;
  $("confirm-text").textContent = t.confirmRemove(name(camera));
  $("confirm-ok").textContent = t.remove;
  $("confirm-ok").onclick = async () => {
    $("confirm-dialog").close();
    if (live && live.host === camera.host) closeLive();
    try { await call("DELETE", "/api/v1/cameras/" + camera.host); } catch (e) { $("action-error").textContent = e.message; }
    refresh();
  };
  $("confirm-dialog").showModal();
});

// The accounts an owned camera is shared with.
let sharing = null;
function sharesPath(host) { return "/api/v1/cameras/" + host + "/cloud/shares"; }
$("menu-sharing").onclick = menuAction(camera => {
  sharing = { host: camera.host, name: name(camera) };
  $("share-sub").textContent = sharing.name;
  $("share-add").reset();
  $("shares-error").textContent = $("share-add-error").textContent = "";
  const reading = element("li", undefined, "none");
  reading.append(spinner());
  $("shares").replaceChildren(reading);
  $("share-dialog").showModal();
  drawShares();
});
$("share-dialog").addEventListener("close", () => { sharing = null; });

async function drawShares() {
  const own = sharing;
  let shares;
  try {
    shares = (await call("GET", sharesPath(own.host))).shares;
  } catch (e) {
    if (sharing === own) { $("shares").replaceChildren(); $("shares-error").textContent = e.message; }
    return;
  }
  if (sharing !== own) return;
  $("shares").replaceChildren(...shares.map(share => {
    const row = element("li"), who = element("div", undefined, "who");
    who.append(element("b", share.user));
    row.append(who, element("span", t.shareStates[share.enabled], "pill " + (share.enabled ? "ok" : "warn")));
    const actions = element("span", undefined, "row-actions");
    const turn = button(share.enabled ? t.pauseShare : t.resumeShare, "",
      () => changeShare(turn, "PUT", share, { enabled: !share.enabled }));
    const stop = button(t.stopShare, "danger", () => {
      $("confirm-title").textContent = t.stopShareTitle(share.user);
      $("confirm-text").textContent = t.stopShareText(own.name);
      $("confirm-ok").textContent = t.stopShareOk;
      $("confirm-ok").onclick = () => { $("confirm-dialog").close(); changeShare(stop, "DELETE", share); };
      $("confirm-dialog").showModal();
    });
    for (const node of [turn, stop]) node.setAttribute("aria-label", node.textContent + " " + share.user);
    actions.append(turn, stop);
    row.append(actions);
    return row;
  }));
  if (!shares.length) $("shares").append(element("li", t.noShares, "none"));
}

async function changeShare(node, method, share, body) {
  const own = sharing;
  $("shares-error").textContent = "";
  setBusy(node, true);
  try {
    await call(method, sharesPath(own.host) + "/" + encodeURIComponent(share.id), body);
  } catch (e) { if (sharing === own) $("shares-error").textContent = e.message; }
  setBusy(node, false);
  if (sharing === own) await drawShares();
}

// The account needs nothing to accept: the camera is in its app at once.
form("share-add", async () => {
  const own = sharing;
  await call("POST", sharesPath(own.host), { user: $("share-user").value.trim() });
  if (sharing !== own) return;
  $("share-add").reset();
  await drawShares();
});

$("menu-leave").onclick = menuAction(camera => {
  $("confirm-title").textContent = t.leaveShareTitle(name(camera));
  $("confirm-text").textContent = t.leaveShareText(name(camera));
  $("confirm-ok").textContent = t.leaveShare;
  $("confirm-ok").onclick = async () => {
    $("confirm-dialog").close();
    try { await call("POST", "/api/v1/cameras/" + camera.host + "/cloud/leave"); } catch (e) { $("action-error").textContent = e.message; }
    refresh();
  };
  $("confirm-dialog").showModal();
});

// The Netvue settings of a camera, in the order of the app's screens; a
// setting this page does not know yet comes last, under its key.
const settingGroups = [
  ["camera", ["name", "time_zone", "sleep", "sleep_schedule", "speaker_volume", "startup_tone", "status_light", "siren", "netvue_x"]],
  ["image", ["flip", "distortion_correction", "night_vision", "codec"]],
  ["detection", ["motion_detection", "motion_sensitivity", "human_detection", "motion_zones", "motion_schedule",
    "sound_detection", "sound_sensitivity"]],
  ["light", ["floodlight", "floodlight_brightness", "floodlight_trigger", "floodlight_manual_duration",
    "floodlight_motion_duration", "floodlight_schedule"]],
  ["chime", ["chime_type", "chime_duration"]],
  ["notifications", ["motion_notifications", "doorbell_notifications", "alert_all_motion", "alert_other_motion",
    "alert_person", "alert_pet", "alert_animal", "alert_vehicle", "alert_package", "alert_bird", "alert_pause"]],
];
const weekdays = ["mon", "tue", "wed", "thu", "fri", "sat", "sun"];

$("menu-settings").onclick = menuAction(camera => {
  settingsHost = camera.host;
  $("settings-error").textContent = "";
  drawSettings();
  $("settings-dialog").showModal();
});
$("settings-dialog").addEventListener("close", () => { settingsHost = null; });

// Drawn when opened and after each change, not at each refresh: a grid or a
// schedule being edited stays as it is.
function drawSettings() {
  const camera = cameras.find(camera => camera.host === settingsHost);
  $("settings-sub").textContent = camera ? name(camera) : "";
  const settings = (camera && camera.cloud && camera.cloud.settings) || {};
  const known = settingGroups.flatMap(([, keys]) => keys);
  const groups = [...settingGroups, ["other", Object.keys(settings).filter(key => !known.includes(key)).sort()]];
  $("settings").replaceChildren(...groups.flatMap(([group, keys]) => {
    const rows = keys.filter(key => settings[key]).map(key => settingRow(key, settings[key]));
    return rows.length ? [element("h3", t.groups[group]), ...rows] : [];
  }), ...commandRows(camera));
}

// The commands the bridge offers for the camera, after its settings, as in
// the Netvue app. Scanning the Wi-Fi comes with changing it.
function commandRows(camera) {
  const cloud = (camera && camera.cloud) || {}, offered = cloud.commands || [], firmware = cloud.firmware || {};
  const box = element("div", undefined, "commands");
  for (const command of ["install_firmware", "reboot", "format_sd"]) {
    if (!offered.includes(command) || command === "install_firmware" && installing(firmware)) continue;
    const label = t.commandNames[command] + (command === "install_firmware" ? " " + firmware.latest : "");
    const node = button(label, command === "format_sd" ? "danger" : "", () => confirmCommand(command));
    node.dataset.command = command;
    box.append(node);
  }
  if (offered.includes("change_wifi")) box.append(button(t.commandNames.change_wifi + "…", "", openWiFi));
  const rows = installing(firmware) ? [element("p", t.firmwareInstalling, "hint")] : [];
  if (box.childElementCount) rows.push(box);
  return rows.length ? [element("h3", t.groups.device), ...rows] : [];
}

function confirmCommand(command) {
  const [title, text, ok] = t.commandConfirm[command];
  $("confirm-title").textContent = title;
  $("confirm-text").textContent = text;
  $("confirm-ok").textContent = ok;
  $("confirm-ok").onclick = async () => {
    $("confirm-dialog").close();
    const host = settingsHost;
    $("settings-error").textContent = "";
    setBusy($("settings").querySelector(`[data-command="${command}"]`), true);
    $("settings-status").textContent = t.saving;
    $("settings").inert = true;
    try {
      await call("POST", "/api/v1/cameras/" + host + "/cloud/commands/" + command);
    } catch (e) {
      if (settingsHost === host) $("settings-error").textContent = e.message;
    }
    $("settings").inert = false;
    $("settings-status").textContent = "";
    await refresh();
    if (settingsHost === host) drawSettings();
  };
  $("confirm-dialog").showModal();
}

// The networks the camera picks up, read when the dialog opens: the camera
// takes a few seconds to answer.
let wifiHost;
function openWiFi() {
  wifiHost = settingsHost;
  $("wifi-title").textContent = t.commandNames.change_wifi;
  $("wifi-sub").textContent = name(cameras.find(camera => camera.host === wifiHost));
  $("wifi-scan").textContent = t.commandNames.scan_wifi;
  $("wifi").reset();
  $("wifi-dialog").showModal();
  scanWiFi();
}
$("wifi-dialog").addEventListener("close", () => { wifiHost = null; $("wifi").reset(); });
async function scanWiFi() {
  const host = wifiHost;
  $("wifi-error").textContent = $("wifi-done").textContent = "";
  $("wifi-networks").replaceChildren(spinner());
  $("wifi-status").textContent = t.wifiSearching;
  $("wifi-scan").disabled = true;
  try {
    const reply = await call("POST", "/api/v1/cameras/" + host + "/cloud/commands/scan_wifi");
    if (wifiHost !== host) return;
    const networks = (reply.result && reply.result.networks) || [];
    $("wifi-networks").replaceChildren(...networks.map(network => {
      const line = element("label", undefined, "network");
      const pick = element("input");
      pick.type = "radio";
      pick.name = "ssid";
      pick.value = network.ssid;
      pick.required = true;
      pick.dataset.secured = network.secured;
      const about = [network.secured ? t.wifiSecured : t.wifiOpen];
      if (typeof network.signal_dbm === "number") about.push(t.wifi(network.signal_dbm));
      line.append(pick, element("span", network.ssid, "ssid"), element("span", about.join(" · "), "hint"));
      return line;
    }));
    $("wifi-done").textContent = networks.length ? "" : t.wifiNone;
  } catch (e) {
    $("wifi-networks").replaceChildren();
    $("wifi-error").textContent = e.message;
  }
  $("wifi-status").textContent = "";
  $("wifi-scan").disabled = false;
}
$("wifi-scan").onclick = scanWiFi;
form("wifi", async () => {
  const picked = $("wifi").querySelector('input[name="ssid"]:checked');
  const ssid = picked.value, password = $("wifi-password").value, host = wifiHost;
  if (picked.dataset.secured === "true" && password.length < 6) throw new Error(t.wifiShort);
  $("confirm-title").textContent = t.wifiTitle;
  $("confirm-text").textContent = t.wifiWarn(ssid);
  $("confirm-ok").textContent = t.wifiJoin;
  $("confirm-ok").onclick = async () => {
    $("confirm-dialog").close();
    $("wifi-error").textContent = "";
    setBusy($("wifi-join"), true);
    try {
      await call("POST", "/api/v1/cameras/" + host + "/cloud/commands/change_wifi", { ssid, password });
      // Sent: the camera leaves for that network; the list shows it come back.
      $("wifi-dialog").close();
    } catch (e) {
      $("wifi-error").textContent = e.message;
    }
    setBusy($("wifi-join"), false);
  };
  $("confirm-dialog").showModal();
});

function settingRow(key, setting) {
  const row = element("div", undefined, "setting");
  row.dataset.key = key;
  const id = "setting-" + key;
  const control = element("div", undefined, "control");
  const plain = !setting.writable && ["text", "select", "number"].includes(setting.kind);
  const shown = setting.value === null || setting.value === undefined ? "–"
    : setting.kind === "select" ? optionLabel(key, String(setting.value)) : String(setting.value);
  control.append(plain ? element("span", shown, "value")
    : (settingControls[setting.kind] || shownValue)(key, setting, id));
  // A value made of several parts has no single field to label.
  const label = element(setting.kind === "value" || plain ? "span" : "label", t.settingNames[key] || key, "label");
  if (setting.kind !== "value" && !plain) label.htmlFor = id;
  row.append(label, control);
  if (!setting.writable) {
    for (const field of control.querySelectorAll("input, select, button")) field.disabled = true;
    row.append(element("p", t.readOnly, "hint"));
  }
  return row;
}

function optionLabel(key, option) {
  const names = t.optionNames[key] || {};
  return names[option] || (/^\d+$/.test(option) ? t.seconds(Number(option)) : option);
}
function shownValue(key, setting) { return element("code", JSON.stringify(setting.value)); }

const settingControls = {
  switch(key, setting, id) {
    const box = element("input", undefined, "switch");
    box.type = "checkbox";
    box.id = id;
    box.setAttribute("role", "switch");
    box.checked = setting.value === true;
    box.onchange = () => saveSetting(key, box.checked);
    return box;
  },
  number(key, setting, id) {
    const box = element("div", undefined, "range");
    const range = element("input");
    Object.assign(range, { type: "range", id, min: setting.min ?? 0, max: setting.max ?? 100, step: 1 });
    const known = typeof setting.value === "number";
    range.value = known ? setting.value : range.min;
    const shown = element("output", known ? String(setting.value) : "–");
    range.oninput = () => { shown.textContent = range.value; };
    // Sent once the slider is let go.
    range.onchange = () => saveSetting(key, Number(range.value));
    box.append(range, shown);
    return box;
  },
  select(key, setting, id) {
    const select = element("select");
    select.id = id;
    for (const option of setting.options || []) {
      const choice = element("option", optionLabel(key, option));
      choice.value = option;
      select.append(choice);
    }
    select.value = setting.value ?? "";
    select.onchange = () => {
      if (key === "codec" && select.value === "h265") confirmCodec();
      else saveSetting(key, select.value);
    };
    return select;
  },
  text(key, setting, id) {
    const box = element("form", undefined, "inline");
    const input = element("input");
    Object.assign(input, { id, value: setting.value || "", maxLength: 64, required: true, autocomplete: "off" });
    const apply = element("button", t.apply);
    box.append(input, apply);
    box.onsubmit = event => { event.preventDefault(); saveSetting(key, input.value.trim()); };
    return box;
  },
  value(key, setting, id) {
    if (key === "motion_zones") return zones(key, setting, id);
    // The detection schedule has up to five periods, the others one or none.
    if (key.endsWith("_schedule")) return schedule(key, setting, id, key === "motion_schedule" ? 5 : 1);
    return shownValue(key, setting);
  },
};

// The app's 4 × 3 grid, cell 1 at the top left, over the camera's last still.
function zones(key, setting, id) {
  const box = element("div", undefined, "zones-box");
  const grid = element("div", undefined, "zones");
  grid.id = id;
  const still = stills.get(settingsHost);
  if (still && still.img) grid.append(still.img.cloneNode());
  const chosen = Array.isArray(setting.value) ? setting.value : [];
  for (let cell = 1; cell <= 12; cell++) {
    const square = button(String(cell), undefined, () => square.setAttribute("aria-pressed", square.getAttribute("aria-pressed") !== "true"));
    square.setAttribute("aria-pressed", chosen.includes(cell));
    grid.append(square);
  }
  box.append(grid, button(t.apply, "primary", () =>
    saveSetting(key, [...grid.querySelectorAll('[aria-pressed="true"]')].map(square => Number(square.textContent)))));
  return box;
}

function schedule(key, setting, id, most) {
  const box = element("div", undefined, "schedule");
  box.id = id;
  const list = element("div");
  const value = setting.value;
  const slots = most > 1 ? (Array.isArray(value) ? value : []) : (value ? [value] : []);
  const empty = element("p", most > 1 ? t.allDay : t.noSchedule, "hint");
  const add = button(t.addPeriod, "link", () => { list.append(period({ days: [], start: "", end: "" })); update(); });
  const update = () => { add.hidden = list.children.length >= most; empty.hidden = list.children.length > 0; };
  function period(slot) {
    const row = element("div", undefined, "slot");
    const days = element("div", undefined, "days");
    for (const day of weekdays) {
      const chip = button(t.days[day], undefined, () => chip.setAttribute("aria-pressed", chip.getAttribute("aria-pressed") !== "true"));
      chip.dataset.day = day;
      chip.setAttribute("aria-pressed", (slot.days || []).includes(day));
      days.append(chip);
    }
    const [start, end] = [slot.start, slot.end].map(time => Object.assign(element("input"), { type: "time", value: time || "" }));
    const remove = button("×", "quiet", () => { row.remove(); update(); });
    remove.setAttribute("aria-label", t.remove);
    row.append(days, start, element("span", "–"), end, remove);
    return row;
  }
  list.append(...slots.map(period));
  update();
  box.append(list, empty, add, button(t.apply, "primary", () => {
    const periods = [...list.children].map(row => {
      const [start, end] = row.querySelectorAll('input[type="time"]');
      return { days: [...row.querySelectorAll('[aria-pressed="true"]')].map(chip => chip.dataset.day), start: start.value, end: end.value };
    });
    if (periods.some(slot => !slot.days.length || !slot.start || !slot.end)) {
      $("settings-error").textContent = t.slotIncomplete;
      return;
    }
    saveSetting(key, most > 1 ? periods : periods[0] || null);
  }));
  return box;
}

function confirmCodec() {
  drawSettings(); // H.264 stays shown until confirmed
  $("confirm-title").textContent = t.codecTitle;
  $("confirm-text").textContent = t.codecWarn;
  $("confirm-ok").textContent = t.codecOk;
  $("confirm-ok").onclick = () => { $("confirm-dialog").close(); saveSetting("codec", "h265"); };
  $("confirm-dialog").showModal();
}

// One change at a time, as the bridge writes them; the panel then shows what
// the camera shows, a refused change included. A control changed in one
// gesture (switch, list, slider) keeps the camera's value, busy, until then;
// one with an Apply button keeps what was entered and its button spins.
async function saveSetting(key, value) {
  const host = settingsHost, selector = `.setting[data-key="${key}"]`;
  $("settings-error").textContent = "";
  // The keyboard stays on the setting, through each redraw.
  const keyboard = $("settings").contains(document.activeElement);
  const redraw = () => { drawSettings(); if (keyboard) $("setting-" + key)?.focus(); };
  const row = $("settings").querySelector(selector);
  const apply = row && row.querySelector("form button, button.primary");
  if (!apply) redraw();
  setBusy(apply || $("settings").querySelector(selector), true);
  $("settings-status").textContent = t.saving;
  $("settings").inert = true;
  let problem = "";
  try {
    const shown = (await writeSetting(host, key, value)).cloud?.settings?.[key];
    // A shadow setting shows the value asked, pending until the camera applies
    // it; the others show the camera's, and only a plain one is compared.
    if (shown && (shown.pending || typeof value !== "object" && shown.value !== value)) problem = t.notApplied;
  } catch (e) {
    problem = e.message;
  }
  $("settings").inert = false;
  $("settings-status").textContent = "";
  if (settingsHost !== host) return render();
  $("settings-error").textContent = problem;
  redraw();
  render();
}

async function writeSetting(host, key, value) {
  const camera = await call("PUT", "/api/v1/cameras/" + host + "/cloud/settings/" + key, { value });
  cameras = cameras.map(other => other.host === host ? camera : other);
  return camera;
}

function openURLs(camera) {
  const local = ["127.0.0.1", "localhost", "[::1]"].includes(location.hostname);
  const credentials = rtspPassword && !local ? "netvue:" + rtspPassword + "@" : "";
  const base = "rtsp://" + credentials + location.hostname + ":" + rtspPort + "/" + camera.stream_name;
  const urls = camera.sub_stream ? [base, base + "_sd"] : [base];
  $("urls-sub").textContent = name(camera);
  $("urls").replaceChildren(...urls.map(url => {
    const line = element("div", undefined, "url");
    const field = element("input");
    field.readOnly = true;
    field.value = url;
    field.onfocus = () => field.select();
    // The clipboard API needs HTTPS or the loopback: on the LAN, the selection is copied.
    const copy = button(t.copy, "", async () => {
      field.select();
      try { await navigator.clipboard.writeText(url); } catch (e) { document.execCommand("copy"); }
      copy.textContent = t.copied;
    });
    line.append(field, copy);
    return line;
  }));
  $("urls-private").hidden = !credentials;
  $("urls-dialog").showModal();
}

function openLive(camera, quality) {
  if (live) clearTimeout(live.retry);
  live = { host: camera.host, quality, retry: null };
  $("live-title").textContent = name(camera);
  $("live-quality").hidden = !subStream(camera);
  for (const choice of $("live-quality").children) choice.setAttribute("aria-pressed", choice.dataset.quality === quality);
  $("live-status").textContent = t.liveOpening;
  $("live-video").src = "/api/v1/cameras/" + live.host + "/live.mp4?quality=" + quality + "&t=" + Date.now();
  if (!$("live-dialog").open) $("live-dialog").showModal();
}
function closeLive() {
  if (live) clearTimeout(live.retry);
  live = null;
  $("live-video").removeAttribute("src");
  $("live-video").load(); // ends the request, hence FFmpeg
  if ($("live-dialog").open) $("live-dialog").close();
}
async function liveLost() {
  if (!live) return;
  const lost = live;
  $("live-status").textContent = t.liveLost;
  // The video element does not say why. Beyond its number of live views, the
  // bridge answers 503 at once; any other answer is dropped after a second.
  const answer = await fetch($("live-video").src, { signal: AbortSignal.timeout(1000) }).catch(() => null);
  if (live !== lost) return;
  if (answer && answer.status === 503) $("live-status").textContent = t.liveFull;
  clearTimeout(lost.retry);
  lost.retry = setTimeout(() => {
    const camera = live && cameras.find(camera => camera.host === live.host);
    if (camera) openLive(camera, live.quality); else closeLive();
  }, 3000);
}
$("live-video").addEventListener("error", liveLost);
$("live-video").addEventListener("ended", liveLost);
// A live stream never holds the "enough data" the autoplay waits for: it starts at the first images.
$("live-video").addEventListener("canplay", () => { $("live-video").play().catch(() => {}); });
$("live-video").addEventListener("playing", () => { $("live-status").textContent = ""; });
$("live-dialog").addEventListener("close", () => { if (live) closeLive(); });
for (const choice of $("live-quality").children) choice.onclick = () => {
  const camera = live && cameras.find(camera => camera.host === live.host);
  if (camera && live.quality !== choice.dataset.quality) openLive(camera, choice.dataset.quality);
};
$("live-full").onclick = () => {
  const video = $("live-video");
  (video.requestFullscreen ? video.requestFullscreen() : Promise.resolve(video.webkitEnterFullscreen && video.webkitEnterFullscreen()))
    .catch(() => {});
};
for (const close of document.querySelectorAll("[data-close]")) close.onclick = () => close.closest("dialog").close();

function render() {
  // An open menu is not rebuilt under the pointer or the keyboard focus.
  if (menuCamera && cameras.some(camera => camera.host === menuCamera)) return;
  if (live && !cameras.some(camera => camera.host === live.host)) closeLive();
  if (menuCamera && !cameras.some(camera => camera.host === menuCamera)) closeMenu();
  // The menu lives in a card: it is kept aside while the cards are replaced.
  document.body.append($("menu"));
  $("cameras").replaceChildren(...cameras.map(card));
  $("empty").hidden = cameras.length > 0;
  $("open-add").hidden = cameras.length === 0;
  const online = cameras.filter(camera => level(camera)[0] === "ok").length;
  $("summary").textContent = cameras.length ? t.summary(cameras.length, online) : "";
}

async function refresh() {
  try {
    const status = await call("GET", "/api/v1/status");
    $("version").textContent = status.version;
    rtspPort = status.rtsp_port;
    cameras = status.cameras;
    accounts = status.accounts || [];
    if ($("cloud-dialog").open) drawAccounts();
    render();
    takeStills();
  } catch (e) { /* shown at the next answer */ }
}

// A still of each online camera once a minute, while the page is seen. One
// at a time: each one is a short FFmpeg process in the bridge, which takes
// them one by one.
function takeStills() {
  for (const host of stills.keys()) if (!cameras.some(camera => camera.host === host)) stills.delete(host);
  if (stillLoading || document.hidden || $("app").hidden) return;
  const camera = cameras.find(camera => level(camera)[0] === "ok"
    && Date.now() - ((stills.get(camera.host) || {}).asked || 0) >= 60000);
  if (!camera) return;
  const still = stills.get(camera.host) || {};
  still.asked = Date.now();
  stills.set(camera.host, still);
  stillLoading = true;
  const img = element("img", undefined, "still");
  img.alt = "";
  img.onload = img.onerror = event => {
    stillLoading = false;
    // A failed still keeps the previous one, with its time.
    if (event.type === "load" && stills.get(camera.host) === still) {
      [still.img, still.at] = [img, new Date()];
      render();
    }
    takeStills();
  };
  img.src = "/api/v1/cameras/" + camera.host + "/still.jpg?t=" + still.asked;
}

// An eye button after each password field shows what was typed.
for (const input of document.querySelectorAll('input[type="password"]')) {
  const box = element("div", undefined, "pw");
  input.replaceWith(box);
  const eye = button(undefined, "eye", () => {
    const visible = input.type === "password";
    input.type = visible ? "text" : "password";
    eye.setAttribute("aria-pressed", visible);
  });
  eye.setAttribute("aria-pressed", "false");
  eye.innerHTML = '<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true">'
    + '<path d="M2 12s3.6-7 10-7 10 7 10 7-3.6 7-10 7S2 12 2 12z"/><circle cx="12" cy="12" r="3"/><line class="slash" x1="3" y1="3" x2="21" y2="21"/></svg>';
  box.append(input, eye);
}
// Typed passwords are hidden again once a form is sent.
document.addEventListener("submit", () => {
  for (const eye of document.querySelectorAll('.eye[aria-pressed="true"]')) eye.click();
}, true);

setLanguage(localStorage.getItem("lang") || (navigator.language.toLowerCase().startsWith("fr") ? "fr" : "en"));
for (const choice of document.querySelectorAll("[data-lang]")) choice.onclick = () => {
  setLanguage(choice.dataset.lang);
  localStorage.setItem("lang", lang);
  render();
};
show();
