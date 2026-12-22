# openEcr

[![CI](https://github.com/dikshantdv/openEcr/actions/workflows/ci.yml/badge.svg)](https://github.com/dikshantdv/openEcr/actions/workflows/ci.yml)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

> **Alpha.** Tested locally on disk and on an S3-compatible server. Not yet tested against live
> Cloudflare R2, AWS S3 or a real SSO provider. Garbage collection deletes files from your storage,
> so don't keep your only copy of an image here yet. See [Limits](#limits).

openEcr is a private container registry you run on your own server, for teams who want the main
features of [Harbor](https://goharbor.io) without running something that size. It gives you projects,
users and roles, robot accounts, retention, garbage collection, vulnerability scanning and a web UI,
and it stores images on local disk, Cloudflare R2 or S3.

## Why openEcr instead of Harbor?

| | openEcr | Harbor |
|---|---|---|
| Memory | About 100 MiB, or 260 MiB with the vulnerability scanner (measured) | 4 GB minimum, 8 GB recommended ([requirements](https://goharbor.io/docs/main/install-config/installation-prereqs/)) |
| Database | SQLite, one file to back up | PostgreSQL and Redis |
| Parts to run | Gateway and registry; the scanner and Docker Hub cache are optional | Several services: core, portal, job service, registry, database, Redis, proxy |

The memory figures aren't a like-for-like benchmark: ours was measured on a small test
setup after light use, Harbor's is the server size its docs ask for. Expect more under load and while
Trivy is scanning.

**Choose Harbor instead** if you need replication, LDAP/AD, high availability or a mature project with
a large community. openEcr is alpha and runs as a single gateway.

## How it works

The storage engine is [Distribution](https://github.com/distribution/distribution) (`registry:3`),
run unmodified. Everything else is one Go binary, the gateway, in front of it.

```
docker / k3s / CI ──► Caddy (TLS) ──► gateway :8080 ──► Distribution ──► R2 / S3 / disk
                                       │ ▲  │  ▲               │
                         web UI + API ─┘ │  │  └─ events ──────┘
                                         │  ├──► pull-through caches (Distribution, proxy mode)
                          scanner ───────┘  └──► SQLite (users, projects, tags, scans, audit…)
                          (Trivy)
```

![Overview page](docs/overview.png)

## Features

| Area | What you get |
|---|---|
| Auth | Docker token auth; users (password, CLI secret, or OIDC SSO) and robot accounts with repo-glob permissions (`apps/**=pull,push`) |
| Onboarding | New users and password resets get a generated temporary password (shown once, valid 7 days). It must be replaced at first sign-in; until then the API and `docker login` refuse it |
| Projects & RBAC | Project = first path segment. Roles: admin, maintainer (pull/push/delete), developer (pull/push), guest (pull). Pushing needs an existing project |
| Retention | ECR-style keep rules: tag regex + keep newest N / pushed within / pulled within, per repo glob. Dry run. Signatures, SBOMs and platform images follow their image |
| Immutable tags | Regex rules; protected tags can't be overwritten or deleted, and retention keeps them |
| Garbage collection | **Non-blocking**: no read-only window. See below |
| Quotas | Per-project storage quota checked on manifest push (shared layers count once) |
| Vulnerability scanning | Trivy worker, scan on push and on demand; block pulls at a severity, or block unscanned images |
| Signatures | Per-project cosign public key; only pulls of signed images are allowed |
| Pull-through cache | A project can mirror Docker Hub (or any registry): `docker pull host/hub/redis:7` |
| Webhooks | `artifact.pushed/deleted/pulled`, `scan.completed/failed`, `quota.exceeded`; HMAC signed, retried with backoff |
| Audit log | Logins, pushes, deletes, policy denials and every admin change |
| Metrics | Prometheus `/metrics` on the internal port |
| Web UI | Projects, repositories, scan reports, members, policies, robots, users, retention, GC, webhooks, audit |

Not included: replication. Use `skopeo sync` or `regsync` for that.

## Quick start

Runs openEcr on one machine from the published images (amd64 and arm64). You need Docker with
Compose 2.23.1 or newer. There is nothing to clone or build:

```bash
mkdir openecr && cd openecr
curl -fsSLO https://raw.githubusercontent.com/dikshantdv/openEcr/main/deploy/quickstart/docker-compose.yml

# generate the secrets once and keep this file
cat > .env <<EOF
GW_TOKEN_SECRET=$(openssl rand -hex 32)
GW_INTERNAL_TOKEN=$(openssl rand -hex 24)
GW_ADMIN_PASSWORD=$(openssl rand -hex 12)
EOF
chmod 600 .env

docker compose up -d
grep GW_ADMIN_PASSWORD .env      # your admin password
```

Open <http://localhost:5050> and sign in as `admin`. The password in `.env` is only used to create
that first user, so changing it there later has no effect.

| Image | What it is |
|---|---|
| `ghcr.io/dikshantdv/openecr` | Gateway: registry endpoint, API and web UI |
| `ghcr.io/dikshantdv/openecr-scanner` | Vulnerability scan worker (Trivy) |

Tags are the full version (`0.1.0`), the minor version (`0.1`, which gets fixes) and `latest`. The
quick start uses `0.1`. To pick another version or port, set `OPENECR_VERSION` or `OPENECR_PORT` in
`.env`. To update, run `docker compose pull && docker compose up -d`.

The quick start listens on localhost only. To use openEcr from other machines, follow
[Production](#production-one-server-r2s3), which adds a domain and HTTPS.

## Push and pull images

Create a project and a robot, either in the UI or from the CLI:

```bash
docker compose exec gateway /openecr project create --name apps --quota 20GiB
docker compose exec gateway /openecr robot create --name ci --perm 'apps/**=pull,push'
```

```bash
echo "$ROBOT_SECRET" | docker login localhost:5050 -u ci --password-stdin
docker tag myapp localhost:5050/apps/myapp:v1
docker push localhost:5050/apps/myapp:v1
```

Pull through the Docker Hub cache by creating a proxy project (UI: New project → Pull-through
cache, or `project create --name hub --proxy-cache dockerhub`):

```bash
docker pull localhost:5050/hub/redis:7          # fetched from Docker Hub once, then cached
```

## Store images in R2 or S3

The quick start stores images on local disk. To use a bucket, change the storage settings and pass in
the bucket's keys; setting the keys alone doesn't switch storage.
[Production](#production-one-server-r2s3) is already set up for a bucket and only needs your values.

> Tested with a local S3-compatible server, not yet with live R2 or AWS S3. Try a push, a
> pull and a garbage collection dry run
> (`docker compose exec gateway /openecr gc --dry-run`) before you rely on it.

1. Create a private bucket and an access key that can read, write, list and delete objects in that
   bucket only. On R2, that is an API token with **Object Read & Write**.

2. Add the keys to `.env`:

   ```bash
   REGISTRY_STORAGE_S3_ACCESSKEY=...
   REGISTRY_STORAGE_S3_SECRETKEY=...
   ```

3. In `docker-compose.yml`, pass them to both the `gateway` and `registry` services. The gateway needs
   them for garbage collection:

   ```yaml
   environment:
     REGISTRY_STORAGE_S3_ACCESSKEY: ${REGISTRY_STORAGE_S3_ACCESSKEY}
     REGISTRY_STORAGE_S3_SECRETKEY: ${REGISTRY_STORAGE_S3_SECRETKEY}
   ```

4. In the `registry` config at the bottom of the same file, replace the whole `storage` section. Leave
   `cache-dockerhub` on disk:

   ```yaml
   storage:
     s3:
       region: auto                # R2: auto; AWS: your region
       regionendpoint: https://ACCOUNT_ID.r2.cloudflarestorage.com   # remove for AWS
       bucket: my-bucket
       rootdirectory: /            # or a prefix if the bucket is shared
       forcepathstyle: true        # R2 and MinIO; false for AWS
       secure: true
       chunksize: 10485760
       multipartcopythresholdsize: 33554432
     delete:
       enabled: true
     redirect:
       disable: false              # layers download straight from the bucket
   ```

5. Run `docker compose up -d`.

**Other S3-compatible storage** (MinIO and others) works if it supports multipart uploads,
`ListMultipartUploads`, `CopyObject` and `UploadPartCopy`. Some smaller S3 gateways lack these, and
pushes then fail or store empty files.

**On Coolify**, every environment variable is passed to every container, and the `REGISTRY_STORAGE_S3_*`
names stop the Docker Hub cache from starting. Save the keys under other names, such as
`OPENECR_S3_ACCESS_KEY`, and map them in the `environment` of `gateway` and `registry` only.

If your setup keeps separate config files for the gateway and the registry, both must have the same
`storage` section. Images already on disk are not moved: push them again, or copy them with a tool
such as `skopeo`.

## Garbage collection without downtime

Distribution's own `garbage-collect` needs the registry read-only. Here GC runs while pushes
and pulls continue:

1. **Mark.** Walk storage and collect every blob referenced by any manifest.
2. **Candidates.** Blobs not referenced and older than the safety window (`GW_GC_SAFETY_WINDOW`,
   default 2h) are recorded as `deleting`. From then on the gateway answers *blob unknown* for
   them, so a client that needs one uploads it again. That upload **rescues** the blob, and a
   manifest that refers to a candidate is refused.
3. **Grace.** Wait `GW_GC_GRACE` (default 2m), then mark again, which catches anything pushed
   in the meantime.
4. **Sweep.** For each candidate that is still unreferenced: claim it, remove its repository
   links, then delete its data.

It runs daily after retention, or on demand from the UI or with `openecr gc [--dry-run]`.
Storage is the source of truth: `openecr reconcile` rebuilds the metadata database from it.

## Retention example

Keep the 10 newest `v1.2.3` tags, anything pushed or pulled in the last two weeks, and
`latest`. Delete untagged images after 7 days:

```bash
openecr retention add --name apps --repos 'apps/**' --untagged-grace 7d \
  --rules '[{"tag_regex":"^v\\d+\\.\\d+\\.\\d+$","keep_last":10},
            {"tag_regex":".*","pushed_within":"14d","pulled_within":"14d"},
            {"tag_regex":"^latest$"}]'
openecr retention run --dry-run
```

For each repository, the policy with the lowest id that matches is applied.

## Production (one server, R2/S3)

`deploy/prod/` has a compose file with Caddy (automatic TLS), Distribution on R2/S3 with
layer redirects, a Docker Hub cache, the gateway and the scanner:

```bash
git clone https://github.com/dikshantdv/openEcr.git && cd openEcr/deploy/prod
cp .env.example .env && chmod 600 .env    # fill in host, secrets, bucket keys
# edit registry.yml: bucket, regionendpoint (R2: https://<account>.r2.cloudflarestorage.com)
docker compose up -d --no-build
```

This uses the published images. To pin a version, set `GATEWAY_IMAGE` and `SCANNER_IMAGE` in `.env`.
To build from source instead, use `--build` in place of `--no-build`.

- The storage settings are explained in [Store images in R2 or S3](#store-images-in-r2-or-s3).
- With `redirect.disable: false`, layer downloads go straight to the bucket via presigned URLs,
  so the server only proxies manifests and uploads.
- Back up the `gateway-data` volume, which holds the SQLite database. If it is lost, `reconcile`
  restores images and tags from storage. Users, projects and policies are only in the database.
- Port 8081 (events, scanner, `/metrics`) must stay on the internal network.
- k3s: create an image pull secret with a robot's name and secret.

## Configuration

Most settings have a page in the web UI, under **Lifecycle**, **Security**, **Integrations** and
**Administration**: GC schedule and safety window, retention schedule, scan on push, single sign-on,
proxy caches, and session/token lifetimes. Changes there apply at once, without a restart.

The environment variables below set the starting values. Once a section is saved in the UI it is
stored in the database and wins over the environment; **Reset** on that card goes back to the
environment values. Only the wiring (URLs, secrets, database, Distribution config) is environment-only.

| Variable | Default | |
|---|---|---|
| `GW_PUBLIC_URL` | `http://localhost:5050` | External URL (sets the token realm, OIDC redirect, secure cookies) |
| `GW_UPSTREAM_URL` | `http://localhost:5000` | Distribution |
| `GW_DB_PATH` | `registry.db` | SQLite file |
| `GW_TOKEN_SECRET` | required | ≥32 bytes, signs registry tokens and OIDC state |
| `GW_INTERNAL_TOKEN` | required | ≥16 chars; Distribution notifications and the scanner use it |
| `GW_ADMIN_PASSWORD` | | Creates `admin` on first start |
| `GW_REGISTRY_CONFIG` | | Distribution's config file, so GC and reconcile can reach storage. Needed unless `GW_GC_INTERVAL=0` |
| `REGISTRY_STORAGE_S3_ACCESSKEY` / `_SECRETKEY` | | Bucket keys, set on both the gateway and Distribution. See [Store images in R2 or S3](#store-images-in-r2-or-s3) |
| `GW_GC_INTERVAL` / `GW_GC_SAFETY_WINDOW` / `GW_GC_GRACE` | `24h` / `2h` / `2m` | Starting values; UI: Garbage collection |
| `GW_RETENTION_INTERVAL` | `24h` | `0` disables scheduled retention |
| `GW_SCAN_ON_PUSH` | `false` | Queue a Trivy scan for every pushed image |
| `GW_PROXY_CACHES` | | `dockerhub=http://cache-dockerhub:5000\|library ghcr=http://cache-ghcr:5000` |
| `GW_OIDC_ISSUER` / `_CLIENT_ID` / `_CLIENT_SECRET` | | SSO; callback is `$GW_PUBLIC_URL/api/v1/auth/oidc/callback` |
| `GW_OIDC_ADMIN_EMAILS` | | Comma list of verified emails that become admins |
| `GW_TOKEN_TTL` / `GW_SESSION_TTL` | `5m` / `12h` | |

The scanner (`openecr scanner`, image target `scanner`) reads `GW_INTERNAL_TOKEN`,
`GW_GATEWAY_INTERNAL_URL` and `GW_SCANNER_REGISTRY` (the internal Distribution address).

## Limits

- **Signatures:** only key-based cosign signatures stored with the tag scheme
  (`sha256-<digest>.sig`, what `cosign sign --key` writes by default) are checked. Keyless
  (Fulcio/Rekor) and the newer bundle/referrers format are not verified yet.
- **Pull policies** (vulnerabilities, unscanned, signatures) apply to manifest GETs. HEAD
  requests that only resolve a digest are allowed, as in Harbor, so tools like cosign can still
  find the image to sign. A node that already has the image cached can keep running it.
- **Quotas** are checked when a manifest is pushed. Layers are uploaded before that, so an
  over-quota push leaves orphan layers, which GC removes later.
- **R2/S3:** push, pull, retention and garbage collection were tested on a local S3-compatible server
  (SeaweedFS) with redirects off. Live R2 and AWS S3, and downloads redirected to the bucket, are not
  tested yet.
- **SSO offboarding:** removing someone at the identity provider doesn't end their session or
  revoke their CLI secret. Disable the user in openEcr as well.
- **OIDC** has been tested with unit tests and configuration only, not against a live identity
  provider.
- Multi-arch images were tested in unit tests (index children follow their index in retention,
  GC and policies). Docker Desktop pushes only the local platform, so the end-to-end runs used
  single-platform images.

## Development

To run openEcr from source you need Docker with Compose. Go 1.27+ and Node 22 are needed only to
build or test outside Docker.

```bash
git clone https://github.com/dikshantdv/openEcr.git && cd openEcr
make up            # builds and starts everything on http://localhost:5050
```

Sign in as `admin` / `dev-admin-password`. This setup is for development only.

```bash
make test          # Go tests (store, gateway policies, retention planner, GC on real storage, cosign, API)
make vet           # go vet + TypeScript typecheck
make ui            # build the web UI into internal/webui/dist (embedded in the binary)
cd web && npm run dev   # UI dev server on :5173, proxying the API to :5050
```

See [CONTRIBUTING.md](CONTRIBUTING.md) to get started and [SECURITY.md](SECURITY.md) to report a
vulnerability.

## License

[Apache-2.0](LICENSE). Third-party licenses are in [THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES).
openEcr is an independent project and is not affiliated with Amazon Web Services or
the Harbor project.
