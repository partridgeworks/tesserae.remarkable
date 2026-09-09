package tesserae

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func identity() Identity {
	rot := 0
	return Identity{DeviceID: "remarkable2-abc123", Kind: "remarkable_2", PanelW: 1404, PanelH: 1872, Rotation: &rot, Gamut: "gray_16", MAC: "d4:12:43:d5:95:4c", FWVersion: "test"}
}

func TestDiscoverUnregisteredThenClaimed(t *testing.T) {
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/device/discover" || r.Method != http.MethodPost {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["mac"] != "d4:12:43:d5:95:4c" || body["kind"] != "remarkable_2" || body["rotation"] != float64(0) {
			t.Errorf("identity body wrong: %v", body)
		}
		calls++
		if calls == 1 {
			w.Write([]byte(`{"status":200,"registered":false,"discovered":true,"retry_after_s":7}`))
			return
		}
		w.Header().Set("X-Tesserae-Device-Id", "kitchen")
		w.Header().Set("X-Tesserae-Device-Id-Changed", "true")
		w.Write([]byte(`{"status":200,"registered":true,"device_token":"tok","device_id":"kitchen","config":{"sleep_interval_s":300},"server_time":1}`))
	}))
	defer s.Close()
	c := New()
	first, err := c.Discover(context.Background(), s.URL, identity())
	if err != nil || first.Registered || first.RetryAfter().Seconds() != 7 {
		t.Fatalf("first discover: %+v %v", first, err)
	}
	second, err := c.Discover(context.Background(), s.URL, identity())
	if err != nil || !second.Registered || second.DeviceToken != "tok" || second.DeviceID != "kitchen" || !second.DeviceIDChanged {
		t.Fatalf("second discover: %+v %v", second, err)
	}
}

func TestProbeKindDistinguishesMissingFromExisting(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Pairing-Code") != "000000" {
			t.Errorf("probe should send the dummy code")
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["kind"] == "remarkable_2" {
			w.WriteHeader(400)
			w.Write([]byte(`{"status":400,"error":"unknown device kind 'remarkable_2'"}`))
			return
		}
		w.WriteHeader(403)
		w.Write([]byte(`{"status":403,"error":"invalid or expired pairing code"}`))
	}))
	defer s.Close()
	c := New()
	if p, _ := c.ProbeKind(context.Background(), s.URL, identity()); p != KindMissing {
		t.Fatalf("expected missing, got %v", p)
	}
	id := identity()
	id.Kind = "esp32_client"
	if p, _ := c.ProbeKind(context.Background(), s.URL, id); p != KindExists {
		t.Fatalf("expected exists, got %v", p)
	}
}

func TestRegisterWithCodeAndRateLimit(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("X-Pairing-Code") {
		case "482917":
			w.WriteHeader(201)
			w.Write([]byte(`{"status":201,"device_token":"tok2","server_time":5,"config":{"sleep_interval_s":60},"reused_existing":false}`))
		default:
			w.Header().Set("Retry-After", "42")
			w.WriteHeader(429)
			w.Write([]byte(`{"error":"too many"}`))
		}
	}))
	defer s.Close()
	c := New()
	r, err := c.Register(context.Background(), s.URL, identity(), "482917")
	if err != nil || r.DeviceToken != "tok2" || !r.Registered || r.DeviceID != "remarkable2-abc123" {
		t.Fatalf("register: %+v %v", r, err)
	}
	_, err = c.Register(context.Background(), s.URL, identity(), "111111")
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != 429 || he.RetryAfter.Seconds() != 42 {
		t.Fatalf("expected a 429 with Retry-After, got %v", err)
	}
	if _, err := c.Register(context.Background(), s.URL, identity(), "12"); err == nil {
		t.Fatal("short codes should be rejected locally")
	}
}

func TestFrameStatusesAndAuth(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(401)
			w.Write([]byte(`{"error":"missing token"}`))
			return
		}
		if r.URL.Path != "/api/v1/device/kitchen/frame" {
			t.Errorf("path %s", r.URL.Path)
		}
		switch r.Header.Get("If-None-Match") {
		case `"abc"`:
			w.Header().Set("ETag", `"abc"`)
			w.Header().Set("Content-Location", "/renders/abc.bin")
			w.WriteHeader(304)
		case `"none"`:
			w.WriteHeader(204)
			w.Write([]byte(`{"status":204,"error":"no frame rendered yet for this device"}`))
		default:
			w.Header().Set("ETag", `"abc"`)
			w.Write([]byte(`{"url":"/renders/abc.bin","format":"bin","panel_w":1404,"panel_h":1872,"native_w":1404,"native_h":1872,"render_id":"abc","renderer_id":"esp32_gray_bin__kitchen"}`))
		}
	}))
	defer s.Close()
	c := New()
	sess := Session{Base: s.URL, DeviceID: "kitchen", Token: "tok"}
	fr, err := c.Frame(context.Background(), sess, "", nil)
	if err != nil || fr.Status != 200 || fr.ETag != "abc" || fr.Envelope.URL != s.URL+"/renders/abc.bin" || fr.Envelope.NativeH != 1872 {
		t.Fatalf("200: %+v %v", fr, err)
	}
	fr, err = c.Frame(context.Background(), sess, "abc", nil)
	if err != nil || fr.Status != 304 || fr.ContentLocation != s.URL+"/renders/abc.bin" {
		t.Fatalf("304: %+v %v", fr, err)
	}
	fr, err = c.Frame(context.Background(), sess, "none", nil)
	if err != nil || fr.Status != 204 {
		t.Fatalf("204: %+v %v", fr, err)
	}
	_, err = c.Frame(context.Background(), Session{Base: s.URL, DeviceID: "kitchen", Token: "bad"}, "", nil)
	if !IsAuthError(err) {
		t.Fatalf("expected an auth error, got %v", err)
	}
}

func TestStatusParsesScheduleAndConfig(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["battery_pct"] != float64(96) || body["can_stay_awake"] != true {
			t.Errorf("heartbeat body wrong: %v", body)
		}
		w.Write([]byte(`{"status":200,"config":{"sleep_interval_s":900,"always_on":true,"awake_poll_s":15},"next_poll_s":15,"wake_at":1700000000,"server_time":1699999000,"local_time":"2026-06-22T19:00:00+01:00","tz":"Europe/London","overlay_values":{"seq":1}}`))
	}))
	defer s.Close()
	c := New()
	st, err := c.Status(context.Background(), Session{Base: s.URL, DeviceID: "k", Token: "t"}, map[string]any{"battery_pct": 96, "can_stay_awake": true})
	if err != nil {
		t.Fatal(err)
	}
	if st.NextPollS != 15 || st.WakeAt != 1700000000 || !st.AlwaysOn() || st.TZ != "Europe/London" {
		t.Fatalf("status: %+v", st)
	}
	if d, ok := st.SleepInterval(); !ok || d.Seconds() != 900 {
		t.Fatalf("sleep interval: %v %v", d, ok)
	}
	if d, ok := st.AwakePoll(); !ok || d.Seconds() != 15 {
		t.Fatalf("awake poll: %v %v", d, ok)
	}
}

func TestHTTPErrorMessagesAreReadable(t *testing.T) {
	e := &HTTPError{Status: 400, Body: `{"status":400,"error":"unknown device kind 'x'"}`}
	if !strings.Contains(e.Error(), "unknown device kind") {
		t.Fatalf("got %q", e.Error())
	}
	html := &HTTPError{Status: 200, Body: "<!doctype html><html>"}
	if !strings.Contains(html.Error(), "HTML") {
		t.Fatalf("got %q", html.Error())
	}
}

func TestDownloadLimitsAndPolicy(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(make([]byte, 100))
	}))
	defer s.Close()
	c := New()
	if _, _, err := c.Download(context.Background(), s.URL+"/renders/x.bin", 50); err == nil {
		t.Fatal("oversized frames should be refused")
	}
	b, _, err := c.Download(context.Background(), s.URL+"/renders/x.bin", 200)
	if err != nil || len(b) != 100 {
		t.Fatalf("download: %d %v", len(b), err)
	}
	if _, _, err := c.Download(context.Background(), "http://example.com/x.bin", 200); err == nil {
		t.Fatal("plain HTTP to a public host must be refused")
	}
}
