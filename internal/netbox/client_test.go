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
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestClient(t *testing.T, handler http.Handler) *HTTPClient {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c, err := New(Config{
		BaseURL: srv.URL,
		Token:   "secret",
	})
	require.NoError(t, err)
	return c
}

func writeJSON(t *testing.T, w http.ResponseWriter, status int, v any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	require.NoError(t, json.NewEncoder(w).Encode(v))
}

func TestAuthHeader(t *testing.T) {
	tests := []struct {
		name   string
		scheme string
		want   string
	}{
		{
			name:   "default token scheme",
			scheme: "",
			want:   "Token secret",
		},
		{
			name:   "bearer scheme",
			scheme: "Bearer",
			want:   "Bearer secret",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.Header.Get("Authorization")
				writeJSON(t, w, 200, Prefix{ID: 1, Prefix: "10.0.0.0/24"})
			}))
			t.Cleanup(srv.Close)
			c, err := New(Config{
				BaseURL:    srv.URL,
				Token:      "secret",
				AuthScheme: tt.scheme,
			})
			require.NoError(t, err)
			_, err = c.ResolvePrefix(context.Background(), PrefixSelector{PrefixID: 1})
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestNewRejectsBadConfig(t *testing.T) {
	_, err := New(Config{Token: "t"})
	require.Error(t, err)
	_, err = New(Config{BaseURL: "http://x"})
	require.Error(t, err)
	_, err = New(Config{BaseURL: "http://x", Token: "t", AuthScheme: "Basic"})
	require.Error(t, err)
}

func TestResolvePrefixByCIDR(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/ipam/vrfs/":
			assert.Equal(t, "prod", r.URL.Query().Get("name"))
			writeJSON(t, w, 200, list[ref]{Count: 1, Results: []ref{{ID: 7, Name: "prod"}}})
		case "/api/ipam/prefixes/":
			q := r.URL.Query()
			assert.Equal(t, "10.20.0.0/24", q.Get("prefix"))
			assert.Equal(t, "7", q.Get("vrf_id"))
			assert.Equal(t, "platform", q.Get("tenant"))
			assert.Equal(t, []string{"capi-managed"}, q["tag"])
			writeJSON(t, w, 200, list[Prefix]{Count: 1, Results: []Prefix{{ID: 42, Prefix: "10.20.0.0/24"}}})
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	c := newTestClient(t, handler)
	p, err := c.ResolvePrefix(context.Background(), PrefixSelector{
		Prefix: "10.20.0.0/24",
		VRF:    "prod",
		Tenant: "platform",
		Tags:   []string{"capi-managed"},
	})
	require.NoError(t, err)
	assert.Equal(t, int64(42), p.ID)
}

func TestResolvePrefixMatchErrors(t *testing.T) {
	tests := []struct {
		name    string
		results []Prefix
		wantErr error
	}{
		{
			name:    "zero matches",
			results: nil,
			wantErr: ErrNotFound,
		},
		{
			name: "two matches",
			results: []Prefix{
				{ID: 1, Prefix: "10.0.0.0/24"},
				{ID: 2, Prefix: "10.0.0.0/24"},
			},
			wantErr: ErrAmbiguous,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(t, w, 200, list[Prefix]{Count: len(tt.results), Results: tt.results})
			}))
			_, err := c.ResolvePrefix(context.Background(), PrefixSelector{Prefix: "10.0.0.0/24"})
			assert.ErrorIs(t, err, tt.wantErr)
		})
	}
}

func TestListPagination(t *testing.T) {
	var baseURL string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("offset") == "1" {
			writeJSON(t, w, 200, list[IPAddress]{
				Count: 2,
				Results: []IPAddress{{
					ID:           2,
					Address:      "10.0.0.2/24",
					CustomFields: map[string]any{"capi_claim_uid": "u"},
				}},
			})
			return
		}
		writeJSON(t, w, 200, list[IPAddress]{
			Count: 2,
			Next:  baseURL + "/api/ipam/ip-addresses/?cf_capi_claim_uid=u&offset=1",
			Results: []IPAddress{{
				ID:           1,
				Address:      "10.0.0.1/24",
				CustomFields: map[string]any{"capi_claim_uid": "u"},
			}},
		})
	})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	baseURL = srv.URL
	c, err := New(Config{BaseURL: srv.URL, Token: "t"})
	require.NoError(t, err)
	// Two matches across two pages surfaces as ErrAmbiguous, proving both
	// pages were fetched.
	_, err = c.FindIPByClaimUID(context.Background(), "u")
	assert.ErrorIs(t, err, ErrAmbiguous)
}

func TestFindIPByClaimUID(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/ipam/ip-addresses/", r.URL.Path)
		assert.Equal(t, "abc-123", r.URL.Query().Get("cf_capi_claim_uid"))
		writeJSON(t, w, 200, list[IPAddress]{
			Count: 1,
			Results: []IPAddress{{
				ID:           9,
				Address:      "10.0.0.9/24",
				CustomFields: map[string]any{"capi_claim_uid": "abc-123"},
			}},
		})
	}))
	ip, err := c.FindIPByClaimUID(context.Background(), "abc-123")
	require.NoError(t, err)
	assert.Equal(t, int64(9), ip.ID)

	missing := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, 200, list[IPAddress]{})
	}))
	_, err = missing.FindIPByClaimUID(context.Background(), "nope")
	require.ErrorIs(t, err, ErrNotFound)

	unconfiguredCF := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, 200, list[IPAddress]{
			Count: 2,
			Results: []IPAddress{
				{ID: 1, Address: "10.0.0.1/24", CustomFields: map[string]any{}},
				{ID: 2, Address: "10.0.0.2/24", CustomFields: map[string]any{}},
			},
		})
	}))
	_, err = unconfiguredCF.FindIPByClaimUID(context.Background(), "abc-123")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `custom field "capi_claim_uid" is not configured on ipam.ipaddress in NetBox`)
	require.NotErrorIs(t, err, ErrAmbiguous)

	nilCF := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, 200, list[IPAddress]{
			Count: 2,
			Results: []IPAddress{
				{ID: 1, Address: "10.0.0.1/24"},
				{ID: 2, Address: "10.0.0.2/24"},
			},
		})
	}))
	_, err = nilCF.FindIPByClaimUID(context.Background(), "abc-123")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `custom field "capi_claim_uid" is not configured on ipam.ipaddress in NetBox`)
	require.NotErrorIs(t, err, ErrAmbiguous)
}

func TestAllocateNextIP(t *testing.T) {
	tests := []struct {
		name     string
		respond  func(t *testing.T, w http.ResponseWriter)
		wantAddr string
	}{
		{
			name: "single object response",
			respond: func(t *testing.T, w http.ResponseWriter) {
				writeJSON(t, w, 201, IPAddress{ID: 5, Address: "10.0.0.5/24"})
			},
			wantAddr: "10.0.0.5/24",
		},
		{
			name: "list response",
			respond: func(t *testing.T, w http.ResponseWriter) {
				writeJSON(t, w, 201, []IPAddress{{ID: 6, Address: "10.0.0.6/24"}})
			},
			wantAddr: "10.0.0.6/24",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, "/api/ipam/prefixes/42/available-ips/", r.URL.Path)
				var body AllocateIPRequest
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				assert.Equal(t, "active", body.Status)
				assert.Equal(t, "claim-uid", body.CustomFields["capi_claim_uid"])
				assert.Equal(t, []tagRef{{Name: "cluster-api"}}, body.Tags)
				tt.respond(t, w)
			}))
			req := NewAllocateIPRequest("active", "", "", []string{"cluster-api"}, map[string]any{"capi_claim_uid": "claim-uid"})
			ip, err := c.AllocateNextIP(context.Background(), 42, req)
			require.NoError(t, err)
			assert.Equal(t, tt.wantAddr, ip.Address)
		})
	}
}

func TestErrorMapping(t *testing.T) {
	tests := []struct {
		name   string
		status int
		header http.Header
		check  func(t *testing.T, err error)
	}{
		{
			name:   "exhausted pool is conflict",
			status: 409,
			check: func(t *testing.T, err error) {
				assert.True(t, IsConflict(err))
				assert.False(t, IsRetryable(err))
			},
		},
		{
			name:   "validation error is conflict",
			status: 422,
			check: func(t *testing.T, err error) {
				assert.True(t, IsConflict(err))
			},
		},
		{
			name:   "unauthorized is auth",
			status: 403,
			check: func(t *testing.T, err error) {
				assert.True(t, IsAuth(err))
			},
		},
		{
			name:   "rate limit is retryable with retry-after",
			status: 429,
			header: http.Header{"Retry-After": {"30"}},
			check: func(t *testing.T, err error) {
				assert.True(t, IsRetryable(err))
				var apiErr *APIError
				require.ErrorAs(t, err, &apiErr)
				assert.Equal(t, 30*time.Second, apiErr.RetryAfter)
			},
		},
		{
			name:   "server error is retryable",
			status: 500,
			check: func(t *testing.T, err error) {
				assert.True(t, IsRetryable(err))
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				for k, vs := range tt.header {
					w.Header()[k] = vs
				}
				w.WriteHeader(tt.status)
				fmt.Fprint(w, `{"detail": "boom"}`)
			}))
			_, err := c.AllocateNextIP(context.Background(), 1, AllocateIPRequest{})
			require.Error(t, err)
			tt.check(t, err)
		})
	}
}

func TestReleaseTolerates404(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(404)
	}))
	assert.NoError(t, c.DeleteIP(context.Background(), 5))
	assert.NoError(t, c.DeprecateIP(context.Background(), 5))
}

func TestDeprecateIPPatchesStatus(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPatch, r.Method)
		assert.Equal(t, "/api/ipam/ip-addresses/5/", r.URL.Path)
		var body map[string]string
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		assert.Equal(t, "deprecated", body["status"])
		writeJSON(t, w, 200, IPAddress{ID: 5, Address: "10.0.0.5/24"})
	}))
	require.NoError(t, c.DeprecateIP(context.Background(), 5))
}

func TestDeleteIPSends204(t *testing.T) {
	var method, path string
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		w.WriteHeader(204)
	}))
	require.NoError(t, c.DeleteIP(context.Background(), 8))
	assert.Equal(t, http.MethodDelete, method)
	assert.Equal(t, "/api/ipam/ip-addresses/8/", path)
}

func TestPrefixCapacity(t *testing.T) {
	tests := []struct {
		name      string
		p         Prefix
		used      int
		available int
		want      Capacity
	}{
		{
			name: "ipv4 /24 reserves network and broadcast",
			p: Prefix{
				ID:     1,
				Prefix: "10.0.0.0/24",
			},
			available: 244,
			want:      Capacity{Total: 254, Used: 10, Available: 244},
		},
		{
			name: "ipv4 /24 pool counts every address",
			p: Prefix{
				ID:     2,
				Prefix: "10.0.0.0/24",
				IsPool: true,
			},
			available: 256,
			want:      Capacity{Total: 256, Used: 0, Available: 256},
		},
		{
			name: "ipv6 /64 clamps to maxint",
			p: Prefix{
				ID:     3,
				Prefix: "2001:db8::/64",
			},
			used: 1,
			want: Capacity{Total: 1<<63 - 1, Used: 1, Available: 1<<63 - 2},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tt.want.Total <= 1000 {
					assert.Equal(t, fmt.Sprintf("/api/ipam/prefixes/%d/available-ips/", tt.p.ID), r.URL.Path)
					assert.Equal(t, "0", r.URL.Query().Get("limit"))
					avail := make([]map[string]string, tt.available)
					for i := range avail {
						avail[i] = map[string]string{"address": fmt.Sprintf("10.0.0.%d/24", i)}
					}
					writeJSON(t, w, 200, avail)
					return
				}
				assert.Equal(t, "/api/ipam/ip-addresses/", r.URL.Path)
				assert.Equal(t, tt.p.Prefix, r.URL.Query().Get("parent"))
				writeJSON(t, w, 200, list[IPAddress]{Count: tt.used})
			}))
			got, err := c.PrefixCapacity(context.Background(), &tt.p)
			require.NoError(t, err)
			assert.Equal(t, tt.want, *got)
		})
	}
}

func TestUpdateIPSendsEveryManagedField(t *testing.T) {
	var got map[string]any
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPatch, r.Method)
		assert.Equal(t, "/api/ipam/ip-addresses/7/", r.URL.Path)
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&got))
		writeJSON(t, w, 200, IPAddress{ID: 7, Address: "10.0.0.5/24", Status: status{Value: "active"}})
	})
	c := newTestClient(t, handler)
	ip, err := c.UpdateIP(context.Background(), 7, NewAllocateIPRequest("active", "", "capi claim", nil, map[string]any{"capi_claim_uid": "u1"}))
	require.NoError(t, err)
	assert.Equal(t, int64(7), ip.ID)

	// Empty desired values are sent, so a drifted dns_name is cleared, and
	// tags is an array (never null).
	assert.Empty(t, got["dns_name"])
	assert.Equal(t, "capi claim", got["description"])
	assert.Equal(t, []any{}, got["tags"])
	assert.Equal(t, map[string]any{"capi_claim_uid": "u1"}, got["custom_fields"])
}

func TestAllocateIPRequestMatches(t *testing.T) {
	desired := NewAllocateIPRequest("active", "", "capi claim", []string{"cluster-api"}, map[string]any{"capi_claim_uid": "u1"})
	inSync := IPAddress{
		Status:       status{Value: "active"},
		Description:  "capi claim",
		Tags:         []ref{{Name: "cluster-api"}},
		CustomFields: map[string]any{"capi_claim_uid": "u1"},
	}

	tests := []struct {
		name  string
		drift func(ip *IPAddress)
		want  bool
	}{
		{
			name:  "in sync",
			drift: func(_ *IPAddress) {},
			want:  true,
		},
		{
			name:  "extra unmanaged custom field is ignored",
			drift: func(ip *IPAddress) { ip.CustomFields["owner"] = "netops" },
			want:  true,
		},
		{
			name:  "status drifted",
			drift: func(ip *IPAddress) { ip.Status = status{Value: "deprecated"} },
			want:  false,
		},
		{
			name:  "dns_name drifted",
			drift: func(ip *IPAddress) { ip.DNSName = "stray.example.com" },
			want:  false,
		},
		{
			name:  "description drifted",
			drift: func(ip *IPAddress) { ip.Description = "edited by hand" },
			want:  false,
		},
		{
			name:  "tag removed",
			drift: func(ip *IPAddress) { ip.Tags = nil },
			want:  false,
		},
		{
			name:  "tag added",
			drift: func(ip *IPAddress) { ip.Tags = append(ip.Tags, ref{Name: "stray"}) },
			want:  false,
		},
		{
			name:  "claim uid cleared",
			drift: func(ip *IPAddress) { ip.CustomFields["capi_claim_uid"] = nil },
			want:  false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ip := inSync
			ip.Tags = append([]ref(nil), inSync.Tags...)
			ip.CustomFields = map[string]any{}
			for k, v := range inSync.CustomFields {
				ip.CustomFields[k] = v
			}
			tt.drift(&ip)
			assert.Equal(t, tt.want, desired.Matches(&ip))
		})
	}
}

func TestReserveSpecificIP(t *testing.T) {
	var got map[string]any
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/api/ipam/ip-addresses/", r.URL.Path)
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&got))
		writeJSON(t, w, 201, IPAddress{ID: 9, Address: "10.20.0.100/24", Status: status{Value: "active"}})
	})
	c := newTestClient(t, handler)
	vrf := int64(7)
	ip, err := c.ReserveSpecificIP(context.Background(), "10.20.0.100/24", &vrf, NewAllocateIPRequest("active", "", "capi claim", nil, map[string]any{"capi_claim_uid": "u1"}))
	require.NoError(t, err)
	assert.Equal(t, "10.20.0.100/24", ip.Address)
	assert.Equal(t, "10.20.0.100/24", got["address"])
	assert.InDelta(t, 7, got["vrf"], 0)
	assert.Equal(t, map[string]any{"capi_claim_uid": "u1"}, got["custom_fields"])
}

func TestFindIPByAddress(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/ipam/ip-addresses/", r.URL.Path)
		if r.URL.Query().Get("address") == "10.20.0.5/24" {
			writeJSON(t, w, 200, list[IPAddress]{Count: 1, Results: []IPAddress{{ID: 3, Address: "10.20.0.5/24"}}})
			return
		}
		writeJSON(t, w, 200, list[IPAddress]{})
	})
	c := newTestClient(t, handler)

	ip, err := c.FindIPByAddress(context.Background(), "10.20.0.5/24")
	require.NoError(t, err)
	assert.Equal(t, int64(3), ip.ID)

	_, err = c.FindIPByAddress(context.Background(), "10.20.0.6/24")
	require.ErrorIs(t, err, ErrNotFound)
}

func TestResolveIPRange(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/ipam/ip-ranges/7/":
			writeJSON(t, w, 200, IPRange{ID: 7, StartAddress: "10.20.0.50/24", EndAddress: "10.20.0.59/24", Size: 10})
		default:
			writeJSON(t, w, 404, map[string]any{"detail": "Not found."})
		}
	}))
	rng, err := c.ResolveIPRange(context.Background(), 7)
	require.NoError(t, err)
	assert.Equal(t, "10.20.0.50/24", rng.StartAddress)
	assert.Equal(t, int64(10), rng.Size)

	_, err = c.ResolveIPRange(context.Background(), 8)
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestAllocateNextIPFromRange(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/api/ipam/ip-ranges/7/available-ips/", r.URL.Path)
		writeJSON(t, w, 201, IPAddress{ID: 5, Address: "10.20.0.50/24"})
	}))
	ip, err := c.AllocateNextIPFromRange(context.Background(), 7, NewAllocateIPRequest("active", "", "", nil, nil))
	require.NoError(t, err)
	assert.Equal(t, "10.20.0.50/24", ip.Address)
}

func TestRangeCapacity(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/ipam/ip-ranges/7/available-ips/", r.URL.Path)
		assert.Equal(t, "0", r.URL.Query().Get("limit"))
		writeJSON(t, w, 200, []map[string]any{
			{"address": "10.20.0.52/24"},
			{"address": "10.20.0.53/24"},
		})
	}))
	capacity, err := c.RangeCapacity(context.Background(), &IPRange{ID: 7, Size: 10})
	require.NoError(t, err)
	assert.Equal(t, int64(10), capacity.Total)
	assert.Equal(t, int64(8), capacity.Used)
	assert.Equal(t, int64(2), capacity.Available)
}

func TestOnAPIResponseHook(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, 404, map[string]any{"detail": "Not found."})
	}))
	t.Cleanup(srv.Close)

	type call struct {
		method string
		code   int
	}
	var calls []call
	c, err := New(Config{
		BaseURL: srv.URL,
		Token:   "secret",
		OnAPIResponse: func(method string, statusCode int) {
			calls = append(calls, call{method: method, code: statusCode})
		},
	})
	require.NoError(t, err)

	_, err = c.ResolveIPRange(context.Background(), 1)
	require.ErrorIs(t, err, ErrNotFound)
	require.Len(t, calls, 1)
	assert.Equal(t, call{method: http.MethodGet, code: 404}, calls[0])
}
