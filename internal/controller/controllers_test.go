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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	ipamv1 "sigs.k8s.io/cluster-api/api/ipam/v1beta2"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"

	v1alpha1 "github.com/colonel-byte/cluster-api-ipam-provider-netbox/api/v1alpha1"
)

const testNamespace = "default"

// newPoolFixture stands up a mock NetBox plus a Secret and NetBoxIPPool
// pointing at it, and waits for the pool to go Ready.
func newPoolFixture(t *testing.T, name string, releaseAction string) *mockNetBox {
	t.Helper()
	ctx := context.Background()

	mock := newMockNetBox(42, "10.20.0.0/24", map[string]any{"gateway": "10.20.0.1"})
	t.Cleanup(mock.close)

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name + "-credentials",
			Namespace: testNamespace,
		},
		StringData: map[string]string{"token": "test-token"},
	}
	require.NoError(t, k8sClient.Create(ctx, secret))
	t.Cleanup(func() {
		if err := k8sClient.Delete(ctx, secret); err != nil && !apierrors.IsNotFound(err) {
			t.Errorf("deleting secret: %v", err)
		}
	})

	pool := &v1alpha1.NetBoxIPPool{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: testNamespace,
		},
		Spec: v1alpha1.NetBoxPoolSpec{
			NetBox: v1alpha1.NetBoxInstance{
				URL:                  mock.srv.URL,
				CredentialsSecretRef: v1alpha1.SecretReference{Name: secret.Name},
			},
			Selector: v1alpha1.PrefixSelector{Prefix: "10.20.0.0/24"},
			Gateway:  &v1alpha1.GatewaySpec{FromCustomField: "gateway"},
			Allocation: v1alpha1.AllocationSpec{
				Status:        "active",
				Tags:          []string{"cluster-api"},
				ReleaseAction: releaseAction,
			},
		},
	}
	require.NoError(t, k8sClient.Create(ctx, pool))
	t.Cleanup(func() {
		if err := k8sClient.Delete(ctx, pool); err != nil && !apierrors.IsNotFound(err) {
			t.Errorf("deleting pool: %v", err)
		}
	})

	require.Eventually(t, func() bool {
		p := &v1alpha1.NetBoxIPPool{}
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(pool), p); err != nil {
			return false
		}
		return poolIsReady(p)
	}, 10*time.Second, 100*time.Millisecond, "pool never became Ready")
	return mock
}

func newClaim(name, poolName string) *ipamv1.IPAddressClaim {
	return &ipamv1.IPAddressClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: testNamespace,
		},
		Spec: ipamv1.IPAddressClaimSpec{
			PoolRef: ipamv1.IPPoolReference{
				APIGroup: v1alpha1.GroupVersion.Group,
				Kind:     "NetBoxIPPool",
				Name:     poolName,
			},
		},
	}
}

func TestPoolReconciliation(t *testing.T) {
	if testing.Short() {
		t.Skip("envtest suite")
	}
	ctx := context.Background()
	newPoolFixture(t, "pool-status", "")

	p := &v1alpha1.NetBoxIPPool{}
	require.NoError(t, k8sClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: "pool-status"}, p))
	assert.Equal(t, int64(42), p.Status.ResolvedPrefixID)
	assert.Equal(t, "10.20.0.0/24", p.Status.CIDR)
	assert.Equal(t, "10.20.0.1", p.Status.Gateway)
	require.NotNil(t, p.Status.Capacity)
	assert.Equal(t, int64(254), p.Status.Capacity.Total)
}

func TestClaimAllocateAndRelease(t *testing.T) {
	if testing.Short() {
		t.Skip("envtest suite")
	}
	ctx := context.Background()
	mock := newPoolFixture(t, "pool-alloc", "")

	claim := newClaim("claim-alloc", "pool-alloc")
	require.NoError(t, k8sClient.Create(ctx, claim))

	// The claim gets an IPAddress with the first free IP from the mock.
	address := &ipamv1.IPAddress{}
	require.Eventually(t, func() bool {
		return k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), address) == nil
	}, 10*time.Second, 100*time.Millisecond, "IPAddress never created")
	assert.Equal(t, "10.20.0.2", address.Spec.Address)
	require.NotNil(t, address.Spec.Prefix)
	assert.Equal(t, int32(24), *address.Spec.Prefix)
	assert.Equal(t, "10.20.0.1", address.Spec.Gateway)
	assert.Equal(t, "pool-alloc", address.Spec.PoolRef.Name)

	// The claim's status references the address.
	require.Eventually(t, func() bool {
		c := &ipamv1.IPAddressClaim{}
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), c); err != nil {
			return false
		}
		return c.Status.AddressRef.Name == address.Name
	}, 10*time.Second, 100*time.Millisecond, "claim.status.addressRef never set")

	// NetBox carries the claim UID in the idempotency custom field.
	c := &ipamv1.IPAddressClaim{}
	require.NoError(t, k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), c))
	nbIP := mock.findByUID(string(c.UID))
	require.NotNil(t, nbIP, "allocated IP not tagged with claim UID in NetBox")
	assert.Equal(t, "10.20.0.2/24", nbIP.Address)

	// Re-reconciling the claim does not allocate again: the UID lookup
	// finds the existing NetBox IP (crash-recovery idempotency).
	allocsBefore := mock.allocationCalls()
	require.NoError(t, k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), c))
	if c.Annotations == nil {
		c.Annotations = map[string]string{}
	}
	c.Annotations["test/poke"] = "1"
	require.NoError(t, k8sClient.Update(ctx, c))
	require.Eventually(t, func() bool {
		cc := &ipamv1.IPAddressClaim{}
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), cc); err != nil {
			return false
		}
		return cc.Status.AddressRef.Name == address.Name
	}, 5*time.Second, 100*time.Millisecond)
	assert.Equal(t, allocsBefore, mock.allocationCalls(), "re-reconcile allocated a second IP")

	// Deleting the claim releases the NetBox IP and removes the
	// IPAddress; a second delete observing 404s is tolerated by design.
	uid := string(c.UID)
	require.NoError(t, k8sClient.Delete(ctx, claim))
	require.Eventually(t, func() bool {
		err := k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), &ipamv1.IPAddressClaim{})
		return apierrors.IsNotFound(err)
	}, 10*time.Second, 100*time.Millisecond, "claim never finished deleting")
	assert.Nil(t, mock.findByUID(uid), "NetBox IP not released")
	require.Eventually(t, func() bool {
		err := k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), &ipamv1.IPAddress{})
		return apierrors.IsNotFound(err)
	}, 10*time.Second, 100*time.Millisecond, "IPAddress never deleted")
}

func TestClaimReleaseDeprecates(t *testing.T) {
	if testing.Short() {
		t.Skip("envtest suite")
	}
	ctx := context.Background()
	mock := newPoolFixture(t, "pool-deprecate", "deprecate")

	claim := newClaim("claim-deprecate", "pool-deprecate")
	require.NoError(t, k8sClient.Create(ctx, claim))

	require.Eventually(t, func() bool {
		return k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), &ipamv1.IPAddress{}) == nil
	}, 10*time.Second, 100*time.Millisecond, "IPAddress never created")

	c := &ipamv1.IPAddressClaim{}
	require.NoError(t, k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), c))
	uid := string(c.UID)

	require.NoError(t, k8sClient.Delete(ctx, claim))
	require.Eventually(t, func() bool {
		err := k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), &ipamv1.IPAddressClaim{})
		return apierrors.IsNotFound(err)
	}, 10*time.Second, 100*time.Millisecond, "claim never finished deleting")

	nbIP := mock.findByUID(uid)
	require.NotNil(t, nbIP, "deprecate must keep the NetBox IP")
	assert.Equal(t, "deprecated", nbIP.Status["value"])
}

func TestClaimDriftCorrected(t *testing.T) {
	if testing.Short() {
		t.Skip("envtest suite")
	}
	ctx := context.Background()
	mock := newPoolFixture(t, "pool-drift", "")

	claim := newClaim("claim-drift", "pool-drift")
	require.NoError(t, k8sClient.Create(ctx, claim))
	require.Eventually(t, func() bool {
		return k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), &ipamv1.IPAddress{}) == nil
	}, 10*time.Second, 100*time.Millisecond, "IPAddress never created")

	c := &ipamv1.IPAddressClaim{}
	require.NoError(t, k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), c))
	uid := string(c.UID)

	// Drift the NetBox IP out of band: status, dns_name, and tags.
	require.True(t, mock.mutateIP(uid, func(ip *mockIP) {
		ip.Status = map[string]any{"value": "reserved"}
		ip.DNSName = "edited-by-hand.example.com"
		ip.Tags = nil
	}))

	// Poke the claim so it reconciles again.
	c.Annotations = map[string]string{"test/poke": "drift"}
	require.NoError(t, k8sClient.Update(ctx, c))

	require.Eventually(t, func() bool {
		ip := mock.findByUID(uid)
		return ip != nil &&
			ip.Status["value"] == "active" &&
			ip.DNSName == "" &&
			len(ip.Tags) == 1 && ip.Tags[0]["name"] == "cluster-api"
	}, 10*time.Second, 100*time.Millisecond, "drifted NetBox IP never corrected")
	assert.NotNil(t, mock.findByUID(uid), "drift correction must not reallocate")
}

func TestPoolIsReadyRequiresCurrentGeneration(t *testing.T) {
	p := &v1alpha1.NetBoxIPPool{}
	p.Generation = 2
	p.Status.Conditions = []metav1.Condition{
		{
			Type:               v1alpha1.ConditionReady,
			Status:             metav1.ConditionTrue,
			Reason:             "Ready",
			ObservedGeneration: 1,
		},
	}
	assert.False(t, poolIsReady(p), "Ready from an older generation must not count")
	p.Status.Conditions[0].ObservedGeneration = 2
	assert.True(t, poolIsReady(p))
}

func TestDesiredIPRequest(t *testing.T) {
	spec := &v1alpha1.NetBoxPoolSpec{
		Allocation: v1alpha1.AllocationSpec{
			Status: "active",
			Tags:   []string{"cluster-api"},
		},
	}
	tests := []struct {
		name        string
		annotations map[string]string
		template    string
		ownerName   string
		wantStatus  string
		wantDNS     string
		wantDesc    string
		wantErr     bool
	}{
		{
			name:        "no annotations uses pool defaults",
			annotations: nil,
			wantStatus:  "active",
			wantDNS:     "",
			wantDesc:    "cluster-api claim default/claim-a",
		},
		{
			name: "annotations override",
			annotations: map[string]string{
				dnsNameAnnotation:     "node-1.example.com",
				descriptionAnnotation: "machine node-1",
				statusAnnotation:      "reserved",
			},
			wantStatus: "reserved",
			wantDNS:    "node-1.example.com",
			wantDesc:   "machine node-1",
		},
		{
			name: "invalid status rejected",
			annotations: map[string]string{
				statusAnnotation: "deprecated",
			},
			wantErr: true,
		},
		{
			name:       "template uses owner reference name",
			template:   "{{ .Hostname }}.cluster.example.com",
			ownerName:  "node-1",
			wantStatus: "active",
			wantDNS:    "node-1.cluster.example.com",
			wantDesc:   "cluster-api claim default/claim-a",
		},
		{
			name:       "template falls back to claim name",
			template:   "{{ .Hostname }}.cluster.example.com",
			wantStatus: "active",
			wantDNS:    "claim-a.cluster.example.com",
			wantDesc:   "cluster-api claim default/claim-a",
		},
		{
			name: "annotation wins over template",
			annotations: map[string]string{
				dnsNameAnnotation: "node-1.example.com",
			},
			template:   "{{ .Hostname }}.cluster.example.com",
			ownerName:  "node-1",
			wantStatus: "active",
			wantDNS:    "node-1.example.com",
			wantDesc:   "cluster-api claim default/claim-a",
		},
		{
			name:     "unknown template field rejected",
			template: "{{ .Nope }}.cluster.example.com",
			wantErr:  true,
		},
		{
			name:     "bad template syntax rejected",
			template: "{{ .Hostname",
			wantErr:  true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			claim := newClaim("claim-a", "pool-a")
			claim.UID = "uid-1"
			claim.Annotations = tt.annotations
			if tt.ownerName != "" {
				claim.OwnerReferences = []metav1.OwnerReference{{
					APIVersion: "vmware.infrastructure.cluster.x-k8s.io/v1beta1",
					Kind:       "VSphereVM",
					Name:       tt.ownerName,
					UID:        "owner-uid-1",
				}}
			}
			caseSpec := spec.DeepCopy()
			caseSpec.Allocation.DNSNameTemplate = tt.template
			got, err := desiredIPRequest(claim, caseSpec, string(claim.UID))
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantStatus, got.Status)
			assert.Equal(t, tt.wantDNS, got.DNSName)
			assert.Equal(t, tt.wantDesc, got.Description)
			assert.Equal(t, map[string]any{"capi_claim_uid": "uid-1"}, got.CustomFields)
		})
	}
}

func TestClaimAnnotationsWrittenAndUpdated(t *testing.T) {
	if testing.Short() {
		t.Skip("envtest suite")
	}
	ctx := context.Background()
	mock := newPoolFixture(t, "pool-annotations", "")

	claim := newClaim("claim-annotations", "pool-annotations")
	claim.Annotations = map[string]string{
		dnsNameAnnotation:     "node-1.example.com",
		descriptionAnnotation: "machine node-1",
		statusAnnotation:      "reserved",
	}
	require.NoError(t, k8sClient.Create(ctx, claim))
	require.Eventually(t, func() bool {
		return k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), &ipamv1.IPAddress{}) == nil
	}, 10*time.Second, 100*time.Millisecond, "IPAddress never created")

	c := &ipamv1.IPAddressClaim{}
	require.NoError(t, k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), c))
	uid := string(c.UID)

	ip := mock.findByUID(uid)
	require.NotNil(t, ip)
	assert.Equal(t, "node-1.example.com", ip.DNSName)
	assert.Equal(t, "machine node-1", ip.Description)
	assert.Equal(t, "reserved", ip.Status["value"])

	// Changing an annotation on the live claim updates the NetBox IP via
	// the drift-correction path.
	c.Annotations[dnsNameAnnotation] = "node-1.renamed.example.com"
	require.NoError(t, k8sClient.Update(ctx, c))
	require.Eventually(t, func() bool {
		ip := mock.findByUID(uid)
		return ip != nil && ip.DNSName == "node-1.renamed.example.com"
	}, 10*time.Second, 100*time.Millisecond, "annotation change never reached NetBox")
}

func TestExactAddressValidation(t *testing.T) {
	pool := &v1alpha1.NetBoxIPPool{}
	pool.Status.CIDR = "10.20.0.0/24"
	newHandler := func(annotations map[string]string) *netboxClaimHandler {
		claim := newClaim("claim-x", "pool-x")
		claim.Annotations = annotations
		return &netboxClaimHandler{claim: claim, pool: pool}
	}

	tests := []struct {
		name        string
		annotations map[string]string
		want        string
		wantErr     bool
	}{
		{
			name: "annotation inside the prefix",
			annotations: map[string]string{
				ipAddressAnnotation: "10.20.0.100",
			},
			want: "10.20.0.100/24",
		},
		{
			name: "annotation outside the prefix",
			annotations: map[string]string{
				ipAddressAnnotation: "10.30.0.1",
			},
			wantErr: true,
		},
		{
			name: "annotation not an IP",
			annotations: map[string]string{
				ipAddressAnnotation: "not-an-ip",
			},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := newHandler(tt.annotations).exactAddress(context.Background(), nil)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestClaimSpecificIPAnnotation(t *testing.T) {
	if testing.Short() {
		t.Skip("envtest suite")
	}
	ctx := context.Background()
	mock := newPoolFixture(t, "pool-specific", "")

	claim := newClaim("claim-specific", "pool-specific")
	claim.Annotations = map[string]string{ipAddressAnnotation: "10.20.0.200"}
	require.NoError(t, k8sClient.Create(ctx, claim))

	address := &ipamv1.IPAddress{}
	require.Eventually(t, func() bool {
		return k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), address) == nil
	}, 10*time.Second, 100*time.Millisecond, "IPAddress never created")
	assert.Equal(t, "10.20.0.200", address.Spec.Address)

	c := &ipamv1.IPAddressClaim{}
	require.NoError(t, k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), c))
	ip := mock.findByUID(string(c.UID))
	require.NotNil(t, ip)
	assert.Equal(t, "10.20.0.200/24", ip.Address)
}

func TestClaimRecoversManuallyDeletedNetBoxIP(t *testing.T) {
	if testing.Short() {
		t.Skip("envtest suite")
	}
	ctx := context.Background()
	mock := newPoolFixture(t, "pool-recover", "")

	claim := newClaim("claim-recover", "pool-recover")
	require.NoError(t, k8sClient.Create(ctx, claim))
	address := &ipamv1.IPAddress{}
	require.Eventually(t, func() bool {
		return k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), address) == nil
	}, 10*time.Second, 100*time.Millisecond, "IPAddress never created")

	c := &ipamv1.IPAddressClaim{}
	require.NoError(t, k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), c))
	uid := string(c.UID)

	// Delete the IP in NetBox out of band, then poke the claim. The
	// controller must re-reserve the exact address the IPAddress already
	// hands out, not allocate the next free one.
	deleted := mock.deleteByUID(uid)
	require.NotEmpty(t, deleted)
	c.Annotations = map[string]string{"test/poke": "recover"}
	require.NoError(t, k8sClient.Update(ctx, c))

	require.Eventually(t, func() bool {
		ip := mock.findByUID(uid)
		return ip != nil && ip.Address == deleted
	}, 10*time.Second, 100*time.Millisecond, "NetBox IP never re-reserved at the same address")
	stable := &ipamv1.IPAddress{}
	require.NoError(t, k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), stable))
	assert.Equal(t, address.Spec.Address, stable.Spec.Address, "recovery must not move the claim's address")
}

// newRangePoolFixture is newPoolFixture for a pool backed by a NetBox IP
// range (10.20.0.50-10.20.0.59) instead of a prefix.
func newRangePoolFixture(t *testing.T, name string) *mockNetBox {
	t.Helper()
	ctx := context.Background()

	mock := newMockNetBoxWithRange(42, 7, "10.20.0.0/24", "10.20.0.50", "10.20.0.59", map[string]any{"gateway": "10.20.0.1"})
	t.Cleanup(mock.close)

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name + "-credentials",
			Namespace: testNamespace,
		},
		StringData: map[string]string{"token": "test-token"},
	}
	require.NoError(t, k8sClient.Create(ctx, secret))
	t.Cleanup(func() {
		if err := k8sClient.Delete(ctx, secret); err != nil && !apierrors.IsNotFound(err) {
			t.Errorf("deleting secret: %v", err)
		}
	})

	pool := &v1alpha1.NetBoxIPPool{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: testNamespace,
		},
		Spec: v1alpha1.NetBoxPoolSpec{
			NetBox: v1alpha1.NetBoxInstance{
				URL:                  mock.srv.URL,
				CredentialsSecretRef: v1alpha1.SecretReference{Name: secret.Name},
			},
			Selector: v1alpha1.PrefixSelector{IPRangeID: 7},
			Gateway:  &v1alpha1.GatewaySpec{FromCustomField: "gateway"},
			Allocation: v1alpha1.AllocationSpec{
				Status: "active",
				Tags:   []string{"cluster-api"},
			},
		},
	}
	require.NoError(t, k8sClient.Create(ctx, pool))
	t.Cleanup(func() {
		if err := k8sClient.Delete(ctx, pool); err != nil && !apierrors.IsNotFound(err) {
			t.Errorf("deleting pool: %v", err)
		}
	})

	require.Eventually(t, func() bool {
		p := &v1alpha1.NetBoxIPPool{}
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(pool), p); err != nil {
			return false
		}
		return poolIsReady(p)
	}, 10*time.Second, 100*time.Millisecond, "range pool never became Ready")
	return mock
}

func TestRangePoolReconciliation(t *testing.T) {
	if testing.Short() {
		t.Skip("envtest suite")
	}
	ctx := context.Background()
	newRangePoolFixture(t, "pool-range-status")

	p := &v1alpha1.NetBoxIPPool{}
	require.NoError(t, k8sClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: "pool-range-status"}, p))
	assert.Equal(t, int64(7), p.Status.ResolvedIPRangeID)
	assert.Equal(t, int64(0), p.Status.ResolvedPrefixID)
	assert.Equal(t, "10.20.0.0/24", p.Status.CIDR)
	assert.Equal(t, "10.20.0.1", p.Status.Gateway)
	require.NotNil(t, p.Status.Capacity)
	assert.Equal(t, int64(10), p.Status.Capacity.Total)
	assert.Equal(t, int64(10), p.Status.Capacity.Available)
}

func TestClaimAllocateFromRange(t *testing.T) {
	if testing.Short() {
		t.Skip("envtest suite")
	}
	ctx := context.Background()
	mock := newRangePoolFixture(t, "pool-range-alloc")

	claim := newClaim("claim-range", "pool-range-alloc")
	require.NoError(t, k8sClient.Create(ctx, claim))

	address := &ipamv1.IPAddress{}
	require.Eventually(t, func() bool {
		return k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), address) == nil
	}, 10*time.Second, 100*time.Millisecond, "IPAddress never created")
	assert.Equal(t, "10.20.0.50", address.Spec.Address, "first allocation must come from the range start")
	require.NotNil(t, address.Spec.Prefix)
	assert.Equal(t, int32(24), *address.Spec.Prefix)
	assert.Equal(t, "10.20.0.1", address.Spec.Gateway)

	c := &ipamv1.IPAddressClaim{}
	require.NoError(t, k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), c))
	require.NotNil(t, mock.findByUID(string(c.UID)))

	// Deleting the claim releases the range-allocated IP too.
	require.NoError(t, k8sClient.Delete(ctx, claim))
	require.Eventually(t, func() bool {
		err := k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), &ipamv1.IPAddressClaim{})
		return apierrors.IsNotFound(err)
	}, 10*time.Second, 100*time.Millisecond, "claim never finished deleting")
	assert.Nil(t, mock.findByUID(string(c.UID)), "NetBox IP not released")
}

// counterValue sums a counter's samples across label values from the
// controller-runtime registry.
func counterValue(t *testing.T, name string) float64 {
	t.Helper()
	families, err := ctrlmetrics.Registry.Gather()
	require.NoError(t, err)
	var sum float64
	for _, mf := range families {
		if mf.GetName() != name {
			continue
		}
		for _, m := range mf.GetMetric() {
			sum += m.GetCounter().GetValue()
		}
	}
	return sum
}

func TestMetricsCountAllocationsAndAPIRequests(t *testing.T) {
	if testing.Short() {
		t.Skip("envtest suite")
	}
	ctx := context.Background()
	newPoolFixture(t, "pool-metrics", "")

	allocsBefore := counterValue(t, "ip_allocations_total")
	requestsBefore := counterValue(t, "netbox_api_requests_total")

	claim := newClaim("claim-metrics", "pool-metrics")
	require.NoError(t, k8sClient.Create(ctx, claim))
	require.Eventually(t, func() bool {
		return k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), &ipamv1.IPAddress{}) == nil
	}, 10*time.Second, 100*time.Millisecond, "IPAddress never created")

	assert.GreaterOrEqual(t, counterValue(t, "ip_allocations_total"), allocsBefore+1)
	assert.Greater(t, counterValue(t, "netbox_api_requests_total"), requestsBefore)
}

// TestClaimNonNetBoxPoolIgnored covers the issue where claims referencing
// another provider's pool were enqueued via the Cluster watch and failed with
// "unsupported pool kind", mutating finalizers on claims this provider does
// not own. Such a claim must stay untouched and delete cleanly.
func TestClaimNonNetBoxPoolIgnored(t *testing.T) {
	if testing.Short() {
		t.Skip("envtest suite")
	}
	ctx := context.Background()

	cluster := &clusterv1.Cluster{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "ignore-cluster",
			Namespace: testNamespace,
		},
		// The CRD requires spec; an all-zero ClusterSpec is omitted by
		// omitempty, so set one inert field.
		Spec: clusterv1.ClusterSpec{
			ControlPlaneEndpoint: clusterv1.APIEndpoint{Host: "localhost", Port: 6443},
		},
	}
	claim := &ipamv1.IPAddressClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "claim-other-provider",
			Namespace: testNamespace,
		},
		Spec: ipamv1.IPAddressClaimSpec{
			ClusterName: cluster.Name,
			PoolRef: ipamv1.IPPoolReference{
				APIGroup: "ipam.cluster.x-k8s.io",
				Kind:     "InClusterIPPool",
				Name:     "some-pool",
			},
		},
	}
	require.NoError(t, k8sClient.Create(ctx, claim))
	// Creating the Cluster fires the Cluster watch; its mapper must skip the
	// non-NetBox claim.
	require.NoError(t, k8sClient.Create(ctx, cluster))
	t.Cleanup(func() {
		if err := k8sClient.Delete(ctx, cluster); err != nil && !apierrors.IsNotFound(err) {
			t.Errorf("deleting cluster: %v", err)
		}
	})

	require.Never(t, func() bool {
		c := &ipamv1.IPAddressClaim{}
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), c); err != nil {
			return true
		}
		return len(c.Finalizers) > 0
	}, 3*time.Second, 250*time.Millisecond, "non-NetBox claim was mutated")
	err := k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), &ipamv1.IPAddress{})
	assert.True(t, apierrors.IsNotFound(err), "IPAddress created for a non-NetBox claim")

	require.NoError(t, k8sClient.Delete(ctx, claim))
	require.Eventually(t, func() bool {
		return apierrors.IsNotFound(k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), &ipamv1.IPAddressClaim{}))
	}, 5*time.Second, 100*time.Millisecond, "claim stuck on a finalizer")
}

// TestClaimSurvivesNewUID covers what `clusterctl move` leaves in the target
// cluster: a claim re-created under a new UID next to an IPAddress that kept
// its allocation-id annotation. The claim must keep its NetBox IP and release
// it on delete.
func TestClaimSurvivesNewUID(t *testing.T) {
	if testing.Short() {
		t.Skip("envtest suite")
	}
	ctx := context.Background()
	mock := newPoolFixture(t, "pool-move", "")

	// What the source cluster's controller left in NetBox.
	const sourceUID = "uid-from-source-cluster"
	mock.mu.Lock()
	mock.ips[1] = &mockIP{
		ID:           1,
		Address:      "10.20.0.9/24",
		Status:       map[string]any{"value": "active"},
		Description:  "cluster-api claim default/claim-move",
		Tags:         []map[string]any{{"name": "cluster-api"}},
		CustomFields: map[string]any{"capi_claim_uid": sourceUID},
	}
	mock.mu.Unlock()

	// clusterctl creates owners first, so the claim lands before its
	// IPAddress; pausing the pool stands in for the paused Cluster.
	// A patch, not an update: the pool reconciler writes status concurrently.
	pool := &v1alpha1.NetBoxIPPool{}
	require.NoError(t, k8sClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: "pool-move"}, pool))
	unpaused := client.MergeFrom(pool.DeepCopy())
	pool.Annotations = map[string]string{clusterv1.PausedAnnotation: "true"}
	require.NoError(t, k8sClient.Patch(ctx, pool, unpaused))

	claim := newClaim("claim-move", "pool-move")
	require.NoError(t, k8sClient.Create(ctx, claim))
	moved := &ipamv1.IPAddress{
		ObjectMeta: metav1.ObjectMeta{
			Name:        claim.Name,
			Namespace:   testNamespace,
			Annotations: map[string]string{allocationIDAnnotation: sourceUID},
		},
		Spec: ipamv1.IPAddressSpec{
			ClaimRef: ipamv1.IPAddressClaimReference{Name: claim.Name},
			PoolRef:  claim.Spec.PoolRef,
			Address:  "10.20.0.9",
			Prefix:   ptr.To(int32(24)),
			Gateway:  "10.20.0.1",
		},
	}
	require.NoError(t, k8sClient.Create(ctx, moved))

	paused := client.MergeFrom(pool.DeepCopy())
	pool.Annotations = nil
	require.NoError(t, k8sClient.Patch(ctx, pool, paused))
	// Poke the claim: nothing re-enqueues it when a pool is unpaused.
	require.Eventually(t, func() bool {
		c := &ipamv1.IPAddressClaim{}
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), c); err != nil {
			return false
		}
		c.Annotations = map[string]string{"test/poke": "moved"}
		return k8sClient.Update(ctx, c) == nil
	}, 5*time.Second, 100*time.Millisecond)

	require.Eventually(t, func() bool {
		c := &ipamv1.IPAddressClaim{}
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), c); err != nil {
			return false
		}
		return c.Status.AddressRef.Name == claim.Name
	}, 10*time.Second, 100*time.Millisecond, "moved claim never reconciled")
	assert.Zero(t, mock.allocationCalls(), "moved claim allocated a second IP")
	got := &ipamv1.IPAddress{}
	require.NoError(t, k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), got))
	assert.Equal(t, "10.20.0.9", got.Spec.Address)

	require.NoError(t, k8sClient.Delete(ctx, claim))
	require.Eventually(t, func() bool {
		err := k8sClient.Get(ctx, client.ObjectKeyFromObject(claim), &ipamv1.IPAddressClaim{})
		return apierrors.IsNotFound(err)
	}, 10*time.Second, 100*time.Millisecond, "claim never finished deleting")
	assert.Nil(t, mock.findByUID(sourceUID), "NetBox IP not released after the move")
}
