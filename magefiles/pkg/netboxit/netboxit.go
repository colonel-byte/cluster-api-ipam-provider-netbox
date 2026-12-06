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

// Package netboxit drives the client integration tests against the versioned
// NetBox compose stacks under test/netbox/. One stack at a time: boot with
// `docker compose up --wait`, run `go test -run TestIntegration`, tear down.
package netboxit

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// The published throwaway credentials every stack provisions - see
// test/netbox/README.md. NetBox v4.5 moved from classic tokens to v2
// key+token pairs, which is where the scheme switches.
const (
	classicToken = "0123456789abcdef0123456789abcdef01234567"
	v2Token      = "nbt_testtesttest." + classicToken
)

// Stack is one versioned NetBox compose stack.
type Stack struct {
	Version    string // directory name, e.g. "v4.5"
	Dir        string // e.g. "test/netbox/v4.5"
	AuthScheme string // "Token" or "Bearer"
	Token      string

	major, minor int
}

// Discover lists the version stacks under root (normally "test/netbox"),
// oldest first.
func Discover(root string) ([]Stack, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var stacks []Stack
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "v") {
			continue
		}
		major, minor, err := parseVersion(e.Name())
		if err != nil {
			return nil, err
		}
		scheme, token := credential(major, minor)
		stacks = append(stacks, Stack{
			Version:    e.Name(),
			Dir:        filepath.Join(root, e.Name()),
			AuthScheme: scheme,
			Token:      token,
			major:      major,
			minor:      minor,
		})
	}
	if len(stacks) == 0 {
		return nil, fmt.Errorf("no version stacks under %s", root)
	}
	sort.Slice(stacks, func(i, j int) bool {
		if stacks[i].major != stacks[j].major {
			return stacks[i].major < stacks[j].major
		}
		return stacks[i].minor < stacks[j].minor
	})
	return stacks, nil
}

// credential maps a stack version to the credential its image provisions.
// NetBox v4.5 moved from classic tokens to v2 key+token pairs.
func credential(major, minor int) (scheme, token string) {
	if major > 4 || (major == 4 && minor >= 5) {
		return "Bearer", v2Token
	}
	return "Token", classicToken
}

func parseVersion(version string) (major, minor int, err error) {
	parts := strings.SplitN(strings.TrimPrefix(version, "v"), ".", 2)
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("version directory %q is not v<major>.<minor>", version)
	}
	if major, err = strconv.Atoi(parts[0]); err != nil {
		return 0, 0, fmt.Errorf("version directory %q: %w", version, err)
	}
	if minor, err = strconv.Atoi(parts[1]); err != nil {
		return 0, 0, fmt.Errorf("version directory %q: %w", version, err)
	}
	return major, minor, nil
}

// Run boots the stack, runs the client integration tests against it, and
// tears the stack down again, even when the tests fail.
func (s Stack) Run() error {
	return s.RunTests("TestIntegration", "./internal/netbox/")
}

// RunE2E boots the stack and runs the controller end-to-end suite against it.
// The suite also needs envtest binaries (KUBEBUILDER_ASSETS), which pass
// through from the caller's environment.
func (s Stack) RunE2E() error {
	return s.RunTests("TestE2E", "./internal/controller/")
}

// RunTests boots the stack, runs `go test -run <run> <pkg>` against it, and
// tears the stack down again, even when the tests fail.
func (s Stack) RunTests(run, pkg string) (err error) {
	fmt.Printf("==> %s: docker compose up --wait\n", s.Version)
	compose := filepath.Join(s.Dir, "compose.yaml")
	if upErr := command("docker", "compose", "-f", compose, "up", "--wait", "--quiet-pull").Run(); upErr != nil {
		return fmt.Errorf("%s: compose up: %w", s.Version, upErr)
	}
	defer func() {
		downErr := command("docker", "compose", "-f", compose, "down").Run()
		if err == nil && downErr != nil {
			err = fmt.Errorf("%s: compose down: %w", s.Version, downErr)
		}
	}()
	// The tests run through the stack's TLS-terminating proxy so the
	// client's custom-CA path is what gets exercised; copy out the CA the
	// proxy self-signed with.
	caDir, err := os.MkdirTemp("", "netboxit-ca-")
	if err != nil {
		return fmt.Errorf("%s: %w", s.Version, err)
	}
	defer func() {
		if rmErr := os.RemoveAll(caDir); rmErr != nil {
			fmt.Printf("warning: removing %s: %v\n", caDir, rmErr)
		}
	}()
	caFile := filepath.Join(caDir, "ca.crt")
	if cpErr := command("docker", "compose", "-f", compose, "cp",
		"tls:/data/caddy/pki/authorities/local/root.crt", caFile).Run(); cpErr != nil {
		return fmt.Errorf("%s: copying proxy CA: %w", s.Version, cpErr)
	}
	fmt.Printf("==> %s: go test -run %s %s\n", s.Version, run, pkg)
	test := command("go", "test", "-run", run, "-count=1", pkg)
	test.Env = append(os.Environ(),
		"NETBOX_TEST_URL=https://localhost:8443",
		"NETBOX_TEST_CA_FILE="+caFile,
		"NETBOX_TEST_TOKEN="+s.Token,
		"NETBOX_TEST_AUTH_SCHEME="+s.AuthScheme,
	)
	if testErr := test.Run(); testErr != nil {
		return fmt.Errorf("%s: integration tests: %w", s.Version, testErr)
	}
	return nil
}

func command(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd
}
