// Copyright 2026 colonel-byte
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package release renders the artifacts a release publishes: the component manifest clusterctl
// installs and the clusterctl metadata beside it. The shape mirrors
// cluster-api-addon-provider-zarf's magefiles/pkg/release, with one difference: the controller
// image tag in config/manager/kustomization.yaml is owned by release-please (it is an
// extra-file with an x-release-please-version marker), so Manifests verifies the pin instead
// of rewriting it - a `kustomize edit` here would strip the marker release-please looks for.
package release

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/colonel-byte/cluster-api-ipam-provider-netbox/magefiles/pkg/gen/ociartifact"
)

// Dir is where release artifacts land. Gitignored build output, recreated on every render.
const Dir = "out"

// newTagPattern extracts the controller image tag config/manager/kustomization.yaml pins,
// without swallowing the x-release-please-version comment after it.
var newTagPattern = regexp.MustCompile(`(?m)^\s*newTag: (\S+)`)

// pinnedTag returns the controller image tag the kustomization pins.
func pinnedTag(kustomization []byte) (string, error) {
	match := newTagPattern.FindSubmatch(kustomization)
	if match == nil {
		return "", fmt.Errorf("config/manager/kustomization.yaml pins no newTag")
	}
	return string(match[1]), nil
}

// checkTag fails when a non-snapshot render is about to publish a manifest naming an image tag
// the release will not push. Snapshot versions are exempt: they are local test builds, and
// release-please has not bumped the pin for them by definition.
func checkTag(pinned, tag string) error {
	if strings.HasSuffix(tag, "-snapshot") || pinned == tag {
		return nil
	}
	return fmt.Errorf("config/manager/kustomization.yaml pins the controller image at %q, not %q - release-please owns that pin, so a mismatch at a release tag means the tag was not cut by release-please", pinned, tag)
}

// Manifests renders out/ipam-components.yaml - the component manifest clusterctl installs,
// whose controller image release-please pinned at tag - and stages out/metadata.yaml beside
// it. goreleaser runs it as a before hook at the release version.
func Manifests(tag string) error {
	if tag == "" {
		return fmt.Errorf("a tag is required: release:manifests <tag>")
	}
	kustomization, err := os.ReadFile(filepath.Join("config", "manager", "kustomization.yaml"))
	if err != nil {
		return err
	}
	pinned, err := pinnedTag(kustomization)
	if err != nil {
		return err
	}
	if err := checkTag(pinned, tag); err != nil {
		return err
	}

	if err := os.RemoveAll(Dir); err != nil {
		return err
	}
	if err := os.MkdirAll(Dir, 0o755); err != nil {
		return err
	}

	build := exec.Command("go", "tool", "kustomize", "build", filepath.Join("config", "default"),
		"-o", filepath.Join(Dir, "ipam-components.yaml"))
	build.Stdout, build.Stderr = os.Stdout, os.Stderr
	if err := build.Run(); err != nil {
		return fmt.Errorf("rendering the component manifest: %w", err)
	}

	metadata, err := os.ReadFile("metadata.yaml")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(Dir, "metadata.yaml"), metadata, 0o644) //nolint:gosec // manifest
}

// zarfVersionPattern extracts the version zarf.yaml pins, without swallowing the
// x-release-please-version comment after it. The package's version is also the tag of the image
// it carries, so ZarfPackage reads it back out rather than taking a tag - a tag passed in would
// produce a package whose manifest names one version and whose image carries another, failing at
// deploy time against the in-cluster registry rather than at build time.
var zarfVersionPattern = regexp.MustCompile(`(?m)^  version: (\S+)`)

// ZarfVersion returns the version pinned in zarf.yaml.
func ZarfVersion() (string, error) {
	data, err := os.ReadFile("zarf.yaml")
	if err != nil {
		return "", err
	}
	match := zarfVersionPattern.FindSubmatch(data)
	if match == nil {
		return "", fmt.Errorf("zarf.yaml pins no version")
	}
	return string(match[1]), nil
}

// ZarfPackage builds the air-gapped Zarf package into out/, at the version zarf.yaml pins. It
// needs the release's controller image to be published and the zarf CLI on PATH. Two environment
// variables mirror the sister providers' targets: ZARF_ARCH builds for another architecture, and
// a COSIGN_KEY (with COSIGN_PASS) signs the package.
func ZarfPackage() error {
	version, err := ZarfVersion()
	if err != nil {
		return err
	}
	if err := Manifests(version); err != nil {
		return err
	}

	// The files the rancher-turtle-artifacts component's ConfigMap embeds, staged beside the
	// kustomization that names them. Copied here rather than written by Manifests, which runs
	// at whatever tag its caller passes and would leave a ConfigMap named for one version
	// holding components built for another. Only this target pins the version, so only this
	// target stages them.
	for _, name := range []string{"ipam-components.yaml", "metadata.yaml"} {
		data, err := os.ReadFile(filepath.Join(Dir, name))
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join("manifest", "turtle", "ipam", name), data, 0o644); err != nil { //nolint:gosec // manifest
			return err
		}
	}

	args := []string{"package", "create", ".", "--confirm", "--output", Dir}
	if arch := os.Getenv("ZARF_ARCH"); arch != "" {
		args = append(args, "--architecture", arch)
	}
	if os.Getenv("COSIGN_KEY") != "" {
		args = append(args, "--signing-key", "env://COSIGN_KEY", "--signing-key-pass", os.Getenv("COSIGN_PASS"))
	}
	create := exec.Command("zarf", args...)
	create.Stdout, create.Stderr = os.Stdout, os.Stderr
	return create.Run()
}

// OCIArtifact renders the manifests at tag and packs them into an OCI image layout under
// out/oci, then tars it for travel. A layout rather than a push: the registry this is destined
// for is usually on the other side of an air gap, so filling it is `oras cp --from-oci-layout`
// on the inside. Tarred from inside the layout, because `--from-oci-layout` on a tar looks for
// oci-layout and index.json at the archive root.
func OCIArtifact(tag string) error {
	// The release tag carries a leading v (v0.1.0) while the pins release-please owns are bare
	// (0.1.0), so the render is checked against the bare form. The artifact itself is tagged
	// with the full tag, which is what the operator manifests' spec.version names.
	if err := Manifests(strings.TrimPrefix(tag, "v")); err != nil {
		return err
	}
	if err := ociartifact.Generate(Dir, tag); err != nil {
		return err
	}
	tarPath := fmt.Sprintf("ipam-netbox-capi-provider-%s.oci.tar", tag)
	pack := exec.Command("tar", "-C", filepath.Join(Dir, "oci"), "-cf", filepath.Join(Dir, tarPath), ".")
	pack.Stdout, pack.Stderr = os.Stdout, os.Stderr
	return pack.Run()
}
