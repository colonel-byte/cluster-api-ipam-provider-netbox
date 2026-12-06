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
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"strconv"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "github.com/colonel-byte/cluster-api-ipam-provider-netbox/api/v1alpha1"
	"github.com/colonel-byte/cluster-api-ipam-provider-netbox/internal/netbox"
)

// pool is what the shared reconciliation logic needs from either pool kind.
type pool interface {
	client.Object
	PoolSpec() *v1alpha1.NetBoxPoolSpec
	PoolStatus() *v1alpha1.NetBoxPoolStatus
}

// netboxClientFor builds a NetBox client from a pool's spec and credentials
// Secret. defaultNamespace is used when the secret reference carries none; a
// cluster-scoped pool has no default and must name one explicitly.
func netboxClientFor(ctx context.Context, c client.Client, p pool, defaultNamespace string) (netbox.Client, error) {
	spec := p.PoolSpec()
	// A namespaced pool may only reference objects in its own namespace: the
	// controller can read Secrets everywhere, so honoring a foreign namespace
	// would let a pool author send another namespace's token to a URL they
	// control. Cross-namespace references are for GlobalNetBoxIPPool, which
	// is gated by cluster-scoped RBAC.
	if poolNS := p.GetNamespace(); poolNS != "" {
		if s := spec.NetBox.CredentialsSecretRef.Namespace; s != "" && s != poolNS {
			return nil, fmt.Errorf("credentialsSecretRef.namespace %q: a namespaced pool can only reference a Secret in its own namespace", s)
		}
		if t := spec.NetBox.TLS; t != nil && t.Authority != nil && t.Authority.Namespace != "" && t.Authority.Namespace != poolNS {
			return nil, fmt.Errorf("tls.authority.namespace %q: a namespaced pool can only reference its own namespace", t.Authority.Namespace)
		}
	}
	ns := spec.NetBox.CredentialsSecretRef.Namespace
	if ns == "" {
		ns = defaultNamespace
	}
	if ns == "" {
		return nil, fmt.Errorf("credentialsSecretRef.namespace is required for a cluster-scoped pool")
	}
	secret := &corev1.Secret{}
	key := types.NamespacedName{Namespace: ns, Name: spec.NetBox.CredentialsSecretRef.Name}
	if err := c.Get(ctx, key, secret); err != nil {
		return nil, fmt.Errorf("fetching credentials secret %s: %w", key, err)
	}
	token := string(secret.Data["token"])
	if token == "" {
		return nil, fmt.Errorf("credentials secret %s has no \"token\" key", key)
	}

	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	ca := secret.Data["ca.crt"]
	caSource := fmt.Sprintf("credentials secret %s \"ca.crt\"", key)
	if t := spec.NetBox.TLS; t != nil {
		tlsConfig.InsecureSkipVerify = t.InsecureSkipVerify
		if t.Authority != nil {
			var err error
			if ca, caSource, err = fetchAuthority(ctx, c, t.Authority, defaultNamespace); err != nil {
				return nil, err
			}
		}
	}
	if len(ca) > 0 {
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(ca) {
			return nil, fmt.Errorf("%s is not parsable PEM", caSource)
		}
		tlsConfig.RootCAs = roots
	}

	timeout := 10 * time.Second
	if spec.NetBox.Timeout != nil {
		timeout = spec.NetBox.Timeout.Duration
	}

	return netbox.New(netbox.Config{
		BaseURL:       spec.NetBox.URL,
		Token:         token,
		AuthScheme:    spec.NetBox.AuthScheme,
		ClaimUIDField: claimUIDField(spec),
		HTTPClient: &http.Client{
			Timeout:   timeout,
			Transport: &http.Transport{TLSClientConfig: tlsConfig},
		},
		OnAPIResponse: func(method string, statusCode int) {
			netboxAPIRequests.WithLabelValues(method, strconv.Itoa(statusCode)).Inc()
		},
	})
}

// fetchAuthority reads the PEM CA bundle under the key "ca.crt" from the
// referenced ConfigMap or Secret. The reference's namespace defaults the same
// way the credentials Secret's does.
func fetchAuthority(ctx context.Context, c client.Client, ref *v1alpha1.AuthorityReference, defaultNamespace string) ([]byte, string, error) {
	ns := ref.Namespace
	if ns == "" {
		ns = defaultNamespace
	}
	if ns == "" {
		return nil, "", fmt.Errorf("tls.authority.namespace is required for a cluster-scoped pool")
	}
	key := types.NamespacedName{Namespace: ns, Name: ref.Name}
	var data []byte
	switch ref.Kind {
	case "ConfigMap":
		cm := &corev1.ConfigMap{}
		if err := c.Get(ctx, key, cm); err != nil {
			return nil, "", fmt.Errorf("fetching tls.authority ConfigMap %s: %w", key, err)
		}
		data = []byte(cm.Data["ca.crt"])
		if len(data) == 0 {
			data = cm.BinaryData["ca.crt"]
		}
	default: // "Secret", the CRD default
		s := &corev1.Secret{}
		if err := c.Get(ctx, key, s); err != nil {
			return nil, "", fmt.Errorf("fetching tls.authority Secret %s: %w", key, err)
		}
		data = s.Data["ca.crt"]
	}
	source := fmt.Sprintf("tls.authority %s \"ca.crt\"", key)
	if len(data) == 0 {
		return nil, "", fmt.Errorf("%s is missing or empty", source)
	}
	return data, source, nil
}

// claimUIDField returns the custom field used for idempotency tracking.
func claimUIDField(spec *v1alpha1.NetBoxPoolSpec) string {
	if spec.Allocation.ClaimIDCustomField != "" {
		return spec.Allocation.ClaimIDCustomField
	}
	return "capi_claim_uid"
}

// prefixSelectorOf converts the CRD selector into the client's selector.
func prefixSelectorOf(spec *v1alpha1.NetBoxPoolSpec) netbox.PrefixSelector {
	return netbox.PrefixSelector{
		PrefixID: spec.Selector.PrefixID,
		Prefix:   spec.Selector.Prefix,
		VRF:      spec.Selector.VRF,
		Tenant:   spec.Selector.Tenant,
		Site:     spec.Selector.Site,
		Tags:     spec.Selector.Tags,
	}
}

// resolveGateway applies the pool's gateway configuration to the resolved
// prefix's or range's custom fields: an explicit address wins, then a custom
// field. An empty result is valid - claims are handed no gateway.
func resolveGateway(spec *v1alpha1.NetBoxPoolSpec, customFields map[string]any) (string, error) {
	if spec.Gateway == nil {
		return "", nil
	}
	if spec.Gateway.Address != "" {
		return spec.Gateway.Address, nil
	}
	if cf := spec.Gateway.FromCustomField; cf != "" {
		v, ok := customFields[cf]
		if !ok || v == nil {
			return "", fmt.Errorf("resolved pool object has no custom field %q", cf)
		}
		s, ok := v.(string)
		if !ok || s == "" {
			return "", fmt.Errorf("resolved pool object custom field %q is not a non-empty string", cf)
		}
		return s, nil
	}
	return "", nil
}
