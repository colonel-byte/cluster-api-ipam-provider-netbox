# NetBox Integration

[`.github/workflows/netbox-integration.yaml`](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/blob/main/.github/workflows/netbox-integration.yaml) runs the client integration tests in `internal/netbox/integration_test.go` against a real NetBox, one job per versioned compose stack under `test/netbox/`. It is the check that the provider's NetBox contract - resolve prefix, allocate, find by claim UID, release - actually holds on every NetBox version the project claims to support, which the unit tests' recorded responses cannot prove.

## How it runs

A `discover` job lists the `test/netbox/v*/` directories and emits them as the matrix, so adding or removing a version stack changes the matrix without touching the workflow. Each matrix job then runs `go run ./magefiles/core test:integrationVersion <version>`, which boots that stack with `docker compose up --wait`, runs `go test -run TestIntegration ./internal/netbox/` with the stack's credentials, and tears the stack down. `fail-fast` is off so one version's failure still reports the others.

## When it runs

Only on pull requests touching `api/`, `internal/`, `test/netbox/`, `magefiles/`, or the workflow itself, plus manual dispatch. Each job sits through image pulls and NetBox database migrations - minutes per version - so it does not run on every pull request the way the lint and vendor checks do.
