package main

import (
	"context"
	"encoding/json"
	"fmt"
	sdk "github.com/thingspanel/device-connector-sdk-go"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestOpenDTUSnapshotEight(t *testing.T) {
	var reads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		var inverters []map[string]any
		if serial := r.URL.Query().Get("inv"); serial != "" {
			// Mismatched response must never populate the requested serial; subsequent healthy neighbors still sampled.
			if serial == "s2" {
				serial = "other"
			}
			age := 1
			if serial == "s3" {
				age = 3600
			}
			inverters = []map[string]any{{"serial": serial, "reachable": true, "poll_enabled": true, "data_age": age, "AC": map[string]any{"0": map[string]any{"Power": map[string]any{"v": 0, "u": "W"}}}}}
		} else {
			for i := 0; i < 8; i++ {
				inverters = append(inverters, map[string]any{"serial": fmt.Sprintf("s%d", i), "reachable": true, "poll_enabled": true})
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"inverters": inverters})
	}))
	defer srv.Close()
	cfg := map[string]any{"base_url": srv.URL, "kind": "opendtu", "source_id": "site"}
	scope := marshal([]string{"tenant", "access"})
	cache := make(pollSnapshots)
	for i := 0; i < 8; i++ {
		d, e := cache.devices(context.Background(), scopedConfig(cfg, scope))
		if e != nil || len(d) != 8 {
			t.Fatalf("%v %v", d, e)
		}
		for _, v := range d {
			if v.ID == "s2" || v.ID == "s3" {
				if len(v.Metrics) != 0 {
					t.Fatal("mismatched or stale report")
				}
			} else if p, ok := v.Metrics["power_w"]; !ok || p != 0.0 {
				t.Fatalf("healthy zero lost: %v", v)
			}
		}
	}
	if reads.Load() != 9 {
		t.Fatalf("wanted 9 calls for 8 lamps, got %d", reads.Load())
	}
	for _, s := range []string{marshal([]string{"tenant", "access2"}), marshal([]string{"tenant2", "access"}), "", ""} {
		if _, e := cache.devices(context.Background(), scopedConfig(cfg, s)); e != nil {
			t.Fatal(e)
		}
	}
	if reads.Load() != 45 {
		t.Fatalf("scope isolation %d", reads.Load())
	}
	rot := clone(cfg)
	rot["username"] = "u"
	rot["password"] = "p"
	if _, e := cache.devices(context.Background(), scopedConfig(rot, scope)); e != nil {
		t.Fatal(e)
	}
	if reads.Load() != 54 {
		t.Fatal("credentials shared")
	}
	if _, e := make(pollSnapshots).devices(context.Background(), scopedConfig(cfg, scope)); e != nil {
		t.Fatal(e)
	}
	if reads.Load() != 63 {
		t.Fatal("cache retained across rounds")
	}
}
func TestAhoySnapshotEightAndFence(t *testing.T) {
	var reads, lists atomic.Int32
	var shift atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		switch r.URL.Path {
		case "/api/inverter/list":
			count := lists.Add(1)
			var rows []map[string]any
			for i := 0; i < 8; i++ {
				serial := fmt.Sprintf("s%d", i)
				if shift.Load() && count%2 == 0 && i == 0 {
					serial = "replacement"
				}
				rows = append(rows, map[string]any{"id": i, "serial": serial, "enabled": true})
			}
			json.NewEncoder(w).Encode(map[string]any{"inverter": rows})
		case "/api/index":
			var rows []map[string]any
			for i := 0; i < 8; i++ {
				rows = append(rows, map[string]any{"id": i, "is_avail": true, "ts_last_success": time.Now().Unix()})
			}
			json.NewEncoder(w).Encode(map[string]any{"inverter": rows})
		case "/api/live":
			fmt.Fprint(w, `{"ch0_fld_names":["P_AC"]}`)
		default:
			slot, e := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/api/inverter/id/"))
			if e != nil {
				t.Error("invalid slot")
				http.NotFound(w, r)
				return
			}
			if slot == 2 {
				http.Error(w, "fixture unavailable", 503)
				return
			}
			fmt.Fprintf(w, `{"ch":[[%d]]}`, slot)
		}
	}))
	defer srv.Close()
	cfg := map[string]any{"base_url": srv.URL, "kind": "ahoy", "source_id": "site"}
	scope := marshal([]string{"tenant", "access"})
	cache := make(pollSnapshots)
	for i := 0; i < 8; i++ {
		d, e := cache.devices(context.Background(), scopedConfig(cfg, scope))
		if e != nil || len(d) != 8 {
			t.Fatalf("%v %v", d, e)
		}
		for j, v := range d {
			if j == 2 {
				if len(v.Metrics) != 0 {
					t.Fatal("failed slot data")
				}
			} else if v.Metrics["power_w"] != float64(j) {
				t.Fatalf("slot %d data %v", j, v)
			}
		}
	}
	if reads.Load() != 12 {
		t.Fatalf("wanted 12 GET, got %d", reads.Load())
	}
	shift.Store(true)
	c := make(pollSnapshots)
	if d, e := c.devices(context.Background(), scopedConfig(cfg, scope)); e == nil || len(d) != 0 {
		t.Fatalf("inventory shift not rejected %v %v", d, e)
	}
	if _, e := c.devices(context.Background(), scopedConfig(cfg, scope)); e == nil {
		t.Fatal("cached failure became data")
	}
	if reads.Load() != 24 {
		t.Fatalf("failure retried %d", reads.Load())
	}
}
func TestAuthoritativeScopeReconcile(t *testing.T) {
	ctx := context.Background()
	h := newHandler(sdk.ConnectorInfo{})
	voucher := map[string]any{"source_id": "s", "kind": "opendtu", "base_url": "http://127.0.0.1", pollScopeField: "forged"}
	if e := h.OnDeviceAdd(ctx, sdk.DeviceAddRequest{DeviceID: "callback", DeviceConfig: voucher}); e != nil {
		t.Fatal(e)
	}
	cfgs, _ := h.snapshot()
	if value(cfgs["callback"], pollScopeField) != "" {
		t.Fatal("forged callback scope")
	}
	if e := h.OnConfigUpdate(ctx, sdk.ConfigUpdateRequest{DeviceID: "callback", DeviceConfig: voucher}); e != nil {
		t.Fatal(e)
	}
	cfgs, _ = h.snapshot()
	if value(cfgs["callback"], pollScopeField) != "" {
		t.Fatal("forged updated scope")
	}
	mk := func(tenant, access, id string) map[string]any {
		return map[string]any{"tenant_id": tenant, "id": access, "voucher": voucher, "devices": []any{map[string]any{"id": id, "voucher": map[string]any{"username": "fixture"}, "protocol_config": map[string]any{"remote_id": "s1", "device_number": deviceNumber("s|s1")}}}}
	}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/plugin/service/access/list" || r.Header.Get("Authorization") == "" {
			t.Error("missing owner SDK route")
		}
		json.NewEncoder(w).Encode(map[string]any{"code": 200, "data": []any{mk("tenant-a", "a", "d1"), mk("tenant-b", "a", "d2"), mk("", "b", "d3")}})
	}))
	defer api.Close()
	c := sdk.NewPlatformClient(sdk.ConnectorInfo{BackendURL: api.URL, ServiceIdentifier: "hoymiles-dtu", RuntimeToken: "pri_0123456789abcdef.0123456789abcdef0123456789abcdef0123456789abcdef"}, nil)
	if e := reconcileOnce(ctx, c, h); e != nil {
		t.Fatal(e)
	}
	cfgs, _ = h.snapshot()
	if len(cfgs) != 3 || value(cfgs["d1"], pollScopeField) != marshal([]string{"tenant-a", "a"}) || value(cfgs["d2"], pollScopeField) == value(cfgs["d1"], pollScopeField) || value(cfgs["d3"], pollScopeField) != "" {
		t.Fatal("owner scope incorrect")
	}
}
