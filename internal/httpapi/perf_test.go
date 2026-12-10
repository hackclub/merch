package httpapi

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/hackclub/merch/internal/store"
	"github.com/hackclub/merch/internal/swag"
)

// JSON from the API is gzipped when the browser takes it: the catalog is about 65 KB raw and
// 14 KB gzipped, which fits in the first round trip to a server in Finland.
func TestAPIResponsesAreGzipped(t *testing.T) {
	h := newHarness(t)
	h.mkItem("Sti/A", true)
	get := func(enc string) *http.Response {
		req, _ := http.NewRequest("GET", h.srv.URL+"/api/catalog", nil)
		if enc != "" {
			req.Header.Set("Accept-Encoding", enc)
		}
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		return resp
	}

	resp := get("gzip, deflate, br")
	if resp.Header.Get("Content-Encoding") != "gzip" || resp.Header.Get("Vary") != "Accept-Encoding" {
		t.Fatalf("headers = %v", resp.Header)
	}
	zr, err := gzip.NewReader(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var cat struct{ Items []map[string]any }
	if err := json.NewDecoder(zr).Decode(&cat); err != nil || len(cat.Items) != 1 {
		t.Fatalf("decode = %v %+v", err, cat)
	}

	plain := get("")
	if plain.Header.Get("Content-Encoding") != "" {
		t.Fatalf("plain headers = %v", plain.Header)
	}
	if err := json.NewDecoder(plain.Body).Decode(&cat); err != nil {
		t.Fatal(err)
	}
	if refused := get("gzip;q=0"); refused.Header.Get("Content-Encoding") != "" {
		t.Fatalf("gzip;q=0 headers = %v", refused.Header)
	}
}

// Once the warehouse's SKU list is a minute old, the catalog still answers at once with it and
// fetches a fresh one in the background, instead of making a visitor wait on the warehouse.
func TestStaleSKUsServeWhileRefreshing(t *testing.T) {
	var mu sync.Mutex
	now := time.Date(2026, 10, 21, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	h := newHarness(t, func(d *Deps) { d.Now = clock })
	h.mkItem("Sti/A", true)
	anon := h.client("")
	if code := h.do(anon, "GET", "/api/catalog", nil, nil); code != 200 || h.wh.skuCalls != 1 {
		t.Fatalf("first catalog = %d, calls %d", code, h.wh.skuCalls)
	}

	mu.Lock()
	now = now.Add(2 * time.Minute)
	mu.Unlock()
	wait := make(chan struct{})
	h.wh.mu.Lock()
	h.wh.skuWait = wait
	h.wh.mu.Unlock()
	done := make(chan map[string]any)
	go func() {
		var cat map[string]any
		h.do(anon, "GET", "/api/catalog", nil, &cat)
		done <- cat
	}()
	select {
	case cat := <-done:
		if st, _ := cat["stock"].(map[string]any); st["Sti/A"] == nil {
			t.Fatalf("stale catalog has no stock: %v", cat["stock"])
		}
	case <-time.After(2 * time.Second):
		close(wait)
		t.Fatal("catalog waited on the warehouse")
	}
	close(wait)
	// The refresh lands in the background, once.
	deadline := time.Now().Add(2 * time.Second)
	for {
		h.wh.mu.Lock()
		calls := h.wh.skuCalls
		h.wh.mu.Unlock()
		if calls == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("warehouse calls = %d, want 2", calls)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAdminRequestsOpenFilterAndCounts(t *testing.T) {
	h := newHarness(t)
	it := h.mkItem("Sti/A", true)
	user, admin := h.client(userEmail), h.client(adminEmail)
	lines := []swag.Line{{ItemID: it.ID, Quantity: 1}}

	var rPending, rAwaiting, rDisp, rRej store.Request
	h.do(user, "POST", "/api/requests", map[string]any{"purpose": "personal", "address": usAddr, "lines": lines}, &rPending)
	h.do(user, "POST", "/api/requests", map[string]any{"purpose": "personal", "customs_ok": true, "address": deAddr, "lines": lines}, &rAwaiting)
	h.do(user, "POST", "/api/requests", map[string]any{"purpose": "personal", "address": usAddr, "lines": lines}, &rDisp)
	h.do(user, "POST", "/api/requests", map[string]any{"purpose": "personal", "address": usAddr, "lines": lines}, &rRej)

	if code := h.do(admin, "POST", fmt.Sprintf("/api/admin/requests/%d/dispatch", rDisp.ID), map[string]any{}, nil); code != 200 {
		t.Fatalf("dispatch = %d", code)
	}
	if code := h.do(admin, "POST", fmt.Sprintf("/api/admin/requests/%d/reject", rRej.ID), map[string]any{"note": "nope"}, nil); code != 200 {
		t.Fatalf("reject = %d", code)
	}

	var openResp struct {
		Requests []viewed       `json:"requests"`
		Counts   map[string]int `json:"counts"`
	}
	if code := h.do(admin, "GET", "/api/admin/requests?status=open", nil, &openResp); code != 200 {
		t.Fatalf("open = %d", code)
	}
	if len(openResp.Requests) != 2 {
		t.Fatalf("open requests = %d, want 2", len(openResp.Requests))
	}
	wantCounts := map[string]int{"": 4, "open": 2, "pending": 1, "awaiting_payment": 1, "dispatched": 1, "rejected": 1, "cancelled": 0}
	for k, v := range wantCounts {
		if openResp.Counts[k] != v {
			t.Errorf("open counts[%q] = %d, want %d (all: %v)", k, openResp.Counts[k], v, openResp.Counts)
		}
	}

	var allResp struct {
		Requests []viewed       `json:"requests"`
		Counts   map[string]int `json:"counts"`
	}
	if code := h.do(admin, "GET", "/api/admin/requests", nil, &allResp); code != 200 {
		t.Fatalf("all = %d", code)
	}
	if len(allResp.Requests) != 4 {
		t.Fatalf("all requests = %d, want 4", len(allResp.Requests))
	}
	for k, v := range wantCounts {
		if allResp.Counts[k] != v {
			t.Errorf("all counts[%q] = %d, want %d", k, allResp.Counts[k], v)
		}
	}
}
