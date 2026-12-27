# Berth

Berth deploys trusted Docker Compose projects from GitHub to your own server, each on its own HTTPS hostname.

**Berth is unfinished.** It runs the code it deploys with root access to the server, so use it only with code you trust.

`SPEC.md` describes what version 1 will do.

## Firewall

Berth does not set up a firewall on the server. Use your provider's firewall instead, such as a DigitalOcean Cloud Firewall, and attach it when you create the server.

Allow these inbound ports and nothing else:

| Port | For |
| --- | --- |
| TCP 80 and 443 | Visitors and Let's Encrypt |
| TCP 22 | SSH, until WireGuard is set up |

WireGuard is not built yet. Once it is, its UDP port replaces TCP 22, and SSH is reachable only through the VPN.

Don't add UFW on top. Docker publishes container ports past UFW, so it would not protect them, and every port would have to be opened in two places.
