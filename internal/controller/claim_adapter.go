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
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"text/template"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/cluster-api-ipam-provider-in-cluster/pkg/ipamutil"
	ipampredicates "sigs.k8s.io/cluster-api-ipam-provider-in-cluster/pkg/predicates"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	ipamv1 "sigs.k8s.io/cluster-api/api/ipam/v1beta2"
	"sigs.k8s.io/cluster-api/util/annotations"
	capipredicates "sigs.k8s.io/cluster-api/util/predicates"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	ctrlhandler "sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	v1alpha1 "github.com/colonel-byte/cluster-api-ipam-provider-netbox/api/v1alpha1"
	"github.com/colonel-byte/cluster-api-ipam-provider-netbox/internal/netbox"
)

// +kubebuilder:rbac:groups=ipam.cluster.x-k8s.io,resources=ipaddressclaims,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=ipam.cluster.x-k8s.io,resources=ipaddressclaims/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=ipam.cluster.x-k8s.io,resources=ipaddressclaims/finalizers,verbs=update
// +kubebuilder:rbac:groups=ipam.cluster.x-k8s.io,resources=ipaddresses,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=cluster.x-k8s.io,resources=clusters,verbs=get;list;watch

const (
	// poolKind is the namespaced pool kind claims reference.
	poolKind = "NetBoxIPPool"
	// globalPoolKind is the cluster-scoped pool kind claims reference.
	globalPoolKind = "GlobalNetBoxIPPool"
)

// Per-claim annotations overriding what is written to the NetBox IP, so an
// infrastructure provider can pass per-IP metadata without a pool per shape.
const (
	// dnsNameAnnotation sets the NetBox IP's dns_name.
	dnsNameAnnotation = "ipam.netbox.io/dns-name"
	// descriptionAnnotation overrides the default "cluster-api claim
	// <ns>/<name>" description.
	descriptionAnnotation = "ipam.netbox.io/description"
	// statusAnnotation overrides the pool's allocation status; "active" or
	// "reserved".
	statusAnnotation = "ipam.netbox.io/status"
	// ipAddressAnnotation requests a specific IP inside the pool's prefix
	// instead of next-available. It applies at allocation; changing it on
	// a claim that already holds an IP does not move the IP.
	ipAddressAnnotation = "ipam.netbox.io/ip-address"
)

// allocationIDAnnotation, on an IPAddress, holds the value written to the
// NetBox claim-UID custom field: the claim's UID at first allocation. It is
// read back instead of the live UID, because `clusterctl move` and
// backup/restore re-create the claim under a new UID but keep annotations.
const allocationIDAnnotation = "ipam.netbox.io/allocation-id"

// allocationID returns the NetBox key for a claim: the one recorded on its
// IPAddress, else the claim's UID. address may be nil.
func allocationID(claim *ipamv1.IPAddressClaim, address *ipamv1.IPAddress) string {
	if address != nil && address.Annotations[allocationIDAnnotation] != "" {
		return address.Annotations[allocationIDAnnotation]
	}
	return string(claim.UID)
}

// desiredIPRequest builds the NetBox desired state for a claim: the pool's
// allocation defaults overridden by the claim's annotations. It feeds both
// allocation and drift correction, so changing an annotation on a live claim
// updates the NetBox IP on the next reconcile. allocID is the claim's
// allocationID.
func desiredIPRequest(claim *ipamv1.IPAddressClaim, spec *v1alpha1.NetBoxPoolSpec, allocID string) (netbox.AllocateIPRequest, error) {
	ipStatus := spec.Allocation.Status
	dnsName := ""
	description := fmt.Sprintf("cluster-api claim %s/%s", claim.Namespace, claim.Name)
	if v, ok := claim.Annotations[dnsNameAnnotation]; ok {
		dnsName = v
	} else if spec.Allocation.DNSNameTemplate != "" {
		v, err := renderDNSName(claim, spec.Allocation.DNSNameTemplate)
		if err != nil {
			return netbox.AllocateIPRequest{}, err
		}
		dnsName = v
	}
	if v, ok := claim.Annotations[descriptionAnnotation]; ok {
		description = v
	}
	if v, ok := claim.Annotations[statusAnnotation]; ok {
		if v != "active" && v != "reserved" {
			return netbox.AllocateIPRequest{}, fmt.Errorf("annotation %s=%q: must be \"active\" or \"reserved\"", statusAnnotation, v)
		}
		ipStatus = v
	}
	return netbox.NewAllocateIPRequest(
		ipStatus,
		dnsName,
		description,
		spec.Allocation.Tags,
		map[string]any{claimUIDField(spec): allocID},
	), nil
}

// renderDNSName renders a pool's dnsNameTemplate for a claim. Hostname is
// the first owner reference's name - the machine/VM that generated the
// claim - falling back to the claim's own name when there is no owner.
func renderDNSName(claim *ipamv1.IPAddressClaim, tmpl string) (string, error) {
	hostname := claim.Name
	if len(claim.OwnerReferences) > 0 {
		hostname = claim.OwnerReferences[0].Name
	}
	t, err := template.New("dnsName").Option("missingkey=error").Parse(tmpl)
	if err != nil {
		return "", fmt.Errorf("allocation.dnsNameTemplate: %w", err)
	}
	var b strings.Builder
	err = t.Execute(&b, struct {
		Hostname, ClaimName, ClaimNamespace string
	}{hostname, claim.Name, claim.Namespace})
	if err != nil {
		return "", fmt.Errorf("allocation.dnsNameTemplate: %w", err)
	}
	return b.String(), nil
}

// poolLocks serializes NetBox allocations per pool, so concurrent claims
// against the same prefix from this controller don't race between the
// find-by-UID lookup and the allocation call.
var (
	poolLocksMu sync.Mutex
	poolLocks   = map[string]*sync.Mutex{}
)

// lockForPool returns the mutex guarding one pool's allocations.
func lockForPool(key string) *sync.Mutex {
	poolLocksMu.Lock()
	defer poolLocksMu.Unlock()
	if m, ok := poolLocks[key]; ok {
		return m
	}
	m := &sync.Mutex{}
	poolLocks[key] = m
	return m
}

// ClaimReconciler wraps ipamutil.ClaimReconciler so IPAddressClaims
// referencing non-NetBox pool kinds (for example, enqueued via the Cluster
// watch) are ignored without error or finalizer mutation.
type ClaimReconciler struct {
	Client           client.Client
	Scheme           *runtime.Scheme
	WatchFilterValue string
	inner            *ipamutil.ClaimReconciler
}

// isNetBoxPoolRef reports whether ref targets a NetBoxIPPool or GlobalNetBoxIPPool.
func isNetBoxPoolRef(ref ipamv1.IPPoolReference) bool {
	if ref.APIGroup != v1alpha1.GroupVersion.Group {
		return false
	}
	return ref.Kind == poolKind || ref.Kind == globalPoolKind
}

// Reconcile ignores claims that do not reference a NetBox pool and delegates
// the rest to ipamutil.ClaimReconciler.
func (r *ClaimReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	claim := &ipamv1.IPAddressClaim{}
	if err := r.Client.Get(ctx, req.NamespacedName, claim); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}
	if !isNetBoxPoolRef(claim.Spec.PoolRef) {
		return ctrl.Result{}, nil
	}
	return r.delegate().Reconcile(ctx, req)
}

func (r *ClaimReconciler) delegate() *ipamutil.ClaimReconciler {
	if r.inner == nil {
		r.inner = &ipamutil.ClaimReconciler{
			Client:           r.Client,
			Scheme:           r.Scheme,
			Adapter:          &NetBoxProviderAdapter{},
			WatchFilterValue: r.WatchFilterValue,
		}
	}
	return r.inner
}

// SetupWithManager registers the claim controller, filtering Cluster-triggered
// claim enqueues to NetBox pool references.
func (r *ClaimReconciler) SetupWithManager(ctx context.Context, mgr ctrl.Manager) error {
	if err := mgr.GetFieldIndexer().IndexField(ctx, &ipamv1.IPAddressClaim{}, "clusterName", indexClaimClusterName); err != nil {
		return fmt.Errorf("failed to register indexer for IPAddressClaim: %w", err)
	}

	b := ctrl.NewControllerManagedBy(mgr).
		WithEventFilter(capipredicates.ResourceNotPausedAndHasFilterLabel(mgr.GetScheme(), ctrl.LoggerFrom(ctx), r.WatchFilterValue)).
		Watches(
			&clusterv1.Cluster{},
			ctrlhandler.EnqueueRequestsFromMapFunc(r.clusterToNetBoxIPClaims),
			builder.WithPredicates(predicate.Funcs{
				UpdateFunc: func(e event.UpdateEvent) bool {
					oldCluster, okOld := e.ObjectOld.(*clusterv1.Cluster)
					newCluster, okNew := e.ObjectNew.(*clusterv1.Cluster)
					return okOld && okNew &&
						annotations.IsPaused(oldCluster, oldCluster) && !annotations.IsPaused(newCluster, newCluster)
				},
				CreateFunc: func(e event.CreateEvent) bool {
					cluster, ok := e.Object.(*clusterv1.Cluster)
					return ok && !annotations.IsPaused(cluster, cluster)
				},
				DeleteFunc: func(e event.DeleteEvent) bool {
					cluster, ok := e.Object.(*clusterv1.Cluster)
					return ok && !annotations.IsPaused(cluster, cluster)
				},
			}),
		)

	if err := r.delegate().Adapter.SetupWithManager(ctx, b); err != nil {
		return err
	}
	return b.Complete(r)
}

func (r *ClaimReconciler) clusterToNetBoxIPClaims(ctx context.Context, a client.Object) []reconcile.Request {
	claims := &ipamv1.IPAddressClaimList{}
	if err := r.Client.List(ctx, claims, client.MatchingFields{"clusterName": a.GetName()}); err != nil {
		return nil
	}
	var requests []reconcile.Request
	for _, c := range claims.Items {
		if !isNetBoxPoolRef(c.Spec.PoolRef) {
			continue
		}
		requests = append(requests, reconcile.Request{
			NamespacedName: types.NamespacedName{
				Name:      c.Name,
				Namespace: c.Namespace,
			},
		})
	}
	return requests
}

func indexClaimClusterName(object client.Object) []string {
	claim, ok := object.(*ipamv1.IPAddressClaim)
	if !ok {
		return nil
	}
	if claim.Spec.ClusterName != "" {
		return []string{claim.Spec.ClusterName}
	}
	if claim.Labels[clusterv1.ClusterNameLabel] != "" {
		return []string{claim.Labels[clusterv1.ClusterNameLabel]}
	}
	return nil
}

// NetBoxProviderAdapter plugs NetBox-backed pools into ipamutil's generic
// IPAddressClaim reconciler.
type NetBoxProviderAdapter struct{}

var _ ipamutil.ProviderAdapter = (*NetBoxProviderAdapter)(nil)

// SetupWithManager limits the claim reconciler to claims referencing this
// provider's pool kinds.
func (a *NetBoxProviderAdapter) SetupWithManager(_ context.Context, b *ctrl.Builder) error {
	b.For(&ipamv1.IPAddressClaim{}, builder.WithPredicates(
		predicate.Or(
			ipampredicates.ClaimReferencesPoolKind(metav1.GroupKind{
				Group: v1alpha1.GroupVersion.Group,
				Kind:  poolKind,
			}),
			ipampredicates.ClaimReferencesPoolKind(metav1.GroupKind{
				Group: v1alpha1.GroupVersion.Group,
				Kind:  globalPoolKind,
			}),
		),
	)).Named("ipaddressclaim")
	return nil
}

// ClaimHandlerFor returns the handler reconciling one claim.
func (a *NetBoxProviderAdapter) ClaimHandlerFor(c client.Client, claim *ipamv1.IPAddressClaim) ipamutil.ClaimHandler {
	return &netboxClaimHandler{client: c, claim: claim}
}

type netboxClaimHandler struct {
	client client.Client
	claim  *ipamv1.IPAddressClaim
	pool   pool
}

var _ ipamutil.ClaimHandler = (*netboxClaimHandler)(nil)

// FetchPool loads the referenced NetBoxIPPool or GlobalNetBoxIPPool.
func (h *netboxClaimHandler) FetchPool(ctx context.Context) (client.Object, *ctrl.Result, error) {
	switch h.claim.Spec.PoolRef.Kind {
	case poolKind:
		p := &v1alpha1.NetBoxIPPool{}
		key := types.NamespacedName{Namespace: h.claim.Namespace, Name: h.claim.Spec.PoolRef.Name}
		if err := h.client.Get(ctx, key, p); err != nil {
			return nil, nil, err
		}
		h.pool = p
	case globalPoolKind:
		p := &v1alpha1.GlobalNetBoxIPPool{}
		if err := h.client.Get(ctx, types.NamespacedName{Name: h.claim.Spec.PoolRef.Name}, p); err != nil {
			return nil, nil, err
		}
		h.pool = p
	default:
		return nil, nil, fmt.Errorf("unsupported pool kind %q", h.claim.Spec.PoolRef.Kind)
	}
	return h.pool, nil, nil
}

// EnsureAddress finds or reserves the claim's IP in NetBox and fills in the
// IPAddress spec.
func (h *netboxClaimHandler) EnsureAddress(ctx context.Context, address *ipamv1.IPAddress) (*ctrl.Result, error) {
	if !poolIsReady(h.pool) {
		return nil, fmt.Errorf("pool %s is not ready", h.pool.GetName())
	}
	spec := h.pool.PoolSpec()
	st := h.pool.PoolStatus()

	nb, err := h.netboxClient(ctx)
	if err != nil {
		return nil, err
	}

	// One allocation at a time per pool prefix or range.
	mu := lockForPool(fmt.Sprintf("%s#p%d#r%d", spec.NetBox.URL, st.ResolvedPrefixID, st.ResolvedIPRangeID))
	mu.Lock()
	defer mu.Unlock()

	uid := allocationID(h.claim, address)
	desired, err := desiredIPRequest(h.claim, spec, uid)
	if err != nil {
		return nil, err
	}
	ip, err := nb.FindIPByClaimUID(ctx, uid)
	switch {
	case errors.Is(err, netbox.ErrNotFound):
		if ip, err = h.reserveIP(ctx, nb, desired); err != nil {
			ipAllocations.WithLabelValues("failed").Inc()
		} else {
			ipAllocations.WithLabelValues("allocated").Inc()
		}
	case err == nil && !desired.Matches(ip):
		// The IP exists but drifted in NetBox; overwrite the managed
		// fields with the desired state.
		ip, err = nb.UpdateIP(ctx, ip.ID, desired)
	}
	if err != nil {
		return nil, fmt.Errorf("reserving ip for claim %s: %w", h.claim.Name, err)
	}

	addr, err := netip.ParsePrefix(ip.Address)
	if err != nil {
		return nil, fmt.Errorf("netbox returned unparsable address %q: %w", ip.Address, err)
	}
	if address.Annotations == nil {
		address.Annotations = map[string]string{}
	}
	address.Annotations[allocationIDAnnotation] = uid
	address.Spec.Address = addr.Addr().String()
	address.Spec.Prefix = ptr.To(int32(addr.Bits()))
	address.Spec.Gateway = st.Gateway
	return nil, nil
}

// reserveIP reserves the claim's IP in NetBox: the exact address the claim
// pins (annotation, or an earlier reconcile's result) when there is one,
// next-available otherwise.
func (h *netboxClaimHandler) reserveIP(ctx context.Context, nb netbox.Client, desired netbox.AllocateIPRequest) (*netbox.IPAddress, error) {
	st := h.pool.PoolStatus()
	var rng *netbox.IPRange
	if st.ResolvedIPRangeID != 0 {
		var err error
		if rng, err = nb.ResolveIPRange(ctx, st.ResolvedIPRangeID); err != nil {
			return nil, err
		}
	}
	exact, err := h.exactAddress(ctx, rng)
	if err != nil {
		return nil, err
	}
	if exact == "" {
		if rng != nil {
			return nb.AllocateNextIPFromRange(ctx, rng.ID, desired)
		}
		return nb.AllocateNextIP(ctx, st.ResolvedPrefixID, desired)
	}
	// The address is pinned. If it already exists in NetBox it does not
	// carry this claim's UID (the UID lookup missed), so creating a
	// duplicate or adopting it would both be wrong - surface the conflict.
	if _, err := nb.FindIPByAddress(ctx, exact); err == nil {
		return nil, fmt.Errorf("address %s already exists in NetBox without this claim's uid; resolve the conflict in NetBox", exact)
	} else if !errors.Is(err, netbox.ErrNotFound) {
		return nil, err
	}
	var vrfRef *netbox.Prefix
	var vrfID *int64
	if rng != nil {
		if rng.VRF != nil {
			vrfID = &rng.VRF.ID
		}
	} else {
		if vrfRef, err = nb.ResolvePrefix(ctx, netbox.PrefixSelector{PrefixID: st.ResolvedPrefixID}); err != nil {
			return nil, err
		}
		if vrfRef.VRF != nil {
			vrfID = &vrfRef.VRF.ID
		}
	}
	return nb.ReserveSpecificIP(ctx, exact, vrfID, desired)
}

// exactAddress returns the full address (with the pool prefix's mask) this
// claim must land on: the ip-address annotation when set, else the address a
// previous reconcile already handed to the claim's IPAddress - which is the
// crash-recovery case where the NetBox IP was deleted out of band. Empty
// means next-available. rng is non-nil for an IP Range pool and bounds the
// annotation check.
func (h *netboxClaimHandler) exactAddress(ctx context.Context, rng *netbox.IPRange) (string, error) {
	pfx, err := netip.ParsePrefix(h.pool.PoolStatus().CIDR)
	if err != nil {
		return "", fmt.Errorf("pool %s has unparsable resolved cidr %q: %w", h.pool.GetName(), h.pool.PoolStatus().CIDR, err)
	}
	if v := h.claim.Annotations[ipAddressAnnotation]; v != "" {
		a, err := netip.ParseAddr(v)
		if err != nil {
			return "", fmt.Errorf("annotation %s=%q: %w", ipAddressAnnotation, v, err)
		}
		if rng != nil {
			start, serr := netip.ParsePrefix(rng.StartAddress)
			end, eerr := netip.ParsePrefix(rng.EndAddress)
			if serr != nil || eerr != nil {
				return "", fmt.Errorf("ip range %d has unparsable bounds %q-%q", rng.ID, rng.StartAddress, rng.EndAddress)
			}
			if a.Compare(start.Addr()) < 0 || a.Compare(end.Addr()) > 0 {
				return "", fmt.Errorf("annotation %s=%q is outside the pool range %s-%s", ipAddressAnnotation, v, start.Addr(), end.Addr())
			}
		} else if !pfx.Contains(a) {
			return "", fmt.Errorf("annotation %s=%q is outside the pool prefix %s", ipAddressAnnotation, v, pfx)
		}
		return fmt.Sprintf("%s/%d", a, pfx.Bits()), nil
	}
	existing := &ipamv1.IPAddress{}
	err = h.client.Get(ctx, types.NamespacedName{Namespace: h.claim.Namespace, Name: h.claim.Name}, existing)
	if apierrors.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if existing.Spec.Address == "" {
		return "", nil
	}
	return fmt.Sprintf("%s/%d", existing.Spec.Address, pfx.Bits()), nil
}

// ReleaseAddress deletes or deprecates the claim's IP in NetBox, tolerating
// an IP that is already gone.
func (h *netboxClaimHandler) ReleaseAddress(ctx context.Context) (*ctrl.Result, error) {
	log := logf.FromContext(ctx)
	if h.pool == nil {
		// shortcut: with the pool deleted there are no NetBox credentials to release with, so the IP leaks in NetBox; revisit if pools get a deletion-ordering finalizer
		log.Info("pool is gone, skipping NetBox release", "claim", h.claim.Name)
		return nil, nil
	}
	nb, err := h.netboxClient(ctx)
	if err != nil {
		return nil, err
	}
	address := &ipamv1.IPAddress{}
	if err := h.client.Get(ctx, client.ObjectKeyFromObject(h.claim), address); err != nil && !apierrors.IsNotFound(err) {
		return nil, err
	}
	ip, err := nb.FindIPByClaimUID(ctx, allocationID(h.claim, address))
	if errors.Is(err, netbox.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if h.pool.PoolSpec().Allocation.ReleaseAction == "deprecate" {
		return nil, nb.DeprecateIP(ctx, ip.ID)
	}
	return nil, nb.DeleteIP(ctx, ip.ID)
}

func (h *netboxClaimHandler) netboxClient(ctx context.Context) (netbox.Client, error) {
	return netboxClientFor(ctx, h.client, h.pool, h.pool.GetNamespace())
}
