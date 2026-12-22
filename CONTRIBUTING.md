# Contributing

Bug reports, ideas and pull requests are welcome. For a large change, open an issue first so we
can agree on the approach.

## Setup

You need Docker, Go (the version in `go.mod`) and Node 22.

```bash
make up                 # full stack on http://localhost:5050, admin / dev-admin-password
cd web && npm install && npm run dev    # UI on :5173 with live reload, API from :5050
```

## Before you open a pull request

```bash
gofmt -w cmd internal
make test
make vet
```

- Add a test for a bug fix or new behaviour. Tests sit next to the code they cover.
- Database changes go in a new numbered file in `internal/store/migrations`. Never edit one that
  has already been released.
- After adding or updating a dependency, run `make notices`.

## Where things are

| Path | What it does |
|---|---|
| `cmd/openecr` | Command line and startup |
| `internal/gateway` | Registry API proxy, access checks, pull and push policies |
| `internal/api` | Web UI API, login, OIDC |
| `internal/auth` | Users, robots, scopes, registry tokens |
| `internal/gc`, `internal/retention` | Garbage collection and retention |
| `internal/scan`, `internal/cosign` | Trivy scans and signature checks |
| `internal/store` | SQLite and migrations |
| `web` | React UI, embedded in the binary |

Contributions are accepted under the project's [Apache-2.0 license](LICENSE).
