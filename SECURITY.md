# Security policy

openEcr is alpha software. Security fixes go into the latest release only.

## Reporting a vulnerability

Please don't open a public issue. Use GitHub's private form instead:
<https://github.com/dikshantdv/openEcr/security/advisories/new>

Include the version, your setup and the steps to reproduce. Leave out real credentials.

## Running it safely

- `docker-compose.yml` in the repository root is for local development. Its passwords and tokens
  are public, and it listens on localhost only. Use `deploy/prod` for a server.
- Never expose port 8081. It serves events, the scanner API and metrics.
- Removing someone at your identity provider doesn't end their openEcr session or revoke their
  CLI secret. Disable the user in openEcr as well.
