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

// Package crdschema extracts the openAPIV3Schema from each generated CRD manifest so the
// validation schema is available as plain JSON Schema, one file per served version.
package crdschema

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"sigs.k8s.io/yaml"
)

type crd struct {
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Spec struct {
		Versions []struct {
			Name   string `json:"name"`
			Schema struct {
				OpenAPIV3Schema json.RawMessage `json:"openAPIV3Schema"`
			} `json:"schema"`
		} `json:"versions"`
	} `json:"spec"`
}

// Extract reads every CRD manifest in crdDir and writes each version's openAPIV3Schema to
// outDir as <crd-name>_<version>.json.
func Extract(crdDir, outDir string) error {
	manifests, err := filepath.Glob(filepath.Join(crdDir, "*.yaml"))
	if err != nil {
		return err
	}
	if len(manifests) == 0 {
		return fmt.Errorf("no CRD manifests found in %s", crdDir)
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	for _, manifest := range manifests {
		src, err := os.ReadFile(manifest)
		if err != nil {
			return err
		}
		var c crd
		if err := yaml.Unmarshal(src, &c); err != nil {
			return fmt.Errorf("%s: %w", manifest, err)
		}
		for _, v := range c.Spec.Versions {
			if len(v.Schema.OpenAPIV3Schema) == 0 {
				return fmt.Errorf("%s: version %s has no openAPIV3Schema", manifest, v.Name)
			}
			out, err := json.MarshalIndent(v.Schema.OpenAPIV3Schema, "", "  ")
			if err != nil {
				return err
			}
			dst := filepath.Join(outDir, c.Metadata.Name+"_"+v.Name+".json")
			if err := os.WriteFile(dst, append(out, '\n'), 0o644); err != nil {
				return err
			}
			fmt.Println("wrote", dst)
		}
	}
	return nil
}
