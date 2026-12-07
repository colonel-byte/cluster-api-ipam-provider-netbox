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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ipamv1 "sigs.k8s.io/cluster-api/api/ipam/v1beta2"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "github.com/colonel-byte/cluster-api-ipam-provider-netbox/api/v1alpha1"
)

// stubGetClient serves Secrets and ConfigMaps from a map; every other
// client.Client method panics via the embedded nil interface.
type stubGetClient struct {
	client.Client
	secrets    map[string]*corev1.Secret
	configMaps map[string]*corev1.ConfigMap
}

func (s stubGetClient) Get(_ context.Context, key client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
	switch o := obj.(type) {
	case *corev1.Secret:
		if found, ok := s.secrets[key.String()]; ok {
			*o = *found
			return nil
		}
		return apierrors.NewNotFound(schema.GroupResource{Resource: "secrets"}, key.Name)
	case *corev1.ConfigMap:
		if found, ok := s.configMaps[key.String()]; ok {
			*o = *found
			return nil
		}
		return apierrors.NewNotFound(schema.GroupResource{Resource: "configmaps"}, key.Name)
	}
	return apierrors.NewNotFound(schema.GroupResource{}, key.Name)
}

func selfSignedPEM(t *testing.T) []byte {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func poolWithTLS(tls *v1alpha1.TLSSpec) pool {
	p := &v1alpha1.NetBoxIPPool{}
	p.Namespace = "ns"
	p.Spec = v1alpha1.NetBoxPoolSpec{
		NetBox: v1alpha1.NetBoxInstance{
			URL:                  "https://netbox.example.com",
			CredentialsSecretRef: v1alpha1.SecretReference{Name: "creds"},
			TLS:                  tls,
		},
	}
	return p
}

func TestNetboxClientForTLSAuthority(t *testing.T) {
	caPEM := selfSignedPEM(t)
	creds := &corev1.Secret{Data: map[string][]byte{"token": []byte("tok")}}

	tests := []struct {
		name       string
		tls        *v1alpha1.TLSSpec
		creds      *corev1.Secret
		secrets    map[string]*corev1.Secret
		configMaps map[string]*corev1.ConfigMap
		wantErr    string
	}{
		{
			name:  "authority secret",
			tls:   &v1alpha1.TLSSpec{Authority: &v1alpha1.AuthorityReference{Name: "ca"}},
			creds: creds,
			secrets: map[string]*corev1.Secret{
				"ns/ca": {Data: map[string][]byte{"ca.crt": caPEM}},
			},
		},
		{
			name:  "authority configmap",
			tls:   &v1alpha1.TLSSpec{Authority: &v1alpha1.AuthorityReference{Kind: "ConfigMap", Name: "ca"}},
			creds: creds,
			configMaps: map[string]*corev1.ConfigMap{
				"ns/ca": {Data: map[string]string{"ca.crt": string(caPEM)}},
			},
		},
		{
			name:  "authority configmap binaryData",
			tls:   &v1alpha1.TLSSpec{Authority: &v1alpha1.AuthorityReference{Kind: "ConfigMap", Name: "ca"}},
			creds: creds,
			configMaps: map[string]*corev1.ConfigMap{
				"ns/ca": {BinaryData: map[string][]byte{"ca.crt": caPEM}},
			},
		},
		{
			name: "authority overrides bad credentials ca.crt",
			tls:  &v1alpha1.TLSSpec{Authority: &v1alpha1.AuthorityReference{Name: "ca"}},
			creds: &corev1.Secret{Data: map[string][]byte{
				"token":  []byte("tok"),
				"ca.crt": []byte("not pem"),
			}},
			secrets: map[string]*corev1.Secret{
				"ns/ca": {Data: map[string][]byte{"ca.crt": caPEM}},
			},
		},
		{
			name:  "authority explicit own namespace",
			tls:   &v1alpha1.TLSSpec{Authority: &v1alpha1.AuthorityReference{Name: "ca", Namespace: "ns"}},
			creds: creds,
			secrets: map[string]*corev1.Secret{
				"ns/ca": {Data: map[string][]byte{"ca.crt": caPEM}},
			},
		},
		{
			name:    "authority foreign namespace rejected on a namespaced pool",
			tls:     &v1alpha1.TLSSpec{Authority: &v1alpha1.AuthorityReference{Name: "ca", Namespace: "other"}},
			creds:   creds,
			wantErr: "can only reference its own namespace",
		},
		{
			name:    "authority secret missing",
			tls:     &v1alpha1.TLSSpec{Authority: &v1alpha1.AuthorityReference{Name: "nope"}},
			creds:   creds,
			wantErr: "fetching tls.authority Secret",
		},
		{
			name:  "authority key missing",
			tls:   &v1alpha1.TLSSpec{Authority: &v1alpha1.AuthorityReference{Name: "ca"}},
			creds: creds,
			secrets: map[string]*corev1.Secret{
				"ns/ca": {Data: map[string][]byte{"wrong": caPEM}},
			},
			wantErr: "missing or empty",
		},
		{
			name:  "authority unparsable PEM",
			tls:   &v1alpha1.TLSSpec{Authority: &v1alpha1.AuthorityReference{Name: "ca"}},
			creds: creds,
			secrets: map[string]*corev1.Secret{
				"ns/ca": {Data: map[string][]byte{"ca.crt": []byte("not pem")}},
			},
			wantErr: "not parsable PEM",
		},
		{
			name: "credentials ca.crt still works without tls",
			tls:  nil,
			creds: &corev1.Secret{Data: map[string][]byte{
				"token":  []byte("tok"),
				"ca.crt": caPEM,
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			secrets := map[string]*corev1.Secret{"ns/creds": tt.creds}
			for k, v := range tt.secrets {
				secrets[k] = v
			}
			c := stubGetClient{secrets: secrets, configMaps: tt.configMaps}
			got, err := netboxClientFor(context.Background(), c, poolWithTLS(tt.tls), "ns")
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.NotNil(t, got)
		})
	}
}

func TestNamespacedPoolCannotUseForeignCredentialsSecret(t *testing.T) {
	p := poolWithTLS(nil)
	p.PoolSpec().NetBox.CredentialsSecretRef.Namespace = "other"
	c := stubGetClient{secrets: map[string]*corev1.Secret{
		"other/creds": {Data: map[string][]byte{"token": []byte("tok")}},
	}}
	_, err := netboxClientFor(context.Background(), c, p, "ns")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "can only reference a Secret in its own namespace")
}

func TestFetchAuthorityClusterScopedNeedsNamespace(t *testing.T) {
	_, _, err := fetchAuthority(context.Background(), stubGetClient{}, &v1alpha1.AuthorityReference{Name: "ca"}, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "tls.authority.namespace is required")
}

type stubClaimGetClient struct {
	client.Client
	claim *ipamv1.IPAddressClaim
}

func (s stubClaimGetClient) Get(_ context.Context, key client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
	c, ok := obj.(*ipamv1.IPAddressClaim)
	if !ok || s.claim == nil || key.Namespace != s.claim.Namespace || key.Name != s.claim.Name {
		return apierrors.NewNotFound(schema.GroupResource{Group: "ipam.cluster.x-k8s.io", Resource: "ipaddressclaims"}, key.Name)
	}
	s.claim.DeepCopyInto(c)
	return nil
}

func TestClaimReconcilerIgnoresNonNetBoxPool(t *testing.T) {
	claim := &ipamv1.IPAddressClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "other-claim", Namespace: "default"},
		Spec: ipamv1.IPAddressClaimSpec{
			PoolRef: ipamv1.IPPoolReference{
				APIGroup: "ipam.cluster.x-k8s.io",
				Kind:     "InClusterIPPool",
				Name:     "some-pool",
			},
		},
	}
	r := &ClaimReconciler{Client: stubClaimGetClient{claim: claim}}

	res, err := r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: "other-claim", Namespace: "default"},
	})
	require.NoError(t, err)
	assert.Equal(t, ctrl.Result{}, res)
}
