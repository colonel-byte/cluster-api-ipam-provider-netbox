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

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// NetBoxInstance says which NetBox to talk to and how to authenticate.
type NetBoxInstance struct {
	// url is the NetBox root URL, e.g. "https://netbox.example.com".
	// +kubebuilder:validation:MinLength=1
	URL string `json:"url"`

	// credentialsSecretRef names a Secret holding the API token under the
	// key "token" and, optionally, a PEM CA bundle under "ca.crt".
	// tls.authority is the preferred home for the CA bundle.
	CredentialsSecretRef SecretReference `json:"credentialsSecretRef"`

	// tls configures transport security for the NetBox API.
	// +optional
	TLS *TLSSpec `json:"tls,omitempty"`

	// authScheme selects the Authorization header scheme: "Token" for
	// classic NetBox v3/v4 tokens, "Bearer" for NetBox v4.5+ v2 tokens.
	// +kubebuilder:validation:Enum=Token;Bearer
	// +kubebuilder:default=Token
	// +optional
	AuthScheme string `json:"authScheme,omitempty"`

	// timeout bounds each NetBox API request. Defaults to 10s.
	// +optional
	Timeout *metav1.Duration `json:"timeout,omitempty"`
}

// TLSSpec configures transport security for the NetBox API.
type TLSSpec struct {
	// authority references a ConfigMap or Secret holding a PEM CA bundle
	// under the key "ca.crt". It takes precedence over a "ca.crt" key in
	// the credentials Secret.
	// +optional
	Authority *AuthorityReference `json:"authority,omitempty"`

	// insecureSkipVerify disables TLS certificate verification.
	// +optional
	InsecureSkipVerify bool `json:"insecureSkipVerify,omitempty"`
}

// AuthorityReference points at a ConfigMap or Secret holding a CA bundle.
type AuthorityReference struct {
	// kind is the referenced object's kind.
	// +kubebuilder:validation:Enum=Secret;ConfigMap
	// +kubebuilder:default=Secret
	// +optional
	Kind string `json:"kind,omitempty"`

	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// namespace is required for GlobalNetBoxIPPool; a namespaced
	// NetBoxIPPool defaults to its own namespace and may only name its
	// own namespace.
	// +optional
	Namespace string `json:"namespace,omitempty"`
}

// SecretReference points at a Secret.
type SecretReference struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// namespace is required for GlobalNetBoxIPPool; a namespaced
	// NetBoxIPPool defaults to its own namespace and may only name its
	// own namespace.
	// +optional
	Namespace string `json:"namespace,omitempty"`
}

// PrefixSelector locates exactly one NetBox Prefix or IP Range. Set
// prefixID, ipRangeID, or prefix plus optional narrowing filters; a selector
// matching zero or several prefixes makes the pool not Ready.
type PrefixSelector struct {
	// prefixID is the NetBox Prefix primary key.
	// +optional
	PrefixID int64 `json:"prefixID,omitempty"`

	// ipRangeID is the NetBox IP Range primary key; the pool then
	// allocates from that range instead of a prefix. Mutually exclusive
	// with prefixID and prefix.
	// +optional
	IPRangeID int64 `json:"ipRangeID,omitempty"`

	// prefix is the CIDR to look up, e.g. "10.20.0.0/24".
	// +optional
	Prefix string `json:"prefix,omitempty"`

	// vrf is a NetBox VRF name disambiguating overlapping CIDRs.
	// +optional
	VRF string `json:"vrf,omitempty"`

	// tenant is a NetBox tenant slug filter.
	// +optional
	Tenant string `json:"tenant,omitempty"`

	// site is a NetBox site slug filter.
	// +optional
	Site string `json:"site,omitempty"`

	// tags are NetBox tag slugs the prefix must carry.
	// +optional
	Tags []string `json:"tags,omitempty"`
}

// GatewaySpec resolves the gateway handed to claims; NetBox prefixes have no
// native gateway field.
type GatewaySpec struct {
	// address is an explicit gateway IP.
	// +optional
	Address string `json:"address,omitempty"`

	// fromCustomField reads the gateway from this custom field on the
	// NetBox Prefix.
	// +optional
	FromCustomField string `json:"fromCustomField,omitempty"`
}

// AllocationSpec sets defaults and metadata written to NetBox IP addresses.
type AllocationSpec struct {
	// status is the NetBox status given to allocated IPs.
	// +kubebuilder:validation:Enum=active;reserved
	// +kubebuilder:default=active
	// +optional
	Status string `json:"status,omitempty"`

	// tags are static NetBox tag names applied to allocated IPs.
	// +optional
	Tags []string `json:"tags,omitempty"`

	// claimIDCustomField is the NetBox custom field (pre-created by an
	// admin) that stores the IPAddressClaim UID for idempotency.
	// +kubebuilder:default=capi_claim_uid
	// +optional
	ClaimIDCustomField string `json:"claimIDCustomField,omitempty"`

	// dnsNameTemplate is a Go text/template rendered into the NetBox
	// dns_name when the claim has no ipam.netbox.io/dns-name annotation.
	// Available fields: .Hostname (first owner reference name, falling
	// back to the claim name), .ClaimName, .ClaimNamespace.
	// +optional
	DNSNameTemplate string `json:"dnsNameTemplate,omitempty"`

	// releaseAction says what happens in NetBox when a claim is deleted:
	// delete the IP, or mark it deprecated.
	// +kubebuilder:validation:Enum=delete;deprecate
	// +kubebuilder:default=delete
	// +optional
	ReleaseAction string `json:"releaseAction,omitempty"`
}

// PoolCapacity is the pool's utilization as last read from NetBox.
type PoolCapacity struct {
	Total     int64 `json:"total"`
	Used      int64 `json:"used"`
	Available int64 `json:"available"`
}

// NetBoxPoolSpec is the spec shared by NetBoxIPPool and GlobalNetBoxIPPool.
type NetBoxPoolSpec struct {
	// netbox says which NetBox instance backs this pool.
	NetBox NetBoxInstance `json:"netbox"`

	// selector locates the NetBox Prefix to allocate from.
	Selector PrefixSelector `json:"selector"`

	// gateway resolves the gateway address handed to claims.
	// +optional
	Gateway *GatewaySpec `json:"gateway,omitempty"`

	// allocation sets defaults and metadata for allocated IPs.
	// +optional
	Allocation AllocationSpec `json:"allocation,omitempty"`
}

// NetBoxPoolStatus is the status shared by NetBoxIPPool and
// GlobalNetBoxIPPool.
type NetBoxPoolStatus struct {
	// conditions report pool health: Ready, NetBoxReachable, PoolResolved.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// resolvedPrefixID is the NetBox Prefix the selector resolved to.
	// +optional
	ResolvedPrefixID int64 `json:"resolvedPrefixID,omitempty"`

	// resolvedIPRangeID is the NetBox IP Range the selector resolved to.
	// +optional
	ResolvedIPRangeID int64 `json:"resolvedIPRangeID,omitempty"`

	// cidr is the resolved prefix's CIDR; for an IP Range pool it is the
	// subnet the range's addresses carry.
	// +optional
	CIDR string `json:"cidr,omitempty"`

	// gateway is the resolved gateway address.
	// +optional
	Gateway string `json:"gateway,omitempty"`

	// capacity is the pool utilization as last read from NetBox.
	// +optional
	Capacity *PoolCapacity `json:"capacity,omitempty"`
}

// Condition types reported on pools.
const (
	// ConditionReady means the pool is resolved and allocatable.
	ConditionReady = "Ready"
	// ConditionNetBoxReachable means the NetBox API answered with valid
	// credentials.
	ConditionNetBoxReachable = "NetBoxReachable"
	// ConditionPoolResolved means the selector matched exactly one prefix.
	ConditionPoolResolved = "PoolResolved"
)
