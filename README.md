# cluster-api-ipam-provider-netbox

[![Latest Release](https://img.shields.io/github/v/release/colonel-byte/cluster-api-ipam-provider-netbox)](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/releases)
[![Build Status](https://img.shields.io/github/actions/workflow/status/colonel-byte/cluster-api-ipam-provider-netbox/release.yaml)](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/actions/workflows/release.yaml)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/colonel-byte/cluster-api-ipam-provider-netbox/badge)](https://securityscorecards.dev/viewer/?uri=github.com/colonel-byte/cluster-api-ipam-provider-netbox)

A [Cluster API](https://cluster-api.sigs.k8s.io/) IPAM provider backed by [NetBox](https://netbox.dev/). It satisfies CAPI's IPAM contract (`ipam.cluster.x-k8s.io`): infrastructure providers create `IPAddressClaim`s against a `NetBoxIPPool` or `GlobalNetBoxIPPool`, and this controller allocates the address atomically from a NetBox Prefix, writes the claim's identity back into NetBox for idempotency, and releases the address when the claim is deleted. NetBox stays the source of truth for every address a cluster holds.

It is built for air-gapped and offline networks: the module is fully vendored, the release builds with `GOPROXY=off`, and the controller needs to reach only the Kubernetes API server and the NetBox API.

## Status

Early development, pre-1.0: the API types are `v1alpha1` and may change between minor releases. The provider works end to end - pool resolution, atomic allocation, idempotent crash recovery, drift correction, per-claim annotations, Prometheus metrics, and release - against a NetBox Prefix or IP Range.

## How it works

Two reconciliation loops:

1. **Pool reconciler** (`NetBoxIPPool`, namespaced; `GlobalNetBoxIPPool`, cluster-scoped): validates NetBox credentials, resolves the target NetBox Prefix or IP Range, resolves the gateway, and reports capacity and health in `.status`.
2. **Claim reconciler**: watches CAPI `IPAddressClaim`s referencing NetBox pools, reserves the next available IP via NetBox's atomic `available-ips` endpoint, creates the Kubernetes `IPAddress`, corrects out-of-band NetBox edits to the IP's managed fields (status, DNS name, description, tags) on later reconciles, and deletes (or deprecates) the NetBox IP when the claim goes away. A `capi_claim_uid` custom field on the NetBox IP makes allocation idempotent across controller restarts.

### NetBox prerequisites

- A service-account API token with `view` on `ipam.prefix` (and `ipam.iprange` for range-backed pools) and `view`/`add`/`change`/`delete` on `ipam.ipaddress`.
- A `capi_claim_uid` custom field (type Text) on **IPAM > IP address**, created ahead of time.

## Installation

For air-gapped clusters, a [Zarf](https://zarf.dev/) package definition ships at the repository root; it carries the controller image and the `config/default` kustomization, and every release publishes it signed at `ghcr.io/colonel-byte/zarf/cluster-api-ipam-provider-netbox`:

```sh
go run ./magefiles/core release:zarfPackage
zarf package deploy out/zarf-package-cluster-api-ipam-provider-netbox-*.tar.zst --components=ipam-provider --confirm
```

Its optional `rancher-turtle-artifacts` and `sig-operator-artifacts` components pre-render the install for Rancher Turtles and the plain Cluster API Operator respectively; both can also install from the OCI artifact each release publishes at `ghcr.io/colonel-byte/turtle/ipam-netbox` - see [the Rancher Turtles guide](docs/guides/rancher-turtles.md) and [the Cluster API Operator guide](docs/guides/sig-operator.md).

On a connected cluster, `make deploy IMG=ghcr.io/colonel-byte/cluster-api-ipam-provider-netbox-controller:<tag>` applies the same kustomization.

Each [release](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/releases) also publishes `ipam-components.yaml` and `metadata.yaml`, so clusterctl can install it as an IPAM provider once registered in `~/.cluster-api/clusterctl.yaml`:

```yaml
providers:
  - name: netbox
    type: IPAMProvider
    url: https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/releases/latest/ipam-components.yaml
```

```sh
clusterctl init --ipam netbox
```

## Usage

Create a Secret holding the NetBox API token, a pool pointing at a NetBox Prefix, and let an infrastructure provider (or you) create `IPAddressClaim`s against it:

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: netbox-api-credentials
stringData:
  token: "<netbox-api-token>"
  # ca.crt: optional PEM bundle for a private CA
---
# yaml-language-server: $schema=https://raw.githubusercontent.com/colonel-byte/cluster-api-ipam-provider-netbox/main/schema/netboxippools.netbox.ipam.colonel-byte.dev_v1alpha1.json
apiVersion: netbox.ipam.colonel-byte.dev/v1alpha1
kind: NetBoxIPPool
metadata:
  name: workload-pool
spec:
  netbox:
    url: https://netbox.example.com
    credentialsSecretRef:
      name: netbox-api-credentials
  selector:
    prefix: 10.20.0.0/24 # or ipRangeID: <id> to allocate from a NetBox IP Range
    vrf: prod
  gateway:
    fromCustomField: gateway
  allocation:
    tags:
      - cluster-api
    releaseAction: delete # or "deprecate" to keep released IPs in NetBox
    # Optional Go template for dns_name on claims without the
    # ipam.netbox.io/dns-name annotation. .Hostname is the claim's first
    # owner reference name (the machine/VM), falling back to the claim name;
    # .ClaimName and .ClaimNamespace are also available.
    dnsNameTemplate: "{{ .Hostname }}.cluster.example.com"
---
apiVersion: ipam.cluster.x-k8s.io/v1beta2
kind: IPAddressClaim
metadata:
  name: my-machine-ip
spec:
  poolRef:
    apiGroup: netbox.ipam.colonel-byte.dev
    kind: NetBoxIPPool
    name: workload-pool
```

Each pool CRD's validation schema is also extracted as plain JSON Schema under [`schema/`](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/tree/main/schema), which is what the `# yaml-language-server: $schema=...` comment above points at - keep it on the pool document to get completion and validation in an editor running the YAML language server.

The controller reserves the next available IP in the prefix, records the claim's UID in the `capi_claim_uid` custom field, and answers the claim with an `IPAddress` carrying the address, prefix length, and gateway. That value is also kept on the `IPAddress`, in the `ipam.netbox.io/allocation-id` annotation, so a claim re-created under a new UID - by `clusterctl move` or a restore from backup - keeps its NetBox IP; see [the clusterctl move guide](docs/guides/clusterctl-move.md) for what a move needs staged. `GlobalNetBoxIPPool` is the cluster-scoped variant; its `credentialsSecretRef` must name an explicit `namespace`. A namespaced `NetBoxIPPool` may only reference Secrets and ConfigMaps in its own namespace.

A private CA can also live outside the credentials Secret: `spec.netbox.tls.authority` references a Secret or ConfigMap holding the PEM bundle under the key `ca.crt`, and takes precedence over a `ca.crt` key in the credentials Secret. Like `credentialsSecretRef`, the reference on a `GlobalNetBoxIPPool` must name an explicit `namespace`.

```yaml
spec:
  netbox:
    url: https://netbox.example.com
    credentialsSecretRef:
      name: netbox-api-credentials
    tls:
      authority:
        kind: ConfigMap # or Secret, the default
        name: private-ca
```

### Per-claim annotations

Annotations on an `IPAddressClaim` override what is written to its NetBox IP, without needing a pool per shape. Changing one on a live claim updates the NetBox IP on the next reconcile.

| Annotation                   | Effect on the NetBox IP                                                                                    |
| ---------------------------- | ---------------------------------------------------------------------------------------------------------- |
| `ipam.netbox.io/dns-name`    | Sets `dns_name`, overriding the pool's `allocation.dnsNameTemplate`                                        |
| `ipam.netbox.io/description` | Overrides the default `cluster-api claim <ns>/<name>` description                                          |
| `ipam.netbox.io/status`      | Overrides the pool's allocation status; `active` or `reserved`                                             |
| `ipam.netbox.io/ip-address`  | Requests this specific IP (inside the pool's prefix) instead of next-available; applies at allocation only |

## Observability

The manager's metrics endpoint (see the `--metrics-bind-address` flag) additionally serves `netbox_api_requests_total` (NetBox API responses, by HTTP method and status code) and `ip_allocations_total` (allocation attempts, by `allocated`/`failed` outcome).

## Development

Build and generation run through [mage](https://magefile.org/); plain Go commands work for everything else. Exclude `./magefiles/...` from bare `go build`/`go vet` - it needs mage's build tag.

```sh
go run ./magefiles/core -l                  # list every target
go run ./magefiles/core generate:document   # regenerate docs/index.md, docs/security.md, docs/SUMMARY.md
go run ./magefiles/core dev:vendor          # go mod tidy, then go mod vendor
go run ./magefiles/core dev:verifyVendor    # go mod verify, then a GOPROXY=off build
```

Unit tests run with `go test -short ./...`. The controller integration suite uses [envtest](https://book.kubebuilder.io/reference/envtest) and needs its binaries staged once:

```sh
KUBEBUILDER_ASSETS=$(go run sigs.k8s.io/controller-runtime/tools/setup-envtest@v0.25.0 use -p path) \
  go test ./internal/controller/
```

The build is vendored and offline by requirement: `vendor/` is committed, and a change to the dependency graph is not finished until `vendor/` is rewritten in the same change. `.github/workflows/check-go-mod.yaml` enforces it.

Documentation is an [mdBook](https://rust-lang.github.io/mdBook/) published from `docs/` to [colonel-byte.github.io/cluster-api-ipam-provider-netbox](https://colonel-byte.github.io/cluster-api-ipam-provider-netbox). `docs/index.md`, `docs/security.md`, and `docs/SUMMARY.md` are generated - edit `README.md` or `.github/SECURITY.md` and run `generate:document`.
