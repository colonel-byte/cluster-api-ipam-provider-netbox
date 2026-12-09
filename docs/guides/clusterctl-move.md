# Moving a management cluster with `clusterctl move`

`clusterctl move` re-creates the Cluster API objects of a namespace in a target management cluster and deletes them from the source. This guide covers what this provider needs for its pools, claims, and addresses to arrive intact and still be tied to their NetBox IPs. The NetBox side needs nothing: the move never calls NetBox, and no IP is released or re-allocated by it.

## What moves, and what does not

| Object                                           | Moved | Why                                                                                          |
| ------------------------------------------------ | ----- | -------------------------------------------------------------------------------------------- |
| `IPAddressClaim`, `IPAddress`                    | Yes   | They are owned, through the machine that made the claim, by the `Cluster` being moved        |
| `NetBoxIPPool`                                   | Yes   | Its CRD carries the `clusterctl.cluster.x-k8s.io/move` label                                 |
| `GlobalNetBoxIPPool`                             | Copy  | Cluster-scoped: created in the target if absent, skipped if present, never deleted at source |
| The credentials Secret, a `tls.authority` object | No    | Nothing owns them. Stage them yourself - see below                                           |

A claim with no owner reference chain up to a `Cluster` - one created by hand rather than by an infrastructure provider - is not part of any cluster and is not moved.

## Before the move

### 1. Run a release with move support in both clusters

The controller ties a claim to its NetBox IP through the `capi_claim_uid` custom field. A move re-creates the claim under a new UID, so the value written to NetBox is also recorded on the `IPAddress`, in the `ipam.netbox.io/allocation-id` annotation, and read back from there. Annotations survive a move; UIDs do not.

The source cluster's controller adds the annotation to existing addresses the first time it reconciles their claims, which happens on its own when the upgraded controller starts. Check that none is missing before moving:

```sh
kubectl get ipaddresses.ipam.cluster.x-k8s.io -A \
  -o custom-columns='NAMESPACE:.metadata.namespace,NAME:.metadata.name,POOL:.spec.poolRef.kind,ALLOCATION:.metadata.annotations.ipam\.netbox\.io/allocation-id'
```

Every row whose pool kind is `NetBoxIPPool` or `GlobalNetBoxIPPool` must show a value. An address moved without one fails in the target with `already exists in NetBox without this claim's uid`, and its NetBox IP is not released when the claim is later deleted.

Do not edit or copy the annotation by hand. It is the key the controller releases by: two addresses carrying the same value share one NetBox IP, and deleting either claim releases it.

### 2. Check clusterctl can see the pool CRDs

`clusterctl move` only looks at CRDs labeled `clusterctl.cluster.x-k8s.io`. `clusterctl init` adds that label; an install that applied the component manifest some other way may not have it. Both pool CRDs should be listed here, in the source cluster:

```sh
kubectl get crd -l clusterctl.cluster.x-k8s.io | grep netbox.ipam.colonel-byte.dev
```

If they are not, label them:

```sh
kubectl label crd \
  netboxippools.netbox.ipam.colonel-byte.dev \
  globalnetboxippools.netbox.ipam.colonel-byte.dev \
  clusterctl.cluster.x-k8s.io=
```

Without it the pools stay behind, and so does every `IPAddress`, because each one names its pool as an owner and clusterctl does not move an object ahead of its owners.

### 3. Stage the Secrets and CA bundles in the target

A pool is not Ready until it can read its `credentialsSecretRef` Secret and, where set, its `tls.authority` Secret or ConfigMap. Pick one of two ways to get them there.

**Create them in the target ahead of time**, the same way they were created in the source. This is the only option for a `GlobalNetBoxIPPool`, whose references name a namespace that is usually not the one being moved.

**Or let clusterctl carry them**, for objects in the namespace being moved, by labeling each one in the source:

```sh
kubectl label secret netbox-api-credentials -n <namespace> clusterctl.cluster.x-k8s.io/move=
kubectl label configmap private-ca -n <namespace> clusterctl.cluster.x-k8s.io/move=
```

A labeled object is moved like everything else, which means it is deleted from the source once it exists in the target.

## After the move

Pool status is not moved; the target's controller resolves each pool again and sets it Ready. Claims are reconciled once clusterctl unpauses the `Cluster`, and each one finds its existing NetBox IP - nothing is allocated. To confirm, the claims should all show an address reference again:

```sh
kubectl get ipaddressclaims.ipam.cluster.x-k8s.io -n <namespace> \
  -o custom-columns='NAME:.metadata.name,ADDRESS:.status.addressRef.name'
```

A pool stuck not-Ready with reason `CredentialsError` is step 3: the Secret or CA bundle is missing from the target.
