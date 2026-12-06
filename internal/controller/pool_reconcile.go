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
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	v1alpha1 "github.com/colonel-byte/cluster-api-ipam-provider-netbox/api/v1alpha1"
	"github.com/colonel-byte/cluster-api-ipam-provider-netbox/internal/netbox"
)

// capacityRefreshInterval is how often a Ready pool re-reads utilization.
const capacityRefreshInterval = 5 * time.Minute

// poolNotReadyRetry is how long to wait before retrying a pool whose NetBox
// lookup failed in a way that may heal (unreachable API, missing secret).
const poolNotReadyRetry = 30 * time.Second

// reconcilePool is the shared reconciliation for both pool kinds: build a
// NetBox client from the pool's credentials, resolve the prefix and gateway,
// read capacity, and report all of it in status. The caller patches status.
func reconcilePool(ctx context.Context, c client.Client, p pool, secretDefaultNamespace string) (ctrl.Result, error) {
	log := logf.FromContext(ctx)
	spec := p.PoolSpec()
	st := p.PoolStatus()

	setCondition := func(condType string, ok bool, reason, msg string) {
		condStatus := metav1.ConditionTrue
		if !ok {
			condStatus = metav1.ConditionFalse
		}
		meta.SetStatusCondition(&st.Conditions, metav1.Condition{
			Type:               condType,
			Status:             condStatus,
			Reason:             reason,
			Message:            msg,
			ObservedGeneration: p.GetGeneration(),
		})
	}
	notReady := func(reason string, err error) (ctrl.Result, error) {
		setCondition(v1alpha1.ConditionReady, false, reason, err.Error())
		log.Error(err, "pool not ready", "reason", reason)
		var apiErr *netbox.APIError
		if errors.As(err, &apiErr) && apiErr.RetryAfter > 0 {
			return ctrl.Result{RequeueAfter: apiErr.RetryAfter}, nil
		}
		if netbox.IsConflict(err) || errors.Is(err, netbox.ErrAmbiguous) {
			// Terminal until the spec or NetBox changes; a slow requeue
			// beats hot-looping on a config error.
			return ctrl.Result{RequeueAfter: capacityRefreshInterval}, nil
		}
		return ctrl.Result{RequeueAfter: poolNotReadyRetry}, nil
	}

	nb, err := netboxClientFor(ctx, c, p, secretDefaultNamespace)
	if err != nil {
		setCondition(v1alpha1.ConditionNetBoxReachable, false, "CredentialsError", err.Error())
		return notReady("CredentialsError", err)
	}

	// The selector names either a prefix or an IP range; both resolve to
	// the same status shape (an ID, a CIDR for the mask, custom fields for
	// the gateway, and a capacity).
	var (
		resolvedPrefixID, resolvedRangeID int64
		cidr                              string
		customFields                      map[string]any
		capacity                          *netbox.Capacity
	)
	if rangeID := spec.Selector.IPRangeID; rangeID != 0 {
		if spec.Selector.PrefixID != 0 || spec.Selector.Prefix != "" {
			err := errors.New("selector sets ipRangeID together with prefixID or prefix; they are mutually exclusive")
			setCondition(v1alpha1.ConditionPoolResolved, false, "SelectorInvalid", err.Error())
			return notReady("SelectorInvalid", err)
		}
		rng, err := nb.ResolveIPRange(ctx, rangeID)
		if err != nil {
			reachable := !netbox.IsAuth(err) && !netbox.IsRetryable(err)
			setCondition(v1alpha1.ConditionNetBoxReachable, reachable, "ResolveIPRange", err.Error())
			setCondition(v1alpha1.ConditionPoolResolved, false, "ResolveIPRange", err.Error())
			return notReady("IPRangeNotResolved", err)
		}
		start, err := netip.ParsePrefix(rng.StartAddress)
		if err != nil {
			return notReady("IPRangeNotResolved", fmt.Errorf("ip range %d has unparsable start address %q: %w", rng.ID, rng.StartAddress, err))
		}
		resolvedRangeID = rng.ID
		cidr = start.Masked().String()
		customFields = rng.CustomFields
		capacity, err = nb.RangeCapacity(ctx, rng)
		if err != nil {
			return notReady("CapacityUnavailable", err)
		}
	} else {
		prefix, err := nb.ResolvePrefix(ctx, prefixSelectorOf(spec))
		if err != nil {
			reachable := !netbox.IsAuth(err) && !netbox.IsRetryable(err)
			setCondition(v1alpha1.ConditionNetBoxReachable, reachable, "ResolvePrefix", err.Error())
			setCondition(v1alpha1.ConditionPoolResolved, false, "ResolvePrefix", err.Error())
			return notReady("PrefixNotResolved", err)
		}
		resolvedPrefixID = prefix.ID
		cidr = prefix.Prefix
		customFields = prefix.CustomFields
		capacity, err = nb.PrefixCapacity(ctx, prefix)
		if err != nil {
			return notReady("CapacityUnavailable", err)
		}
	}
	setCondition(v1alpha1.ConditionNetBoxReachable, true, "Reachable", "NetBox API answered")
	setCondition(v1alpha1.ConditionPoolResolved, true, "Resolved", "selector matched exactly one prefix or range")

	gateway, err := resolveGateway(spec, customFields)
	if err != nil {
		return notReady("GatewayNotResolved", err)
	}

	st.ResolvedPrefixID = resolvedPrefixID
	st.ResolvedIPRangeID = resolvedRangeID
	st.CIDR = cidr
	st.Gateway = gateway
	st.Capacity = &v1alpha1.PoolCapacity{
		Total:     capacity.Total,
		Used:      capacity.Used,
		Available: capacity.Available,
	}
	setCondition(v1alpha1.ConditionReady, true, "Ready", "pool is resolved and allocatable")

	return ctrl.Result{RequeueAfter: capacityRefreshInterval}, nil
}

// poolIsReady reports whether a pool's Ready condition is true for the
// current spec; a condition from an older generation means the spec changed
// and the resolved status may point at the previous prefix.
func poolIsReady(p pool) bool {
	c := meta.FindStatusCondition(p.PoolStatus().Conditions, v1alpha1.ConditionReady)
	return c != nil && c.Status == metav1.ConditionTrue && c.ObservedGeneration == p.GetGeneration()
}
