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
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"regexp"
	"strconv"
	"sync"
)

// mockIP is one IP address row in the fake NetBox.
type mockIP struct {
	ID           int64            `json:"id"`
	Address      string           `json:"address"`
	Status       map[string]any   `json:"status"`
	DNSName      string           `json:"dns_name"`
	Description  string           `json:"description"`
	Tags         []map[string]any `json:"tags"`
	CustomFields map[string]any   `json:"custom_fields"`
}

// mockNetBox is an in-memory NetBox serving the endpoints the controllers
// use: prefix lookup, ip-address list with cf_/parent filters, atomic
// available-ips allocation, PATCH, and DELETE.
type mockNetBox struct {
	mu sync.Mutex

	srv *httptest.Server

	prefixID     int64
	prefixCIDR   string
	customFields map[string]any

	// rangeID, when non-zero, also serves an IP range start..end whose
	// addresses carry prefixCIDR's mask.
	rangeID    int64
	rangeStart netip.Addr
	rangeEnd   netip.Addr

	nextIP     netip.Addr
	nextID     int64
	ips        map[int64]*mockIP
	allocCalls int
}

func newMockNetBox(prefixID int64, cidr string, customFields map[string]any) *mockNetBox {
	p := netip.MustParsePrefix(cidr)
	m := &mockNetBox{
		prefixID:     prefixID,
		prefixCIDR:   cidr,
		customFields: customFields,
		nextIP:       p.Addr().Next().Next(), // skip network and gateway
		nextID:       100,
		ips:          map[int64]*mockIP{},
	}
	m.srv = httptest.NewServer(http.HandlerFunc(m.handle))
	return m
}

// newMockNetBoxWithRange is newMockNetBox plus an IP range start..end inside
// the prefix; allocations start at the range's first address.
func newMockNetBoxWithRange(prefixID, rangeID int64, cidr, start, end string, customFields map[string]any) *mockNetBox {
	m := newMockNetBox(prefixID, cidr, customFields)
	m.rangeID = rangeID
	m.rangeStart = netip.MustParseAddr(start)
	m.rangeEnd = netip.MustParseAddr(end)
	m.nextIP = m.rangeStart
	return m
}

// rangeSize counts the addresses in start..end inclusive.
func (m *mockNetBox) rangeSize() int64 {
	n := int64(1)
	for a := m.rangeStart; a != m.rangeEnd; a = a.Next() {
		n++
	}
	return n
}

func (m *mockNetBox) rangeJSON() map[string]any {
	bits := netip.MustParsePrefix(m.prefixCIDR).Bits()
	return map[string]any{
		"id":            m.rangeID,
		"start_address": fmt.Sprintf("%s/%d", m.rangeStart, bits),
		"end_address":   fmt.Sprintf("%s/%d", m.rangeEnd, bits),
		"size":          m.rangeSize(),
		"custom_fields": m.customFields,
	}
}

func (m *mockNetBox) prefixJSON() map[string]any {
	return map[string]any{
		"id":            m.prefixID,
		"prefix":        m.prefixCIDR,
		"is_pool":       false,
		"custom_fields": m.customFields,
	}
}

var ipPathRe = regexp.MustCompile(`^/api/ipam/ip-addresses/(\d+)/$`)

func (m *mockNetBox) handle(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()

	writeJSON := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if err := json.NewEncoder(w).Encode(v); err != nil {
			panic(err)
		}
	}
	listOf := func(items []any) map[string]any {
		return map[string]any{"count": len(items), "next": "", "results": items}
	}

	switch {
	case r.URL.Path == fmt.Sprintf("/api/ipam/prefixes/%d/", m.prefixID):
		writeJSON(200, m.prefixJSON())

	case r.URL.Path == "/api/ipam/prefixes/":
		if r.URL.Query().Get("prefix") == m.prefixCIDR {
			writeJSON(200, listOf([]any{m.prefixJSON()}))
			return
		}
		writeJSON(200, listOf(nil))

	case r.URL.Path == "/api/ipam/ip-addresses/" && r.Method == http.MethodGet:
		q := r.URL.Query()
		var results []any
		for _, ip := range m.ips {
			if uid := q.Get("cf_capi_claim_uid"); uid != "" {
				if ip.CustomFields["capi_claim_uid"] != uid {
					continue
				}
			}
			if addr := q.Get("address"); addr != "" && ip.Address != addr {
				continue
			}
			results = append(results, ip)
		}
		// The capacity query uses parent=<cidr>&limit=1 and reads count.
		writeJSON(200, map[string]any{"count": len(results), "next": "", "results": results})

	case r.URL.Path == "/api/ipam/ip-addresses/" && r.Method == http.MethodPost:
		var req struct {
			Address      string           `json:"address"`
			Status       string           `json:"status"`
			DNSName      string           `json:"dns_name"`
			Description  string           `json:"description"`
			Tags         []map[string]any `json:"tags"`
			CustomFields map[string]any   `json:"custom_fields"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(400, map[string]any{"detail": err.Error()})
			return
		}
		m.nextID++
		ip := &mockIP{
			ID:           m.nextID,
			Address:      req.Address,
			Status:       map[string]any{"value": req.Status},
			DNSName:      req.DNSName,
			Description:  req.Description,
			Tags:         req.Tags,
			CustomFields: req.CustomFields,
		}
		m.ips[ip.ID] = ip
		writeJSON(201, ip)

	case r.URL.Path == fmt.Sprintf("/api/ipam/prefixes/%d/available-ips/", m.prefixID) && r.Method == http.MethodGet:
		pfx := netip.MustParsePrefix(m.prefixCIDR)
		used := map[netip.Addr]bool{}
		for _, ip := range m.ips {
			if p, err := netip.ParsePrefix(ip.Address); err == nil {
				used[p.Addr()] = true
			}
		}
		var avail []any
		for a := pfx.Addr().Next(); pfx.Contains(a); a = a.Next() {
			if pfx.Addr().Is4() && pfx.Bits() < 31 && !pfx.Contains(a.Next()) {
				// skip broadcast
				break
			}
			if !used[a] {
				avail = append(avail, map[string]any{"address": fmt.Sprintf("%s/%d", a, pfx.Bits())})
			}
		}
		writeJSON(200, avail)

	case r.URL.Path == fmt.Sprintf("/api/ipam/prefixes/%d/available-ips/", m.prefixID) && r.Method == http.MethodPost:
		var req struct {
			Status       string           `json:"status"`
			DNSName      string           `json:"dns_name"`
			Description  string           `json:"description"`
			Tags         []map[string]any `json:"tags"`
			CustomFields map[string]any   `json:"custom_fields"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(400, map[string]any{"detail": err.Error()})
			return
		}
		m.allocCalls++
		m.nextID++
		bits := netip.MustParsePrefix(m.prefixCIDR).Bits()
		ip := &mockIP{
			ID:           m.nextID,
			Address:      fmt.Sprintf("%s/%d", m.nextIP, bits),
			Status:       map[string]any{"value": req.Status},
			DNSName:      req.DNSName,
			Description:  req.Description,
			Tags:         req.Tags,
			CustomFields: req.CustomFields,
		}
		m.nextIP = m.nextIP.Next()
		m.ips[ip.ID] = ip
		writeJSON(201, ip)

	case m.rangeID != 0 && r.URL.Path == fmt.Sprintf("/api/ipam/ip-ranges/%d/", m.rangeID):
		writeJSON(200, m.rangeJSON())

	case m.rangeID != 0 && r.URL.Path == fmt.Sprintf("/api/ipam/ip-ranges/%d/available-ips/", m.rangeID):
		bits := netip.MustParsePrefix(m.prefixCIDR).Bits()
		if r.Method == http.MethodGet {
			var avail []any
			for a := m.nextIP; m.rangeEnd.Next() != a; a = a.Next() {
				avail = append(avail, map[string]any{"address": fmt.Sprintf("%s/%d", a, bits)})
			}
			writeJSON(200, avail)
			return
		}
		var req struct {
			Status       string           `json:"status"`
			DNSName      string           `json:"dns_name"`
			Description  string           `json:"description"`
			Tags         []map[string]any `json:"tags"`
			CustomFields map[string]any   `json:"custom_fields"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(400, map[string]any{"detail": err.Error()})
			return
		}
		if m.rangeEnd.Less(m.nextIP) {
			writeJSON(409, map[string]any{"detail": "No available IPs"})
			return
		}
		m.allocCalls++
		m.nextID++
		ip := &mockIP{
			ID:           m.nextID,
			Address:      fmt.Sprintf("%s/%d", m.nextIP, bits),
			Status:       map[string]any{"value": req.Status},
			DNSName:      req.DNSName,
			Description:  req.Description,
			Tags:         req.Tags,
			CustomFields: req.CustomFields,
		}
		m.nextIP = m.nextIP.Next()
		m.ips[ip.ID] = ip
		writeJSON(201, ip)

	case ipPathRe.MatchString(r.URL.Path):
		id, err := strconv.ParseInt(ipPathRe.FindStringSubmatch(r.URL.Path)[1], 10, 64)
		if err != nil {
			writeJSON(404, map[string]any{"detail": "bad id"})
			return
		}
		ip, ok := m.ips[id]
		if !ok {
			writeJSON(404, map[string]any{"detail": "Not found."})
			return
		}
		switch r.Method {
		case http.MethodDelete:
			delete(m.ips, id)
			w.WriteHeader(204)
		case http.MethodPatch:
			var patch map[string]any
			if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
				writeJSON(400, map[string]any{"detail": err.Error()})
				return
			}
			if s, ok := patch["status"].(string); ok {
				ip.Status = map[string]any{"value": s}
			}
			if s, ok := patch["dns_name"].(string); ok {
				ip.DNSName = s
			}
			if s, ok := patch["description"].(string); ok {
				ip.Description = s
			}
			if tags, ok := patch["tags"].([]any); ok {
				ip.Tags = nil
				for _, tag := range tags {
					if obj, ok := tag.(map[string]any); ok {
						ip.Tags = append(ip.Tags, obj)
					}
				}
			}
			if cf, ok := patch["custom_fields"].(map[string]any); ok {
				if ip.CustomFields == nil {
					ip.CustomFields = map[string]any{}
				}
				for k, v := range cf { // NetBox merges provided keys
					ip.CustomFields[k] = v
				}
			}
			writeJSON(200, ip)
		default:
			writeJSON(405, map[string]any{"detail": "method not allowed"})
		}

	default:
		writeJSON(404, map[string]any{"detail": "unhandled path " + r.URL.Path})
	}
}

// mutateIP edits the stored IP carrying a claim UID in place, simulating an
// out-of-band change in NetBox.
func (m *mockNetBox) mutateIP(uid string, fn func(*mockIP)) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, ip := range m.ips {
		if ip.CustomFields["capi_claim_uid"] == uid {
			fn(ip)
			return true
		}
	}
	return false
}

// deleteByUID removes the stored IP carrying a claim UID, simulating a
// manual deletion in NetBox, and returns its address.
func (m *mockNetBox) deleteByUID(uid string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, ip := range m.ips {
		if ip.CustomFields["capi_claim_uid"] == uid {
			delete(m.ips, id)
			return ip.Address
		}
	}
	return ""
}

// findByUID returns the stored IP carrying a claim UID, or nil.
func (m *mockNetBox) findByUID(uid string) *mockIP {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, ip := range m.ips {
		if ip.CustomFields["capi_claim_uid"] == uid {
			cp := *ip
			return &cp
		}
	}
	return nil
}

func (m *mockNetBox) allocationCalls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.allocCalls
}

func (m *mockNetBox) close() { m.srv.Close() }
