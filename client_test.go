package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func setup(t *testing.T, k string, f http.HandlerFunc) *serviceClient {
	t.Helper()
	s := httptest.NewServer(f)
	t.Cleanup(s.Close)
	c, e := newServiceClient(map[string]any{"base_url": s.URL, "kind": k, "source_id": "test"})
	if e != nil {
		t.Fatal(e)
	}
	return c
}
func TestOpen(t *testing.T) {
	c := setup(t, "opendtu", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("non GET")
		}
		fmt.Fprint(w, `{"inverters":[{"serial":"123456","name":"inverter","reachable":true,"poll_enabled":true,"data_age":1,"AC":{"0":{"Power":{"v":0,"u":"W"},"Voltage":{"v":231,"u":"V"}}},"INV":{"0":{"YieldTotal":{"v":12,"u":"kWh"}}}}]}`)
	})
	d, e := c.devices(context.Background())
	if e != nil || len(d) != 1 || d[0].Metrics["power_w"] != 0.0 || d[0].Metrics["yield_total_kwh"] != 12.0 {
		t.Fatalf("%+v %v", d, e)
	}
}
func TestAhoy(t *testing.T) {
	c := setup(t, "ahoy", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/inverter/list":
			fmt.Fprint(w, `{"inverter":[{"id":1,"serial":"abcdef","name":"a","enabled":true}]}`)
		case "/api/index":
			fmt.Fprintf(w, `{"inverter":[{"id":1,"is_avail":true,"ts_last_success":%d}]}`, time.Now().Unix())
		case "/api/live":
			fmt.Fprint(w, `{"ch0_fld_names":["P_AC","YieldTotal","Temp"]}`)
		case "/api/inverter/id/1":
			fmt.Fprint(w, `{"ch":[[0,42,23.5]]}`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	})
	d, e := c.devices(context.Background())
	if e != nil || len(d) != 1 || d[0].ID != "abcdef" || d[0].Metrics["power_w"] != 0.0 || d[0].Metrics["yield_total_kwh"] != 42.0 {
		t.Fatalf("%+v %v", d, e)
	}
}
func TestStale(t *testing.T) {
	c := setup(t, "opendtu", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"inverters":[{"serial":"123456","reachable":true,"poll_enabled":true,"data_age":3600,"AC":{"0":{"Power":{"v":99,"u":"W"}}}}]}`)
	})
	d, e := c.devices(context.Background())
	if e != nil || len(d) != 1 || len(d[0].Metrics) != 0 {
		t.Fatalf("%+v %v", d, e)
	}
}
func TestRedirect(t *testing.T) {
	c := setup(t, "opendtu", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "http://127.0.0.1:1", 302) })
	if _, e := c.devices(context.Background()); e == nil {
		t.Fatal("accepted redirect")
	}
}
