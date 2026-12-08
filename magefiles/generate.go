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

//go:build mage
// +build mage

package main

import (
	"github.com/colonel-byte/cluster-api-ipam-provider-netbox/magefiles/pkg/gen/crdschema"
	"github.com/colonel-byte/cluster-api-ipam-provider-netbox/magefiles/pkg/gen/docs"
	"github.com/colonel-byte/cluster-api-ipam-provider-netbox/magefiles/pkg/gen/metadata"
	"github.com/magefile/mage/mg"
	"github.com/magefile/mage/sh"
)

type (
	Generate mg.Namespace
)

// Document regenerates every part of the book that is written from something else: docs/index.md
// from README.md, docs/security.md from .github/SECURITY.md, and docs/SUMMARY.md from the tree.
func (Generate) Document() error {
	return docs.GenerateDocument()
}

// Metadata backfills metadata.yaml's releaseSeries history with the series the release-please
// markers currently name, so clusterctl can still map it once the next release bumps the marked
// entry past it. Idempotent; release-please.yaml runs it against every release PR.
func (Generate) Metadata() error {
	return metadata.Sync("metadata.yaml")
}

// Schema extracts the openAPIV3Schema from each CRD manifest under config/crd/bases into
// schema/<crd-name>_<version>.json, as plain JSON Schema.
func (Generate) Schema() error {
	return crdschema.Extract("config/crd/bases", "schema")
}

// Controller regenerates everything controller-gen owns: zz_generated.deepcopy.go under api/,
// the CRDs under config/crd/bases/, and the manager ClusterRole in config/rbac/role.yaml. It
// runs controller-gen through the go.mod tool directive, so it builds from vendor/ and needs no
// network - the same invocations the kubebuilder Makefile's generate and manifests targets run.
func (Generate) Controller() error {
	if err := sh.RunV("go", "tool", "controller-gen",
		"object:headerFile=hack/boilerplate.go.txt", "paths=./api/..."); err != nil {
		return err
	}
	return sh.RunV("go", "tool", "controller-gen",
		"rbac:roleName=manager-role", "crd", "webhook",
		"paths=./...", "output:crd:artifacts:config=config/crd/bases")
}
