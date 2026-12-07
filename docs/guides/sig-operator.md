# Installing the provider with the Cluster API Operator

The [Cluster API Operator](https://cluster-api-operator.sigs.k8s.io) is the sig-maintained operator that [Rancher Turtles](rancher-turtles.md) wraps, and it installs providers the same way Turtles does - declare an object, the operator fetches and applies the components. This guide is for clusters running the operator on its own, without Turtles; everything else about the provider - the CRDs, the controller, the flags - is the same install however the components arrive.

## Declare the provider

Where Turtles has one `CAPIProvider` kind with a `spec.type`, the operator has a kind per type, in its own API group. The namespace is not created for you, and the operator installs the provider into the namespace of the object that asked for it - using the one this repository's manifests already name keeps log commands portable:

```sh
kubectl create namespace cluster-api-ipam-provider-netbox-system
```

<!-- x-release-please-start-version -->
```yaml
apiVersion: operator.cluster.x-k8s.io/v1alpha2
kind: IPAMProvider
metadata:
  name: netbox
  namespace: cluster-api-ipam-provider-netbox-system
spec:
  version: v0.1.1
  fetchConfig:
    url: https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/releases
```
<!-- x-release-please-end-version -->

Three things differ from the Turtles object, and they are the things to get right:

- **`metadata.name` is the provider name.** There is no `spec.name` to fall back to: the operator resolves the provider from the object's own name, so it is called `netbox`, not `ipam-netbox`.
- **There is no `spec.type`.** The kind carries it.
- **`fetchConfig` is not optional for this provider.** The operator's built-in provider list is clusterctl's, and netbox is not in it; an object without a `fetchConfig` asks the operator to look the provider up there and fails. Turtles' `ClusterctlConfig` central registry has no operator equivalent - the object carries its own `fetchConfig`.

As with Turtles, `spec.version` must be semver with a leading `v`, and it names the release tag the operator reads - including the `metadata.yaml` beside the components that carries the contract version.

## Air-gapped

All three air-gapped routes in the [Turtles guide](rancher-turtles.md) work identically here, because they are the operator's own mechanisms - Turtles only passes them through. The ConfigMap commands, the label, the OCI artifact at `ghcr.io/colonel-byte/turtle/ipam-netbox`, the image-override `configSecret`, and every caveat listed there apply unchanged; only the object they attach to is the one above.

- **From a ConfigMap**: build the labeled ConfigMap exactly as [Air-gapped, from ConfigMaps](rancher-turtles.md#air-gapped-from-configmaps) shows, and give the object the selector instead of the URL:

  ```yaml
    fetchConfig:
      selector:
        matchLabels:
          provider-components: ipam-netbox
  ```

- **From a registry**: mirror the release's OCI artifact as [Air-gapped, from a registry](rancher-turtles.md#air-gapped-from-a-registry) shows, and point `fetchConfig.oci` at the mirror.

### Or let the Zarf package carry it

The ConfigMap and the object above are pre-rendered into the air-gapped Zarf package as its `sig-operator-artifacts` component - the operator-flavoured twin of `rancher-turtle-artifacts`, carrying the same ConfigMap with an `IPAMProvider` object in place of the `CAPIProvider` wrapper:

<!-- x-release-please-start-version -->
```sh
zarf package deploy zarf-package-cluster-api-ipam-provider-netbox-amd64-0.1.1.tar.zst \
  --components sig-operator-artifacts
```
<!-- x-release-please-end-version -->

The same three notes as the Turtles component: it is optional so it has to be named, the operator's CRDs have to be on the cluster first, and it is built at the version `zarf.yaml` pins. Deploy it **or** `rancher-turtle-artifacts`, never both - they install the same ConfigMap, and the second Helm release Zarf generates would fight the first over ownership of it.

## Check it came up

```sh
kubectl get ipamproviders --all-namespaces
```

The row reaches `True` under `READY` with the release tag as `INSTALLEDVERSION`. A row that stays not-ready is the operator failing to fetch or apply the components, and its reason is in the operator controller's log rather than on the object.

## What this does not solve

The [same section of the Turtles guide](rancher-turtles.md#what-this-does-not-solve) carries over whole: the operator and `clusterctl` are two ways to install the same component manifest, and installing with one leaves the other unaware. A provider installed by the plain Zarf component or `clusterctl` shows nothing under `kubectl get ipamproviders` - deploy the next package to upgrade it, or delete it and declare the object above to hand it over.
