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

package metadata

import (
	"strings"
	"testing"
)

const marked = `apiVersion: clusterctl.cluster.x-k8s.io/v1alpha3
kind: Metadata
releaseSeries:
  - major: 0 # x-release-please-major
    minor: 3 # x-release-please-minor
    contract: v1beta2
  # The duplicate keeps the current series mapped after the next bump.
  - major: 0
    minor: 2
    contract: v1beta2
  - major: 0
    minor: 1
    contract: v1beta2
`

func TestBackfill(t *testing.T) {
	tests := []struct {
		name        string
		src         string
		wantChanged bool
		wantErr     bool
		wantEntry   string
	}{
		{
			name:        "missing current series is inserted below the comment",
			src:         marked,
			wantChanged: true,
			wantEntry:   "mapped after the next bump.\n  - major: 0\n    minor: 3\n    contract: v1beta2\n  - major: 0\n    minor: 2",
		},
		{
			name:        "history without older entries gets the duplicate after the marked entry",
			src:         "releaseSeries:\n  - major: 1 # x-release-please-major\n    minor: 0 # x-release-please-minor\n    contract: v1beta2\n",
			wantChanged: true,
			wantEntry:   "contract: v1beta2\n  - major: 1\n    minor: 0\n    contract: v1beta2\n",
		},
		{
			name:        "no markers is an error",
			src:         "releaseSeries:\n  - major: 0\n    minor: 1\n    contract: v1beta2\n",
			wantChanged: false,
			wantErr:     true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, changed, err := backfill([]byte(tt.src))
			if (err != nil) != tt.wantErr {
				t.Fatalf("backfill() error = %v, wantErr %v", err, tt.wantErr)
			}
			if changed != tt.wantChanged {
				t.Fatalf("backfill() changed = %v, want %v", changed, tt.wantChanged)
			}
			if tt.wantEntry != "" && !strings.Contains(string(out), tt.wantEntry) {
				t.Fatalf("backfill() output missing %q:\n%s", tt.wantEntry, out)
			}
		})
	}
}

func TestBackfillIsIdempotent(t *testing.T) {
	once, changed, err := backfill([]byte(marked))
	if err != nil || !changed {
		t.Fatalf("first backfill: changed = %v, err = %v", changed, err)
	}
	_, changed, err = backfill(once)
	if err != nil {
		t.Fatalf("second backfill: %v", err)
	}
	if changed {
		t.Fatal("second backfill changed an already-complete history")
	}
}
