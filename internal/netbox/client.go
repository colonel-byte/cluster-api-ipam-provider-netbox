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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Client is the subset of the NetBox IPAM API the controllers use.
type Client interface {
	// ResolvePrefix finds exactly one prefix; ErrNotFound on zero matches,
	// ErrAmbiguous on more than one.
	ResolvePrefix(ctx context.Context, sel PrefixSelector) (*Prefix, error)
	// PrefixCapacity computes total/used/available for a resolved prefix.
	PrefixCapacity(ctx context.Context, p *Prefix) (*Capacity, error)
	// ResolveIPRange fetches an IP range by its primary key; ErrNotFound
	// when it does not exist.
	ResolveIPRange(ctx context.Context, rangeID int64) (*IPRange, error)
	// RangeCapacity computes total/used/available for a resolved range.
	RangeCapacity(ctx context.Context, r *IPRange) (*Capacity, error)
	// AllocateNextIPFromRange atomically reserves the next available IP in
	// an IP range.
	AllocateNextIPFromRange(ctx context.Context, rangeID int64, req AllocateIPRequest) (*IPAddress, error)
	// FindIPByClaimUID looks an IP up by the claim-UID custom field;
	// ErrNotFound when no IP carries the UID.
	FindIPByClaimUID(ctx context.Context, uid string) (*IPAddress, error)
	// AllocateNextIP atomically reserves the next available IP in a prefix.
	AllocateNextIP(ctx context.Context, prefixID int64, req AllocateIPRequest) (*IPAddress, error)
	// UpdateIP overwrites an existing IP's managed fields with the
	// request's desired state (drift correction).
	UpdateIP(ctx context.Context, ipID int64, req AllocateIPRequest) (*IPAddress, error)
	// FindIPByAddress looks an IP up by its exact address with mask, e.g.
	// "10.20.0.5/24"; ErrNotFound when none carries it. With several
	// matches (duplicates, VRFs) the first is returned - callers use this
	// to detect that an address is taken, not to disambiguate.
	FindIPByAddress(ctx context.Context, address string) (*IPAddress, error)
	// ReserveSpecificIP creates an IP at an explicit address instead of
	// next-available. vrfID places it in a VRF when non-nil.
	ReserveSpecificIP(ctx context.Context, address string, vrfID *int64, req AllocateIPRequest) (*IPAddress, error)
	// DeprecateIP marks an IP's status deprecated instead of deleting it.
	DeprecateIP(ctx context.Context, ipID int64) error
	// DeleteIP removes an IP; a 404 is treated as success.
	DeleteIP(ctx context.Context, ipID int64) error
}

// Config configures an HTTPClient.
type Config struct {
	// BaseURL is the NetBox root, e.g. "https://netbox.example.com".
	BaseURL string
	Token   string
	// AuthScheme is "Token" (NetBox v3/v4 classic, the default) or "Bearer"
	// (NetBox v4.5+ v2 tokens).
	AuthScheme string
	// ClaimUIDField is the IP address custom field holding the claim UID.
	// Defaults to "capi_claim_uid".
	ClaimUIDField string
	// HTTPClient carries TLS configuration and timeout; http.DefaultClient
	// when nil.
	HTTPClient *http.Client
	// OnAPIResponse, when non-nil, observes every NetBox response (for
	// metrics); transport failures that produce no response are not seen.
	OnAPIResponse func(method string, statusCode int)
}

// HTTPClient implements Client against a real NetBox instance.
type HTTPClient struct {
	cfg Config
}

var _ Client = (*HTTPClient)(nil)

// New validates cfg and returns a client.
func New(cfg Config) (*HTTPClient, error) {
	if cfg.BaseURL == "" || cfg.Token == "" {
		return nil, fmt.Errorf("netbox: BaseURL and Token are required")
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.AuthScheme == "" {
		cfg.AuthScheme = "Token"
	}
	if cfg.AuthScheme != "Token" && cfg.AuthScheme != "Bearer" {
		return nil, fmt.Errorf("netbox: unsupported auth scheme %q", cfg.AuthScheme)
	}
	if cfg.ClaimUIDField == "" {
		cfg.ClaimUIDField = "capi_claim_uid"
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = http.DefaultClient
	}
	return &HTTPClient{cfg: cfg}, nil
}

// do sends one request; a non-2xx response becomes an *APIError.
func (c *HTTPClient) do(ctx context.Context, method, path string, query url.Values, body, out any) (err error) {
	u := c.cfg.BaseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rdr)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", c.cfg.AuthScheme+" "+c.cfg.Token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.cfg.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	if c.cfg.OnAPIResponse != nil {
		c.cfg.OnAPIResponse(method, resp.StatusCode)
	}
	defer func() {
		if cerr := resp.Body.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		msg, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if readErr != nil {
			msg = nil
		}
		apiErr := &APIError{StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(msg))}
		if s := resp.Header.Get("Retry-After"); s != "" {
			if secs, err := strconv.Atoi(s); err == nil {
				apiErr.RetryAfter = time.Duration(secs) * time.Second
			}
		}
		return apiErr
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// listAll follows pagination until the last page.
func listAll[T any](ctx context.Context, c *HTTPClient, path string, query url.Values) ([]T, error) {
	var all []T
	for {
		var page list[T]
		if err := c.do(ctx, http.MethodGet, path, query, nil, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Results...)
		if page.Next == "" {
			return all, nil
		}
		next, err := url.Parse(page.Next)
		if err != nil {
			return nil, err
		}
		path, query = next.Path, next.Query()
		// NetBox returns absolute next URLs; keep talking to BaseURL by
		// reusing only the path and query.
		path = strings.TrimPrefix(path, basePathOf(c.cfg.BaseURL))
	}
}

// basePathOf returns the path component of the configured base URL, so next
// links against a NetBox served under a subpath are not double-prefixed.
func basePathOf(baseURL string) string {
	u, err := url.Parse(baseURL)
	if err != nil {
		return ""
	}
	return strings.TrimRight(u.Path, "/")
}

// ResolvePrefix implements Client.ResolvePrefix.
func (c *HTTPClient) ResolvePrefix(ctx context.Context, sel PrefixSelector) (*Prefix, error) {
	if sel.PrefixID != 0 {
		var p Prefix
		err := c.do(ctx, http.MethodGet, fmt.Sprintf("/api/ipam/prefixes/%d/", sel.PrefixID), nil, nil, &p)
		if isHTTP404(err) {
			return nil, fmt.Errorf("prefix id %d: %w", sel.PrefixID, ErrNotFound)
		}
		if err != nil {
			return nil, err
		}
		return &p, nil
	}
	if sel.Prefix == "" {
		return nil, fmt.Errorf("netbox: selector needs prefixID or prefix")
	}
	q := url.Values{"prefix": {sel.Prefix}}
	if sel.VRF != "" {
		vrfID, err := c.vrfIDByName(ctx, sel.VRF)
		if err != nil {
			return nil, err
		}
		q.Set("vrf_id", strconv.FormatInt(vrfID, 10))
	}
	if sel.Tenant != "" {
		q.Set("tenant", sel.Tenant)
	}
	if sel.Site != "" {
		q.Set("site", sel.Site)
	}
	for _, t := range sel.Tags {
		q.Add("tag", t)
	}
	matches, err := listAll[Prefix](ctx, c, "/api/ipam/prefixes/", q)
	if err != nil {
		return nil, err
	}
	switch len(matches) {
	case 0:
		return nil, fmt.Errorf("prefix %q: %w", sel.Prefix, ErrNotFound)
	case 1:
		return &matches[0], nil
	default:
		return nil, fmt.Errorf("prefix %q matched %d prefixes: %w", sel.Prefix, len(matches), ErrAmbiguous)
	}
}

func (c *HTTPClient) vrfIDByName(ctx context.Context, name string) (int64, error) {
	vrfs, err := listAll[ref](ctx, c, "/api/ipam/vrfs/", url.Values{"name": {name}})
	if err != nil {
		return 0, err
	}
	switch len(vrfs) {
	case 0:
		return 0, fmt.Errorf("vrf %q: %w", name, ErrNotFound)
	case 1:
		return vrfs[0].ID, nil
	default:
		return 0, fmt.Errorf("vrf %q matched %d vrfs: %w", name, len(vrfs), ErrAmbiguous)
	}
}

// PrefixCapacity implements Client.PrefixCapacity. Total comes from the
// CIDR; for prefixes up to NetBox's default MAX_PAGE_SIZE (1000), Available
// is read from the prefix's available-ips endpoint so child prefixes and IP
// ranges are excluded. Larger prefixes fall back to counting IP objects.
func (c *HTTPClient) PrefixCapacity(ctx context.Context, p *Prefix) (*Capacity, error) {
	pfx, err := netip.ParsePrefix(p.Prefix)
	if err != nil {
		return nil, fmt.Errorf("netbox: prefix %d has unparsable cidr %q: %w", p.ID, p.Prefix, err)
	}
	hostBits := pfx.Addr().BitLen() - pfx.Bits()
	var total int64
	if hostBits >= 63 {
		// shortcut: a prefix with 2^63+ addresses reports MaxInt64, upgrade if a real pool ever needs exact IPv6 /64 counts
		total = math.MaxInt64
	} else {
		total = int64(1) << hostBits
		if pfx.Addr().Is4() && !p.IsPool && pfx.Bits() < 31 {
			total -= 2 // network and broadcast
		}
	}
	if total <= 1000 {
		var avail []struct {
			Address string `json:"address"`
		}
		path := fmt.Sprintf("/api/ipam/prefixes/%d/available-ips/", p.ID)
		if err := c.do(ctx, http.MethodGet, path, url.Values{"limit": {"0"}}, nil, &avail); err != nil {
			return nil, err
		}
		available := int64(len(avail))
		return &Capacity{Total: total, Used: max(total-available, 0), Available: available}, nil
	}
	q := url.Values{"parent": {p.Prefix}, "limit": {"1"}}
	if p.VRF != nil {
		q.Set("vrf_id", strconv.FormatInt(p.VRF.ID, 10))
	}
	var page list[IPAddress]
	if err := c.do(ctx, http.MethodGet, "/api/ipam/ip-addresses/", q, nil, &page); err != nil {
		return nil, err
	}
	used := int64(page.Count)
	return &Capacity{Total: total, Used: used, Available: max(total-used, 0)}, nil
}

// ResolveIPRange implements Client.ResolveIPRange.
func (c *HTTPClient) ResolveIPRange(ctx context.Context, rangeID int64) (*IPRange, error) {
	var r IPRange
	err := c.do(ctx, http.MethodGet, fmt.Sprintf("/api/ipam/ip-ranges/%d/", rangeID), nil, nil, &r)
	if isHTTP404(err) {
		return nil, fmt.Errorf("ip range id %d: %w", rangeID, ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// RangeCapacity implements Client.RangeCapacity. Total is the range's size;
// Available is counted from the range's available-ips endpoint, since NetBox
// exposes no used-count filter for ranges.
func (c *HTTPClient) RangeCapacity(ctx context.Context, r *IPRange) (*Capacity, error) {
	// shortcut: NetBox caps available-ips at its MAX_PAGE_SIZE (1000 by default, limit=0 requests it), so Available saturates there for huge ranges; upgrade to paging arithmetic if a real range ever exceeds it
	var avail []struct {
		Address string `json:"address"`
	}
	path := fmt.Sprintf("/api/ipam/ip-ranges/%d/available-ips/", r.ID)
	if err := c.do(ctx, http.MethodGet, path, url.Values{"limit": {"0"}}, nil, &avail); err != nil {
		return nil, err
	}
	available := int64(len(avail))
	return &Capacity{Total: r.Size, Used: max(r.Size-available, 0), Available: available}, nil
}

// AllocateNextIPFromRange implements Client.AllocateNextIPFromRange via
// NetBox's atomic available-ips endpoint on the range.
func (c *HTTPClient) AllocateNextIPFromRange(ctx context.Context, rangeID int64, req AllocateIPRequest) (*IPAddress, error) {
	return c.allocateNext(ctx, fmt.Sprintf("/api/ipam/ip-ranges/%d/available-ips/", rangeID), req)
}

// FindIPByClaimUID implements Client.FindIPByClaimUID.
func (c *HTTPClient) FindIPByClaimUID(ctx context.Context, uid string) (*IPAddress, error) {
	q := url.Values{"cf_" + c.cfg.ClaimUIDField: {uid}}
	matches, err := listAll[IPAddress](ctx, c, "/api/ipam/ip-addresses/", q)
	if err != nil {
		return nil, err
	}
	if len(matches) > 0 {
		if _, ok := matches[0].CustomFields[c.cfg.ClaimUIDField]; !ok {
			return nil, fmt.Errorf("custom field %q is not configured on ipam.ipaddress in NetBox (returned %d unfiltered ips)", c.cfg.ClaimUIDField, len(matches))
		}
		var exact []IPAddress
		for _, m := range matches {
			if v, ok := m.CustomFields[c.cfg.ClaimUIDField].(string); ok && v == uid {
				exact = append(exact, m)
			}
		}
		matches = exact
	}
	switch len(matches) {
	case 0:
		return nil, fmt.Errorf("ip with claim uid %q: %w", uid, ErrNotFound)
	case 1:
		return &matches[0], nil
	default:
		return nil, fmt.Errorf("claim uid %q on %d ips: %w", uid, len(matches), ErrAmbiguous)
	}
}

// AllocateNextIP implements Client.AllocateNextIP via NetBox's atomic
// available-ips endpoint.
func (c *HTTPClient) AllocateNextIP(ctx context.Context, prefixID int64, req AllocateIPRequest) (*IPAddress, error) {
	return c.allocateNext(ctx, fmt.Sprintf("/api/ipam/prefixes/%d/available-ips/", prefixID), req)
}

// allocateNext POSTs one allocation to an available-ips endpoint.
func (c *HTTPClient) allocateNext(ctx context.Context, path string, req AllocateIPRequest) (*IPAddress, error) {
	var raw json.RawMessage
	if err := c.do(ctx, http.MethodPost, path, nil, req, &raw); err != nil {
		return nil, err
	}
	// NetBox returns a single object for a single-object request, but some
	// versions respond with a one-element list.
	var ip IPAddress
	if err := json.Unmarshal(raw, &ip); err == nil {
		return &ip, nil
	}
	var ips []IPAddress
	if err := json.Unmarshal(raw, &ips); err != nil || len(ips) == 0 {
		return nil, fmt.Errorf("netbox: unexpected available-ips response: %s", string(raw))
	}
	return &ips[0], nil
}

// FindIPByAddress implements Client.FindIPByAddress.
func (c *HTTPClient) FindIPByAddress(ctx context.Context, address string) (*IPAddress, error) {
	// shortcut: the filter is an exact string match including mask, so an IP entered with a different mask length is not seen; upgrade to a q= search if that bites
	matches, err := listAll[IPAddress](ctx, c, "/api/ipam/ip-addresses/", url.Values{"address": {address}})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, fmt.Errorf("ip %q: %w", address, ErrNotFound)
	}
	return &matches[0], nil
}

// reserveIPBody is AllocateIPRequest plus the explicit address and VRF.
type reserveIPBody struct {
	AllocateIPRequest
	Address string `json:"address"`
	VRF     *int64 `json:"vrf,omitempty"`
}

// ReserveSpecificIP implements Client.ReserveSpecificIP.
func (c *HTTPClient) ReserveSpecificIP(ctx context.Context, address string, vrfID *int64, req AllocateIPRequest) (*IPAddress, error) {
	body := reserveIPBody{AllocateIPRequest: req, Address: address, VRF: vrfID}
	var ip IPAddress
	if err := c.do(ctx, http.MethodPost, "/api/ipam/ip-addresses/", nil, body, &ip); err != nil {
		return nil, err
	}
	return &ip, nil
}

// UpdateIP implements Client.UpdateIP via a partial PATCH that carries every
// managed field, so empty desired values clear drifted ones.
func (c *HTTPClient) UpdateIP(ctx context.Context, ipID int64, req AllocateIPRequest) (*IPAddress, error) {
	body := updateIPBody(req)
	if body.Tags == nil {
		body.Tags = []tagRef{} // NetBox rejects "tags": null
	}
	var ip IPAddress
	if err := c.do(ctx, http.MethodPatch, fmt.Sprintf("/api/ipam/ip-addresses/%d/", ipID), nil, body, &ip); err != nil {
		return nil, err
	}
	return &ip, nil
}

// DeprecateIP implements Client.DeprecateIP; a 404 is treated as success.
func (c *HTTPClient) DeprecateIP(ctx context.Context, ipID int64) error {
	path := fmt.Sprintf("/api/ipam/ip-addresses/%d/", ipID)
	body := map[string]string{"status": "deprecated"}
	err := c.do(ctx, http.MethodPatch, path, nil, body, nil)
	if isHTTP404(err) {
		return nil
	}
	return err
}

// DeleteIP implements Client.DeleteIP; a 404 is treated as success.
func (c *HTTPClient) DeleteIP(ctx context.Context, ipID int64) error {
	err := c.do(ctx, http.MethodDelete, fmt.Sprintf("/api/ipam/ip-addresses/%d/", ipID), nil, nil, nil)
	if isHTTP404(err) {
		return nil
	}
	return err
}

func isHTTP404(err error) bool {
	apiErr := &APIError{}
	ok := errors.As(err, &apiErr)
	return ok && apiErr.StatusCode == http.StatusNotFound
}
