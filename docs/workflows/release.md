# goreleaser

[`.github/workflows/release.yaml`](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/blob/main/.github/workflows/release.yaml) builds and publishes the release artifacts. It fires on any pushed tag, and in practice that tag comes from [`release-please.yaml`](release-please.md) merging its release pull request.

What it produces, from [`.goreleaser.yaml`](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/blob/main/.goreleaser.yaml):

- `ipam-components.yaml` and `metadata.yaml`, the two files clusterctl fetches by name - rendered by the `release:manifests` before hook, attached via `extra_files`, and their presence re-checked after publishing
- a linux manager binary per `goarch`, a `tar.gz` per platform named to match `uname` output
- the multi-arch controller image at `ghcr.io/colonel-byte/cluster-api-ipam-provider-netbox-controller:<version>`, cosign-signed by digest
- `checksums.txt`, an SBOM per archive, a cosign bundle per archive and for the checksums file
- a build provenance attestation over `checksums.txt`, uploaded to the release

Once goreleaser has pushed the controller image, chained jobs call [`publish-oci-artifact.yaml`](publish-oci-artifact.md) to push the Cluster API Operator artifact and then [`publish-zarf-package.yaml`](publish-zarf-package.md) to build and push the air-gapped Zarf package, which carries the controller image and the operator artifact by value. Both `need` goreleaser rather than watching the release event, because release-please publishes the release before the image exists.

## What it needs

| Secret        | What it is                                                            |
| ------------- | --------------------------------------------------------------------- |
| `COSIGN_KEY`  | The private half of the keypair published as `cosign.pub` at the root |
| `COSIGN_PASS` | That key's password                                                   |

Those are the **secret** names. The workflow maps them onto the environment variables `.goreleaser.yaml` reads, `COSIGN_PRIVATE_KEY` and `COSIGN_PASSWORD`, which are cosign's own and are not renameable. Changing one side without the other produces an unsigned-key error at the signing step, not a missing-secret error.

Both are required. The `signs:` blocks have no "unsigned if the key is missing" fallback, deliberately - a release that is quietly unsigned is worse than one that did not happen - so a missing secret fails the run rather than producing unsigned archives.

## Three things that fail quietly rather than loudly

- **`fetch-depth: 0`** is required, not a precaution. Goreleaser reads tag history for the version and the changelog, and a shallow clone gives it neither.
- **The controller image tag in `config/manager/kustomization.yaml` is release-please's**, not goreleaser's. `release:manifests` verifies the pin matches the release version rather than rewriting it - a `kustomize edit` would strip the `x-release-please-version` marker - so a tag cut by hand fails the before hook on purpose.
- **Syft is installed before goreleaser runs**, because the `sboms:` block shells out to it. Remove the `sboms:` block or the setup step together; the leftover half is an error in the middle of a release.

## Running it against a tag that does not exist

`goreleaser release --snapshot --clean` builds everything locally without publishing, signing, or needing a tag, and `--skip=sign` drops the cosign steps if the key is not to hand. That is the way to check a `.goreleaser.yaml` change before it is a release.
