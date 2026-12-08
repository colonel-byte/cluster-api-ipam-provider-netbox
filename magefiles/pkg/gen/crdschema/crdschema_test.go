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

package crdschema

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestExtract(t *testing.T) {
	out := t.TempDir()
	if err := Extract("../../../../config/crd/bases", out); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"netboxippools.netbox.ipam.colonel-byte.dev_v1alpha1.json",
		"globalnetboxippools.netbox.ipam.colonel-byte.dev_v1alpha1.json",
	} {
		src, err := os.ReadFile(filepath.Join(out, name))
		if err != nil {
			t.Fatal(err)
		}
		var schema struct {
			Type       string          `json:"type"`
			Properties json.RawMessage `json:"properties"`
		}
		if err := json.Unmarshal(src, &schema); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if schema.Type != "object" || len(schema.Properties) == 0 {
			t.Errorf("%s: not an object schema with properties", name)
		}
	}
}

func TestExtractEmptyDir(t *testing.T) {
	if err := Extract(t.TempDir(), t.TempDir()); err == nil {
		t.Fatal("expected an error for a directory with no CRD manifests")
	}
}
