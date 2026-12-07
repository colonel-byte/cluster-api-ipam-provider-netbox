# Disposable NetBox for integration testing

Each `<version>/compose.yaml` starts a real NetBox at that version (plus its PostgreSQL and Valkey backends, shared via [`compose.common.yaml`](compose.common.yaml)), for testing the provider against the versions it claims to support. State is deliberately ephemeral - no volumes - so every `up` starts from a clean database and `down` leaves nothing behind.

```sh
docker compose -f test/netbox/v4.7/compose.yaml up --wait
# ... run tests against http://localhost:8080 ...
docker compose -f test/netbox/v4.7/compose.yaml down
```

`--wait` blocks until the healthcheck passes; first boot runs database migrations and takes a few minutes. The host port defaults to 8080 and is settable with `NETBOX_PORT`, so two versions can run side by side.

A `tls` service (Caddy) also terminates TLS in front of NetBox at `https://localhost:8443` (settable with `NETBOX_TLS_PORT`), using a self-signed internal CA, for exercising the client's custom-CA path. Copy the CA to trust out of the container:

```sh
docker compose -f test/netbox/v4.7/compose.yaml cp tls:/data/caddy/pki/authorities/local/root.crt ca.crt
```

## Supported versions

The supported minor lines are the version directories themselves: [`v4.2/`](v4.2/), [`v4.3/`](v4.3/), [`v4.4/`](v4.4/), [`v4.5/`](v4.5/), [`v4.6/`](v4.6/), [`v4.7/`](v4.7/).

Each directory names a supported minor line; the tag inside its `compose.yaml` carries the exact patch version, pinned to a digest, so a given checkout always runs the exact same bytes. The split in ownership: which minor lines exist is a decision about what the provider supports, while staying current within a line is Renovate's job - a `# renovate: datasource=docker versioning=regex:...` comment above each `image:` line (read by a custom manager in `.github/renovate.json5`, which also hands this image off from the docker-compose manager) makes tags outside that line invalid versions, so Renovate moves each file along its own line (`v4.7.6@sha256:...` to `v4.7.7@sha256:...`) and never across lines. The bump procedure: when a new NetBox minor releases, copy the newest version directory, change the tag, digest, and the minor in the `versioning=` comment in its `compose.yaml`, and add it to the list above and any CI matrix; drop a directory only when support for that version is deliberately ended. The `postgres`, `valkey`, and `caddy` images in `compose.common.yaml` are ordinary pins, owned by Renovate's `docker-compose` manager.

## Credentials

The superuser is `admin` / `admin`. The API credential depends on the version, because NetBox 4.5 moved from classic tokens to "v2" tokens (a key + token pair under the `Bearer` scheme):

| Versions         | Authorization header                                               |
| ---------------- | ------------------------------------------------------------------ |
| v4.2, v4.3, v4.4 | `Token 0123456789abcdef0123456789abcdef01234567`                   |
| v4.5 and later   | `Bearer nbt_testtesttest.0123456789abcdef0123456789abcdef01234567` |

The provider's NetBox client supports both - set its `AuthScheme` to `Token` or `Bearer` accordingly. On the v2-token versions, v4.6+ images provision the token from `SUPERUSER_API_TOKEN`/`SUPERUSER_API_KEY`; the v4.5 image ignores the key, so its version file adds the `token-seed` one-shot from `compose.common.yaml` to create the same token deterministically. These are hard-coded, published test credentials for a throwaway local container - never reuse them anywhere real.

## Running the integration tests

The client integration tests in `internal/netbox/integration_test.go` run against whichever stack is up, selected by environment; they skip silently without `NETBOX_TEST_URL`, so `go test -short ./...` is unaffected.

```sh
docker compose -f test/netbox/v4.7/compose.yaml up --wait
NETBOX_TEST_URL=http://localhost:8080 \
NETBOX_TEST_TOKEN=nbt_testtesttest.0123456789abcdef0123456789abcdef01234567 \
NETBOX_TEST_AUTH_SCHEME=Bearer \
  go test -run TestIntegration -count=1 ./internal/netbox/
docker compose -f test/netbox/v4.7/compose.yaml down
```

For v4.2-v4.4 use `NETBOX_TEST_AUTH_SCHEME=Token` and the classic token from the table above. To run through the TLS proxy instead - which is what `test:integration` does - use `NETBOX_TEST_URL=https://localhost:8443` and point `NETBOX_TEST_CA_FILE` at the copied-out `root.crt`. The tests stage their own prerequisites (the `capi_claim_uid` custom field and dedicated TEST-NET prefixes) through the API and clean up the prefixes afterwards, so a stack can be reused across runs.

## Running the end-to-end tests

The controller end-to-end test in `internal/controller/e2e_test.go` runs the real controllers (under envtest) against whichever stack is up, selected by the same `NETBOX_TEST_*` variables: a pool resolves a live prefix, a claim allocates a real NetBox IP, and deleting the claim releases it. It additionally needs envtest binaries (`KUBEBUILDER_ASSETS`, staged via `make setup-envtest`). It allocates under TEST-NET-2 (`198.51.100.0/24`) so it can share a stack with the client integration tests above.

```sh
go run ./magefiles/core test:e2e              # every stack, one at a time
go run ./magefiles/core test:e2eVersion v4.7  # a single stack
```

Or by hand, with a stack already up: `go test -run TestE2E -count=1 ./internal/controller/` with the `NETBOX_TEST_*` variables set as above.

## Pre-seeded data

An `ip-seed` one-shot in every version file reserves ten IP addresses under TEST-NET-3 (`203.0.113.1/24` - `203.0.113.10/24`) on first boot, so each stack looks like a brownfield NetBox that already holds addresses unrelated to the tests. That is the condition under which a silently-ignored `cf_*` filter returns someone else's IPs, and tests rely on it being present. The tests themselves allocate under TEST-NET-1 (integration) and TEST-NET-2 (e2e), so the seeded addresses never collide with them.

## What the compose files do not do

They do not create the `capi_claim_uid` custom field, tags, or test prefixes. Those are the NetBox-side prerequisites an admin stages in production, and tests should stage them the same way - through the API, against the documented procedure - so the tests also prove the procedure. The seeded TEST-NET-3 addresses above are background data, not a prerequisite.
