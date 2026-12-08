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

package controller

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ipamv1 "sigs.k8s.io/cluster-api/api/ipam/v1beta2"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "github.com/colonel-byte/cluster-api-ipam-provider-netbox/api/v1alpha1"
	"github.com/colonel-byte/cluster-api-ipam-provider-netbox/internal/netbox"
)

// This end-to-end test runs the controllers from TestMain's envtest manager
// against a real NetBox instance - normally one of the versioned stacks under
// test/netbox/ - and is skipped unless NETBOX_TEST_URL is set. It stages the
// NetBox-side prerequisites the same way the documented admin procedure does,
// then walks a claim through allocation and release and checks both sides -
// the Kubernetes IPAddress and the NetBox IP - at every step.
//
// It uses TEST-NET-2 (198.51.100.0/24) so it can share a stack with the
// client integration tests in internal/netbox, which stage under TEST-NET-1.

// e2eEnv holds the live-NetBox connection from the NETBOX_TEST_* variables.
type e2eEnv struct {
	url, token, scheme string
	client             *netbox.HTTPClient
	httpClient         *http.Client
	// caPEM is the NETBOX_TEST_CA_FILE bundle, handed to the controller
	// through the credentials Secret's ca.crt key.
	caPEM []byte
}

func e2eSetup(t *testing.T) *e2eEnv {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping e2e test in -short mode")
	}
	baseURL := os.Getenv("NETBOX_TEST_URL")
	if baseURL == "" {
		t.Skip("set NETBOX_TEST_URL to run against a real NetBox; see test/netbox/README.md")
	}
	env := &e2eEnv{
		url:        baseURL,
		token:      os.Getenv("NETBOX_TEST_TOKEN"),
		scheme:     os.Getenv("NETBOX_TEST_AUTH_SCHEME"),
		httpClient: &http.Client{Timeout: 30 * time.Second},
	}
	if caFile := os.Getenv("NETBOX_TEST_CA_FILE"); caFile != "" {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			t.Fatalf("read NETBOX_TEST_CA_FILE: %v", err)
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(pem) {
			t.Fatalf("NETBOX_TEST_CA_FILE %s is not parsable PEM", caFile)
		}
		env.caPEM = pem
		env.httpClient.Transport = &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
		}
	}
	c, err := netbox.New(netbox.Config{
		BaseURL:    env.url,
		Token:      env.token,
		AuthScheme: env.scheme,
		HTTPClient: env.httpClient,
	})
	require.NoError(t, err)
	env.client = c
	return env
}

// do sends one raw API request for the staging steps the typed client has no
// business exposing (creating custom fields and prefixes is the admin's job,
// not the controller's).
func (e *e2eEnv) do(ctx context.Context, method, path string, body, out any) (err error) {
	var rdr *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(b)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req, err := http.NewRequestWithContext(ctx, method, e.url+path, rdr)
	if err != nil {
		return err
	}
	scheme := e.scheme
	if scheme == "" {
		scheme = "Token"
	}
	req.Header.Set("Authorization", scheme+" "+e.token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := e.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := resp.Body.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("%s %s: HTTP %d", method, path, resp.StatusCode)
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

// stage creates the capi_claim_uid custom field (if absent) and a dedicated
// test prefix, removing the prefix and any IPs left under it afterwards.
func (e *e2eEnv) stage(ctx context.Context, t *testing.T, cidr string) {
	t.Helper()

	var fields struct {
		Count int `json:"count"`
	}
	q := url.Values{"name": {"capi_claim_uid"}}
	require.NoError(t, e.do(ctx, http.MethodGet, "/api/extras/custom-fields/?"+q.Encode(), nil, &fields))
	if fields.Count == 0 {
		body := map[string]any{
			"name":         "capi_claim_uid",
			"label":        "CAPI claim UID",
			"type":         "text",
			"object_types": []string{"ipam.ipaddress"},
		}
		require.NoError(t, e.do(ctx, http.MethodPost, "/api/extras/custom-fields/", body, nil))
	}

	if _, err := e.client.ResolvePrefix(ctx, netbox.PrefixSelector{Prefix: cidr}); err == nil {
		return
	} else if !errors.Is(err, netbox.ErrNotFound) {
		t.Fatalf("resolve prefix %s: %v", cidr, err)
	}
	var created struct {
		ID int64 `json:"id"`
	}
	require.NoError(t, e.do(ctx, http.MethodPost, "/api/ipam/prefixes/", map[string]any{
		"prefix": cidr,
		"status": "active",
	}, &created))
	t.Cleanup(func() {
		ctx := context.Background()
		var ips struct {
			Results []struct {
				ID int64 `json:"id"`
			} `json:"results"`
		}
		q := url.Values{"parent": {cidr}}
		if err := e.do(ctx, http.MethodGet, "/api/ipam/ip-addresses/?"+q.Encode(), nil, &ips); err != nil {
			t.Logf("cleanup: list IPs under %s: %v", cidr, err)
		}
		for _, ip := range ips.Results {
			if err := e.client.DeleteIP(ctx, ip.ID); err != nil {
				t.Logf("cleanup: delete IP %d: %v", ip.ID, err)
			}
		}
		if err := e.do(ctx, http.MethodDelete, fmt.Sprintf("/api/ipam/prefixes/%d/", created.ID), nil, nil); err != nil {
			t.Logf("cleanup: delete prefix %s: %v", cidr, err)
		}
	})
}

// TestE2EClaimLifecycle walks the full controller path against a live NetBox:
// the pool resolves and goes Ready, a claim yields an IPAddress whose address
// really exists in NetBox under the claim's UID, and deleting the claim
// releases the NetBox IP.
func TestE2EClaimLifecycle(t *testing.T) {
	env := e2eSetup(t)
	ctx := context.Background()
	const cidr = "198.51.100.0/29"
	env.stage(ctx, t, cidr)

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "e2e-credentials",
			Namespace: testNamespace,
		},
		StringData: map[string]string{"token": env.token},
	}
	if len(env.caPEM) > 0 {
		secret.StringData["ca.crt"] = string(env.caPEM)
	}
	require.NoError(t, k8sClient.Create(ctx, secret))
	t.Cleanup(func() {
		if err := k8sClient.Delete(ctx, secret); err != nil && !apierrors.IsNotFound(err) {
			t.Errorf("deleting secret: %v", err)
		}
	})

	pool := &v1alpha1.NetBoxIPPool{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "pool-e2e",
			Namespace: testNamespace,
		},
		Spec: v1alpha1.NetBoxPoolSpec{
			NetBox: v1alpha1.NetBoxInstance{
				URL:                  env.url,
				AuthScheme:           env.scheme,
				CredentialsSecretRef: v1alpha1.SecretReference{Name: secret.Name},
			},
			Selector:   v1alpha1.PrefixSelector{Prefix: cidr},
			Allocation: v1alpha1.AllocationSpec{Status: "active"},
		},
	}
	require.NoError(t, k8sClient.Create(ctx, pool))
	t.Cleanup(func() {
		if err := k8sClient.Delete(ctx, pool); err != nil && !apierrors.IsNotFound(err) {
			t.Errorf("deleting pool: %v", err)
		}
	})

	// The pool resolves the real prefix and reports capacity.
	require.Eventually(t, func() bool {
		p := &v1alpha1.NetBoxIPPool{}
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(pool), p); err != nil {
			return false
		}
		return poolIsReady(p)
	}, 30*time.Second, 250*time.Millisecond, "pool never became Ready")
	p := &v1alpha1.NetBoxIPPool{}
	require.NoError(t, k8sClient.Get(ctx, client.ObjectKeyFromObject(pool), p))
	assert.Equal(t, cidr, p.Status.CIDR)
	// The staged /29 is fresh, so the capacity read from NetBox's
	// available-ips endpoint is exactly its 6 usable addresses.
	require.NotNil(t, p.Status.Capacity)
	assert.Equal(t, v1alpha1.PoolCapacity{Total: 6, Used: 0, Available: 6}, *p.Status.Capacity)

	// A claim gets an IPAddress with an address inside the staged prefix.
	claim := newClaim("claim-e2e", pool.Name)
	require.NoError(t, k8sClient.Create(ctx, claim))
	address := &ipamv1.IPAddress{}
	require.Eventually(t, func() bool {
		return k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), address) == nil
	}, 30*time.Second, 250*time.Millisecond, "IPAddress never created")
	prefix := netip.MustParsePrefix(cidr)
	addr, err := netip.ParseAddr(address.Spec.Address)
	require.NoError(t, err)
	assert.True(t, prefix.Contains(addr), "allocated %s outside %s", addr, cidr)
	require.NotNil(t, address.Spec.Prefix)
	assert.Equal(t, int32(prefix.Bits()), *address.Spec.Prefix)

	// NetBox really holds that IP, keyed by the claim's UID.
	require.NoError(t, k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), claim))
	nbIP, err := env.client.FindIPByClaimUID(ctx, string(claim.UID))
	require.NoError(t, err, "allocated IP not found in NetBox by claim UID")
	assert.Equal(t, fmt.Sprintf("%s/%d", addr, prefix.Bits()), nbIP.Address)

	// Capacity read from NetBox reflects the allocation. The pool status only
	// refreshes every capacityRefreshInterval, so ask the client directly.
	nbPrefix, err := env.client.ResolvePrefix(ctx, netbox.PrefixSelector{Prefix: cidr})
	require.NoError(t, err)
	capacity, err := env.client.PrefixCapacity(ctx, nbPrefix)
	require.NoError(t, err)
	assert.Equal(t, &netbox.Capacity{Total: 6, Used: 1, Available: 5}, capacity)

	// Deleting the claim releases the NetBox IP.
	uid := string(claim.UID)
	require.NoError(t, k8sClient.Delete(ctx, claim))
	require.Eventually(t, func() bool {
		err := k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), &ipamv1.IPAddressClaim{})
		return apierrors.IsNotFound(err)
	}, 30*time.Second, 250*time.Millisecond, "claim never finished deleting")
	_, err = env.client.FindIPByClaimUID(ctx, uid)
	require.ErrorIs(t, err, netbox.ErrNotFound, "NetBox IP not released")

	// The released address is available again.
	capacity, err = env.client.PrefixCapacity(ctx, nbPrefix)
	require.NoError(t, err)
	assert.Equal(t, &netbox.Capacity{Total: 6, Used: 0, Available: 6}, capacity)
}
