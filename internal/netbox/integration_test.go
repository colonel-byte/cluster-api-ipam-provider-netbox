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

package netbox

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// These tests run the client against a real NetBox instance - normally one of
// the versioned stacks under test/netbox/ - and are skipped unless
// NETBOX_TEST_URL is set. NETBOX_TEST_TOKEN and NETBOX_TEST_AUTH_SCHEME
// ("Token" for NetBox <= v4.4, "Bearer" for v4.5+) select the credential; see
// test/netbox/README.md for the stacks' values. NETBOX_TEST_CA_FILE, when set,
// is a PEM CA bundle to trust for an https NETBOX_TEST_URL - the stacks'
// `tls` proxy serves one.
//
// The tests stage their own NetBox-side prerequisites (the claim-UID custom
// field, test prefixes) through the API, the same way the documented admin
// procedure does, so they also prove that procedure.

func integrationClient(t *testing.T) *HTTPClient {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping integration test in -short mode")
	}
	baseURL := os.Getenv("NETBOX_TEST_URL")
	if baseURL == "" {
		t.Skip("set NETBOX_TEST_URL to run against a real NetBox; see test/netbox/README.md")
	}
	httpClient := &http.Client{Timeout: 30 * time.Second}
	if caFile := os.Getenv("NETBOX_TEST_CA_FILE"); caFile != "" {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			t.Fatalf("read NETBOX_TEST_CA_FILE: %v", err)
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(pem) {
			t.Fatalf("NETBOX_TEST_CA_FILE %s is not parsable PEM", caFile)
		}
		httpClient.Transport = &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
		}
	}
	c, err := New(Config{
		BaseURL:    baseURL,
		Token:      os.Getenv("NETBOX_TEST_TOKEN"),
		AuthScheme: os.Getenv("NETBOX_TEST_AUTH_SCHEME"),
		HTTPClient: httpClient,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

// ensureClaimUIDField creates the capi_claim_uid custom field on
// ipam.ipaddress if this instance does not have it yet.
func ensureClaimUIDField(ctx context.Context, t *testing.T, c *HTTPClient) {
	t.Helper()
	existing, err := listAll[ref](ctx, c, "/api/extras/custom-fields/", url.Values{"name": {c.cfg.ClaimUIDField}})
	if err != nil {
		t.Fatalf("list custom fields: %v", err)
	}
	if len(existing) > 0 {
		return
	}
	body := map[string]any{
		"name":         c.cfg.ClaimUIDField,
		"label":        "CAPI claim UID",
		"type":         "text",
		"object_types": []string{"ipam.ipaddress"},
	}
	if err := c.do(ctx, http.MethodPost, "/api/extras/custom-fields/", nil, body, nil); err != nil {
		t.Fatalf("create custom field %q: %v", c.cfg.ClaimUIDField, err)
	}
}

// stagePrefix creates (or reuses) a dedicated test prefix and removes it, and
// any IPs still under it, when the test ends.
func stagePrefix(ctx context.Context, t *testing.T, c *HTTPClient, cidr string) *Prefix {
	t.Helper()
	p, err := c.ResolvePrefix(ctx, PrefixSelector{Prefix: cidr})
	if err == nil {
		return p
	}
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("resolve prefix %s: %v", cidr, err)
	}
	var created Prefix
	body := map[string]any{
		"prefix": cidr,
		"status": "active",
	}
	if err := c.do(ctx, http.MethodPost, "/api/ipam/prefixes/", nil, body, &created); err != nil {
		t.Fatalf("create prefix %s: %v", cidr, err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		ips, err := listAll[IPAddress](ctx, c, "/api/ipam/ip-addresses/", url.Values{"parent": {cidr}})
		if err != nil {
			t.Logf("cleanup: list IPs under %s: %v", cidr, err)
		}
		for _, ip := range ips {
			if err := c.DeleteIP(ctx, ip.ID); err != nil {
				t.Logf("cleanup: delete IP %d: %v", ip.ID, err)
			}
		}
		if err := c.do(ctx, http.MethodDelete, fmt.Sprintf("/api/ipam/prefixes/%d/", created.ID), nil, nil, nil); err != nil {
			t.Logf("cleanup: delete prefix %s: %v", cidr, err)
		}
	})
	return &created
}

// TestIntegrationLifecycle walks the full claim lifecycle the controllers
// drive: resolve -> capacity -> find (absent) -> allocate -> find (present) ->
// deprecate -> delete -> find (absent) -> delete again (idempotent).
func TestIntegrationLifecycle(t *testing.T) {
	c := integrationClient(t)
	ctx := context.Background()
	ensureClaimUIDField(ctx, t, c)
	prefix := stagePrefix(ctx, t, c, "192.0.2.0/29")

	before, err := c.PrefixCapacity(ctx, prefix)
	if err != nil {
		t.Fatalf("PrefixCapacity: %v", err)
	}
	if before.Available <= 0 {
		t.Fatalf("expected available capacity in %s, got %+v", prefix.Prefix, before)
	}

	uid := fmt.Sprintf("it-%d", time.Now().UnixNano())
	if _, err := c.FindIPByClaimUID(ctx, uid); !errors.Is(err, ErrNotFound) {
		t.Fatalf("FindIPByClaimUID before allocation: want ErrNotFound, got %v", err)
	}

	req := NewAllocateIPRequest("active", "", "capi integration test", nil, map[string]any{
		c.cfg.ClaimUIDField: uid,
	})
	ip, err := c.AllocateNextIP(ctx, prefix.ID, req)
	if err != nil {
		t.Fatalf("AllocateNextIP: %v", err)
	}
	if ip.Address == "" {
		t.Fatalf("allocated IP has empty address: %+v", ip)
	}

	found, err := c.FindIPByClaimUID(ctx, uid)
	if err != nil {
		t.Fatalf("FindIPByClaimUID after allocation: %v", err)
	}
	if found.ID != ip.ID {
		t.Fatalf("claim UID lookup returned IP %d, allocated %d", found.ID, ip.ID)
	}

	after, err := c.PrefixCapacity(ctx, prefix)
	if err != nil {
		t.Fatalf("PrefixCapacity after allocation: %v", err)
	}
	if after.Used != before.Used+1 {
		t.Fatalf("used count: want %d, got %d", before.Used+1, after.Used)
	}

	if err := c.DeprecateIP(ctx, ip.ID); err != nil {
		t.Fatalf("DeprecateIP: %v", err)
	}
	deprecated, err := c.FindIPByClaimUID(ctx, uid)
	if err != nil {
		t.Fatalf("FindIPByClaimUID after deprecate: %v", err)
	}
	if deprecated.Status.Value != "deprecated" {
		t.Fatalf("status after DeprecateIP: want deprecated, got %q", deprecated.Status.Value)
	}

	if err := c.DeleteIP(ctx, ip.ID); err != nil {
		t.Fatalf("DeleteIP: %v", err)
	}
	if _, err := c.FindIPByClaimUID(ctx, uid); !errors.Is(err, ErrNotFound) {
		t.Fatalf("FindIPByClaimUID after delete: want ErrNotFound, got %v", err)
	}
	if err := c.DeleteIP(ctx, ip.ID); err != nil {
		t.Fatalf("DeleteIP of deleted IP: want nil (404 tolerated), got %v", err)
	}
}

// TestIntegrationUnconfiguredClaimUIDField proves the failure mode against a
// live NetBox: an unknown cf_* filter is silently ignored and the query
// returns every IP in the instance, so a client whose ClaimUIDField does not
// exist in NetBox must report the missing custom field instead of
// ErrAmbiguous - or worse, matching a single unrelated IP.
func TestIntegrationUnconfiguredClaimUIDField(t *testing.T) {
	c := integrationClient(t)
	ctx := context.Background()
	ensureClaimUIDField(ctx, t, c)
	prefix := stagePrefix(ctx, t, c, "192.0.2.48/30")

	// Seed one unrelated IP so the unfiltered result set is non-empty.
	req := NewAllocateIPRequest("active", "", "capi integration test", nil, map[string]any{
		c.cfg.ClaimUIDField: fmt.Sprintf("it-seed-%d", time.Now().UnixNano()),
	})
	if _, err := c.AllocateNextIP(ctx, prefix.ID, req); err != nil {
		t.Fatalf("AllocateNextIP: %v", err)
	}

	missing := *c
	missing.cfg.ClaimUIDField = "capi_claim_uid_not_configured"
	_, err := missing.FindIPByClaimUID(ctx, "it-any-uid")
	if err == nil {
		t.Fatal("FindIPByClaimUID with unconfigured field: want error, got nil")
	}
	if errors.Is(err, ErrAmbiguous) || errors.Is(err, ErrNotFound) {
		t.Fatalf("FindIPByClaimUID with unconfigured field: want missing-field error, got %v", err)
	}
	if !strings.Contains(err.Error(), "is not configured on ipam.ipaddress") {
		t.Fatalf("FindIPByClaimUID with unconfigured field: unexpected error: %v", err)
	}
}

// TestIntegrationExhaustion allocates a tiny prefix dry and checks the
// controllers can tell "pool full" from a transient failure.
func TestIntegrationExhaustion(t *testing.T) {
	c := integrationClient(t)
	ctx := context.Background()
	ensureClaimUIDField(ctx, t, c)
	prefix := stagePrefix(ctx, t, c, "192.0.2.8/30")

	capacity, err := c.PrefixCapacity(ctx, prefix)
	if err != nil {
		t.Fatalf("PrefixCapacity: %v", err)
	}
	for i := int64(0); i < capacity.Available; i++ {
		if _, err := c.AllocateNextIP(ctx, prefix.ID, NewAllocateIPRequest("active", "", "capi exhaustion test", nil, nil)); err != nil {
			t.Fatalf("AllocateNextIP %d/%d: %v", i+1, capacity.Available, err)
		}
	}
	_, err = c.AllocateNextIP(ctx, prefix.ID, NewAllocateIPRequest("active", "", "capi exhaustion test", nil, nil))
	if !IsConflict(err) {
		t.Fatalf("allocation from exhausted prefix: want IsConflict, got %v", err)
	}
}

// TestIntegrationAuth checks a rejected credential surfaces as IsAuth, which
// is what stops the controllers from retrying a hopeless token.
func TestIntegrationAuth(t *testing.T) {
	c := integrationClient(t)
	bad, err := New(Config{
		BaseURL:    c.cfg.BaseURL,
		Token:      "ffffffffffffffffffffffffffffffffffffffff",
		AuthScheme: c.cfg.AuthScheme,
		HTTPClient: c.cfg.HTTPClient,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_, err = bad.ResolvePrefix(context.Background(), PrefixSelector{Prefix: "192.0.2.0/29"})
	if !IsAuth(err) {
		t.Fatalf("request with bad token: want IsAuth, got %v", err)
	}
}

// TestIntegrationDriftCorrection drifts an allocated IP out of band the way
// an operator editing NetBox would, then checks Matches detects it and
// UpdateIP restores every managed field - including clearing a dns_name the
// desired state does not set.
func TestIntegrationDriftCorrection(t *testing.T) {
	c := integrationClient(t)
	ctx := context.Background()
	ensureClaimUIDField(ctx, t, c)
	prefix := stagePrefix(ctx, t, c, "192.0.2.16/29")

	uid := fmt.Sprintf("it-drift-%d", time.Now().UnixNano())
	desired := NewAllocateIPRequest("active", "", "capi drift test", nil, map[string]any{
		c.cfg.ClaimUIDField: uid,
	})
	ip, err := c.AllocateNextIP(ctx, prefix.ID, desired)
	if err != nil {
		t.Fatalf("AllocateNextIP: %v", err)
	}
	if !desired.Matches(ip) {
		t.Fatalf("freshly allocated IP does not match desired state: %+v", ip)
	}

	// Drift it out of band.
	patch := map[string]any{
		"status":      "reserved",
		"dns_name":    "edited-by-hand.example.com",
		"description": "edited by hand",
	}
	if err := c.do(ctx, http.MethodPatch, fmt.Sprintf("/api/ipam/ip-addresses/%d/", ip.ID), nil, patch, nil); err != nil {
		t.Fatalf("out-of-band PATCH: %v", err)
	}

	drifted, err := c.FindIPByClaimUID(ctx, uid)
	if err != nil {
		t.Fatalf("FindIPByClaimUID after drift: %v", err)
	}
	if desired.Matches(drifted) {
		t.Fatalf("Matches missed the drift: %+v", drifted)
	}

	corrected, err := c.UpdateIP(ctx, drifted.ID, desired)
	if err != nil {
		t.Fatalf("UpdateIP: %v", err)
	}
	if !desired.Matches(corrected) {
		t.Fatalf("IP still drifted after UpdateIP: %+v", corrected)
	}
	if corrected.DNSName != "" {
		t.Fatalf("dns_name not cleared: %q", corrected.DNSName)
	}
	if corrected.CustomFields[c.cfg.ClaimUIDField] != uid {
		t.Fatalf("claim UID lost in update: %+v", corrected.CustomFields)
	}
}

// TestIntegrationSpecificIP reserves an explicit address, finds it by
// address, and checks the conflict guard sees it as taken.
func TestIntegrationSpecificIP(t *testing.T) {
	c := integrationClient(t)
	ctx := context.Background()
	ensureClaimUIDField(ctx, t, c)
	stagePrefix(ctx, t, c, "192.0.2.24/29")

	uid := fmt.Sprintf("it-specific-%d", time.Now().UnixNano())
	want := "192.0.2.26/29"
	if _, err := c.FindIPByAddress(ctx, want); !errors.Is(err, ErrNotFound) {
		t.Fatalf("FindIPByAddress before reserve: want ErrNotFound, got %v", err)
	}

	desired := NewAllocateIPRequest("active", "", "capi specific-ip test", nil, map[string]any{
		c.cfg.ClaimUIDField: uid,
	})
	ip, err := c.ReserveSpecificIP(ctx, want, nil, desired)
	if err != nil {
		t.Fatalf("ReserveSpecificIP: %v", err)
	}
	if ip.Address != want {
		t.Fatalf("reserved address: want %s, got %s", want, ip.Address)
	}

	found, err := c.FindIPByAddress(ctx, want)
	if err != nil {
		t.Fatalf("FindIPByAddress after reserve: %v", err)
	}
	if found.ID != ip.ID {
		t.Fatalf("address lookup returned IP %d, reserved %d", found.ID, ip.ID)
	}
	byUID, err := c.FindIPByClaimUID(ctx, uid)
	if err != nil || byUID.ID != ip.ID {
		t.Fatalf("claim UID lookup after specific reserve: ip=%v err=%v", byUID, err)
	}
}

// stageRange creates a prefix plus an IP range inside it and removes both,
// and any IPs allocated meanwhile, when the test ends.
func stageRange(ctx context.Context, t *testing.T, c *HTTPClient, cidr, start, end string) *IPRange {
	t.Helper()
	stagePrefix(ctx, t, c, cidr)
	var created IPRange
	body := map[string]any{
		"start_address": start,
		"end_address":   end,
		"status":        "active",
	}
	if err := c.do(ctx, http.MethodPost, "/api/ipam/ip-ranges/", nil, body, &created); err != nil {
		t.Fatalf("create ip range %s-%s: %v", start, end, err)
	}
	t.Cleanup(func() {
		if err := c.do(context.Background(), http.MethodDelete, fmt.Sprintf("/api/ipam/ip-ranges/%d/", created.ID), nil, nil, nil); err != nil {
			t.Logf("cleanup: delete ip range %d: %v", created.ID, err)
		}
	})
	return &created
}

// TestIntegrationIPRange walks the range-pool lifecycle: resolve -> capacity
// -> allocate from the range -> capacity shrinks -> release.
func TestIntegrationIPRange(t *testing.T) {
	c := integrationClient(t)
	ctx := context.Background()
	ensureClaimUIDField(ctx, t, c)
	staged := stageRange(ctx, t, c, "192.0.2.32/28", "192.0.2.36/28", "192.0.2.40/28")

	rng, err := c.ResolveIPRange(ctx, staged.ID)
	if err != nil {
		t.Fatalf("ResolveIPRange: %v", err)
	}
	if rng.Size != 5 {
		t.Fatalf("range size: want 5, got %d", rng.Size)
	}
	if _, err := c.ResolveIPRange(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ResolveIPRange of missing id: want ErrNotFound, got %v", err)
	}

	before, err := c.RangeCapacity(ctx, rng)
	if err != nil {
		t.Fatalf("RangeCapacity: %v", err)
	}
	if before.Total != 5 || before.Available != 5 {
		t.Fatalf("fresh range capacity: want 5/5 available, got %+v", before)
	}

	uid := fmt.Sprintf("it-range-%d", time.Now().UnixNano())
	ip, err := c.AllocateNextIPFromRange(ctx, rng.ID, NewAllocateIPRequest("active", "", "capi range test", nil, map[string]any{
		c.cfg.ClaimUIDField: uid,
	}))
	if err != nil {
		t.Fatalf("AllocateNextIPFromRange: %v", err)
	}
	if ip.Address != "192.0.2.36/28" {
		t.Fatalf("first range allocation: want 192.0.2.36/28, got %s", ip.Address)
	}
	if found, err := c.FindIPByClaimUID(ctx, uid); err != nil || found.ID != ip.ID {
		t.Fatalf("claim UID lookup after range allocation: ip=%v err=%v", found, err)
	}

	after, err := c.RangeCapacity(ctx, rng)
	if err != nil {
		t.Fatalf("RangeCapacity after allocation: %v", err)
	}
	if after.Available != before.Available-1 {
		t.Fatalf("available after allocation: want %d, got %d", before.Available-1, after.Available)
	}

	if err := c.DeleteIP(ctx, ip.ID); err != nil {
		t.Fatalf("DeleteIP: %v", err)
	}
}
