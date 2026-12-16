# Security policy

## Supported versions

Only the latest release (image `latest`, latest version offered by the
Marketplace and the Home Assistant OS app) receives security fixes.

## Reporting a vulnerability

Report it privately, never in a public issue: on GitHub, **Security →
Report a vulnerability**
([new private advisory](https://github.com/mtx26/netvue-bridge/security/advisories/new)).
Describe the affected version, the installation path and how to reproduce,
with device IDs, serial numbers, keys, tokens, MAC and IP addresses masked.

Scope: the bridge and its image, the Home Assistant integration, the HA OS
app and the deployment files. The Netvue LAN protocol is not encrypted and a
camera gives its local key to any device on its network
([Network and security](docs/network-and-security.md#cameras-and-container)):
a limit of the cameras that this project cannot fix.
