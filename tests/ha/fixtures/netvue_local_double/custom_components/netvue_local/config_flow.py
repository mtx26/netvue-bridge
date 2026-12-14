from homeassistant.config_entries import ConfigFlow


class NetvueLocalFlow(ConfigFlow, domain="netvue_local"):
    VERSION = 2
    MINOR_VERSION = 2
