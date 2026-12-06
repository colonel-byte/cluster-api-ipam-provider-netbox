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

// Package controller holds the pool and claim reconcilers.
package controller

import (
	"context"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	netboxv1alpha1 "github.com/colonel-byte/cluster-api-ipam-provider-netbox/api/v1alpha1"
)

// NetBoxIPPoolReconciler reconciles a NetBoxIPPool object.
type NetBoxIPPoolReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// +kubebuilder:rbac:groups=netbox.ipam.colonel-byte.dev,resources=netboxippools;globalnetboxippools,verbs=get;list;watch
// +kubebuilder:rbac:groups=netbox.ipam.colonel-byte.dev,resources=netboxippools/status;globalnetboxippools/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=netbox.ipam.colonel-byte.dev,resources=netboxippools/finalizers;globalnetboxippools/finalizers,verbs=update
// +kubebuilder:rbac:groups="",resources=secrets;configmaps,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch

// Reconcile resolves the pool's NetBox prefix and reports health and
// capacity in status.
func (r *NetBoxIPPoolReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	p := &netboxv1alpha1.NetBoxIPPool{}
	if err := r.Get(ctx, req.NamespacedName, p); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	orig := p.DeepCopy()
	// The secret reference defaults to the pool's own namespace.
	res, err := reconcilePool(ctx, r.Client, p, p.Namespace)
	if patchErr := r.Status().Patch(ctx, p, client.MergeFrom(orig)); patchErr != nil && !apierrors.IsNotFound(patchErr) {
		return ctrl.Result{}, patchErr
	}
	return res, err
}

// SetupWithManager sets up the controller with the Manager.
func (r *NetBoxIPPoolReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&netboxv1alpha1.NetBoxIPPool{}).
		Named("netboxippool").
		Complete(r)
}
