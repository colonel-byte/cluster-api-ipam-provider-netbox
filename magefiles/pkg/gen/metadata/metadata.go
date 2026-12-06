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

// Package metadata backfills the releaseSeries history in metadata.yaml.
//
// release-please moves only the entry marked x-release-please-major/-minor. The unmarked
// duplicate of the current series - the one that keeps it mapped the moment the marked entry
// is bumped past it - is what Sync inserts, so no release depends on somebody remembering to
// add it by hand. Sync edits the file textually rather than through a YAML round-trip so the
// license header and the explanatory comments survive.
package metadata

import (
	"errors"
	"os"
	"strings"
)

// Sync rewrites path so its releaseSeries history holds an unmarked entry for the series the
// marked entry currently names. It is idempotent: when the entry is already there, the file is
// left untouched.
func Sync(path string) error {
	src, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	out, changed, err := backfill(src)
	if err != nil {
		return errors.New(path + ": " + err.Error())
	}
	if !changed {
		return nil
	}
	return os.WriteFile(path, out, 0o644) //nolint:gosec // manifest
}

func backfill(src []byte) ([]byte, bool, error) {
	lines := strings.Split(string(src), "\n")

	majorIdx, minorIdx := -1, -1
	for i, line := range lines {
		switch {
		case strings.Contains(line, "x-release-please-major"):
			majorIdx = i
		case strings.Contains(line, "x-release-please-minor"):
			minorIdx = i
		}
	}
	if majorIdx < 0 || minorIdx < 0 {
		return nil, false, errors.New("no x-release-please-major/-minor markers found")
	}
	major, minor := value(lines[majorIdx]), value(lines[minorIdx])

	contractIdx := -1
	for i := minorIdx + 1; i < len(lines); i++ {
		if strings.Contains(lines[i], "contract:") {
			contractIdx = i
			break
		}
	}
	if contractIdx < 0 {
		return nil, false, errors.New("no contract line after the marked entry")
	}

	// The new entry goes where the first unmarked entry sits today, which keeps it below the
	// comment explaining the duplicate and above the older series.
	insertAt := contractIdx + 1
	first := true
	for i := contractIdx + 1; i < len(lines); i++ {
		if !strings.HasPrefix(strings.TrimSpace(lines[i]), "- major:") {
			continue
		}
		if first {
			insertAt = i
			first = false
		}
		if value(lines[i]) == major && i+1 < len(lines) && value(lines[i+1]) == minor {
			return nil, false, nil
		}
	}

	indent := lines[majorIdx][:strings.Index(lines[majorIdx], "-")]
	entry := []string{
		indent + "- major: " + major,
		indent + "  minor: " + minor,
		indent + "  contract: " + value(lines[contractIdx]),
	}
	out := append(lines[:insertAt:insertAt], append(entry, lines[insertAt:]...)...)
	return []byte(strings.Join(out, "\n")), true, nil
}

// value returns what follows the first colon on the line, with any trailing comment stripped.
func value(line string) string {
	_, after, _ := strings.Cut(line, ":")
	if before, _, found := strings.Cut(after, "#"); found {
		after = before
	}
	return strings.TrimSpace(after)
}
