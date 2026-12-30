package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var validID = regexp.MustCompile("^[A-Za-z0-9_.-]{1,80}$")

type serviceClient struct {
	base, source, kind, user, password string
	http                               *http.Client
}

func pluginForm() map[string]any {
	return map[string]any{"type": "object", "title": "Hoymiles DTU read-only", "required": []string{"source_id", "base_url", "kind"}, "properties": map[string]any{"source_id": map[string]any{"type": "string", "title": "Stable site source ID"}, "base_url": map[string]any{"type": "string", "title": "DTU origin"}, "kind": map[string]any{"type": "string", "enum": []string{"opendtu", "ahoy"}, "title": "Firmware"}, "username": map[string]any{"type": "string", "title": "HTTP basic user"}, "password": map[string]any{"type": "string", "title": "HTTP basic password", "inputType": "password"}}}
}
func newServiceClient(cfg map[string]any) (*serviceClient, error) {
	base := strings.TrimRight(value(cfg, "base_url"), "/")
	u, e := url.Parse(base)
	kind := value(cfg, "kind")
	source := value(cfg, "source_id")
	if e != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || !validID.MatchString(source) || (kind != "opendtu" && kind != "ahoy") {
		return nil, fmt.Errorf("invalid DTU configuration")
	}
	user, pwd := value(cfg, "username"), value(cfg, "password")
	if (user == "") != (pwd == "") {
		return nil, fmt.Errorf("provide both username and password")
	}
	t := &http.Transport{DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
		h, p, e := net.SplitHostPort(addr)
		if e != nil {
			return nil, e
		}
		return allowedDial(ctx, h, p)
	}, DisableKeepAlives: true}
	return &serviceClient{base, source, kind, user, pwd, &http.Client{Transport: t, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return fmt.Errorf("redirect blocked") }}}, nil
}
func (c *serviceClient) get(ctx context.Context, path string, out any) error {
	r, e := http.NewRequestWithContext(ctx, "GET", c.base+path, nil)
	if e != nil {
		return fmt.Errorf("bad request")
	}
	if c.user != "" {
		r.SetBasicAuth(c.user, c.password)
	}
	res, e := c.http.Do(r)
	if e != nil {
		return fmt.Errorf("DTU unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("DTU status %d", res.StatusCode)
	}
	b, e := io.ReadAll(io.LimitReader(res.Body, 1<<20+1))
	if e != nil || len(b) > 1<<20 {
		return fmt.Errorf("DTU response too large")
	}
	if e = json.Unmarshal(b, out); e != nil {
		return fmt.Errorf("invalid DTU response")
	}
	return nil
}

type field struct {
	V *float64 `json:"v"`
	U string   `json:"u"`
}
type inv struct {
	Serial    string                      `json:"serial"`
	Name      string                      `json:"name"`
	Reachable bool                        `json:"reachable"`
	Poll      bool                        `json:"poll_enabled"`
	Age       *float64                    `json:"data_age"`
	AC        map[string]map[string]field `json:"AC"`
	INV       map[string]map[string]field `json:"INV"`
}
type openResp struct {
	Inverters []inv `json:"inverters"`
}

func (c *serviceClient) devices(ctx context.Context) ([]remoteDevice, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if c.kind == "ahoy" {
		return c.ahoy(ctx)
	}
	var list openResp
	if e := c.get(ctx, "/api/livedata/status", &list); e != nil {
		return nil, e
	}
	if list.Inverters == nil || len(list.Inverters) > 32 {
		return nil, fmt.Errorf("invalid inverter inventory")
	}
	out := []remoteDevice{}
	seen := map[string]bool{}
	for _, d := range list.Inverters {
		if !validID.MatchString(d.Serial) || seen[d.Serial] {
			return nil, fmt.Errorf("invalid inverter identity")
		}
		seen[d.Serial] = true
		dev := remoteDevice{ID: d.Serial, Name: d.Name, UpdatedAt: time.Now(), Metrics: map[string]any{}}
		if d.Reachable && d.Poll {
			var detail openResp
			if e := c.get(ctx, "/api/livedata/status?inv="+url.QueryEscape(d.Serial), &detail); e != nil || len(detail.Inverters) != 1 || detail.Inverters[0].Serial != d.Serial {
				// A missing/mismatched detail is not evidence of any measurement.
				// Preserve this inventory identity as unavailable; keep other independently verified data.
				out = append(out, dev)
				continue
			}
			v := detail.Inverters[0]
			if v.Reachable && v.Poll && v.Age != nil && *v.Age >= 0 && *v.Age <= 120 {
				convert := func(f field, key, unit string) {
					if f.V != nil && f.U == unit && !math.IsNaN(*f.V) && !math.IsInf(*f.V, 0) {
						dev.Metrics[key] = *f.V
					}
				}
				convert(v.AC["0"]["Power"], "power_w", "W")
				convert(v.AC["0"]["Voltage"], "voltage_v", "V")
				convert(v.AC["0"]["Current"], "current_a", "A")
				convert(v.INV["0"]["YieldDay"], "yield_day_wh", "Wh")
				convert(v.INV["0"]["YieldTotal"], "yield_total_kwh", "kWh")
				convert(v.INV["0"]["Temperature"], "temperature_c", "°C")
				dev.UpdatedAt = time.Now().Add(-time.Duration(*v.Age * float64(time.Second)))
			}
		}
		out = append(out, dev)
	}
	return out, nil
}

type ahoyEntry struct {
	ID        int    `json:"id"`
	Serial    string `json:"serial"`
	Name      string `json:"name"`
	Enabled   bool   `json:"enabled"`
	Available bool   `json:"is_avail"`
	Last      int64  `json:"ts_last_success"`
}
type ahoyList struct {
	Inverter []ahoyEntry `json:"inverter"`
}

func (c *serviceClient) ahoy(ctx context.Context) ([]remoteDevice, error) {
	var list, index ahoyList
	if e := c.get(ctx, "/api/inverter/list", &list); e != nil {
		return nil, e
	}
	if list.Inverter == nil || len(list.Inverter) > 32 {
		return nil, fmt.Errorf("invalid Ahoy inventory")
	}
	if e := c.get(ctx, "/api/index", &index); e != nil {
		return nil, e
	}
	var live struct {
		Names []string `json:"ch0_fld_names"`
	}
	if e := c.get(ctx, "/api/live", &live); e != nil {
		return nil, e
	}
	if len(live.Names) == 0 || len(live.Names) > 64 {
		return nil, fmt.Errorf("invalid Ahoy field names")
	}
	out := []remoteDevice{}
	seen := map[string]bool{}
	slots := map[int]bool{}
	for _, d := range list.Inverter {
		if !d.Enabled || d.Serial == "0" {
			continue
		}
		if !validID.MatchString(d.Serial) || seen[d.Serial] || slots[d.ID] || d.ID < 0 || d.ID > 255 {
			return nil, fmt.Errorf("invalid Ahoy identity")
		}
		seen[d.Serial] = true
		slots[d.ID] = true
		dev := remoteDevice{ID: d.Serial, Name: d.Name, UpdatedAt: time.Now(), Metrics: map[string]any{}}
		// A duplicated slot in the index is ambiguous, even if one row appears fresh.
		count := 0
		for _, i := range index.Inverter {
			if i.ID == d.ID {
				count++
			}
		}
		if count != 1 {
			out = append(out, dev)
			continue
		}
		for _, i := range index.Inverter {
			if i.ID != d.ID || (i.Serial != "" && i.Serial != d.Serial) || !i.Available || i.Last <= 0 || time.Since(time.Unix(i.Last, 0)) > 2*time.Minute || i.Last > time.Now().Add(5*time.Second).Unix() {
				continue
			}
			var detail struct {
				Channels [][]*float64 `json:"ch"`
			}
			if e := c.get(ctx, "/api/inverter/id/"+strconv.Itoa(d.ID), &detail); e != nil || len(detail.Channels) == 0 || len(detail.Channels[0]) != len(live.Names) {
				break
			}
			keys := map[string]string{"P_AC": "power_w", "U_AC": "voltage_v", "I_AC": "current_a", "YieldDay": "yield_day_wh", "YieldTotal": "yield_total_kwh", "Temp": "temperature_c"}
			for j, f := range live.Names {
				if k := keys[f]; k != "" && detail.Channels[0][j] != nil {
					dev.Metrics[k] = *detail.Channels[0][j]
				}
			}
			dev.UpdatedAt = time.Unix(i.Last, 0)
		}
		out = append(out, dev)
	}
	// Re-read inventory to avoid attributing shifted slot IDs to an old serial.
	var after ahoyList
	if e := c.get(ctx, "/api/inverter/list", &after); e != nil {
		return nil, e
	}
	if len(after.Inverter) != len(list.Inverter) {
		return nil, fmt.Errorf("Ahoy inventory changed")
	}
	for i := range after.Inverter {
		if after.Inverter[i].ID != list.Inverter[i].ID || after.Inverter[i].Serial != list.Inverter[i].Serial {
			return nil, fmt.Errorf("Ahoy inventory changed")
		}
	}
	return out, nil
}

// A per-pass cache is private to a production tick and only shared by owner-scoped bindings.
type pollKey struct{ scope, base, source, kind, user, password string }
type pollResult struct {
	devices []remoteDevice
	err     error
}
type pollSnapshots map[pollKey]pollResult

func (p pollSnapshots) devices(ctx context.Context, cfg map[string]any) ([]remoteDevice, error) {
	c, err := newServiceClient(cfg)
	if err != nil {
		return nil, err
	}
	scope := value(cfg, pollScopeField)
	if scope == "" {
		return c.devices(ctx)
	}
	k := pollKey{scope, c.base, c.source, c.kind, c.user, c.password}
	if r, ok := p[k]; ok {
		return r.devices, r.err
	}
	d, e := c.devices(ctx)
	p[k] = pollResult{d, e}
	return d, e
}
