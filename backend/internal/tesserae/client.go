// Package tesserae implements the client side of the Tesserae v1 REST device
// API: discovery and pairing, the frame poll, the status heartbeat, and log
// forwarding. See https://docs.tesserae.ink/dev/client-protocol/.
package tesserae

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"tesserae-remarkable/backend/internal/config"
)

// Client talks to one Tesserae server. It is safe for concurrent use.
type Client struct {
	HTTP      *http.Client
	UserAgent string
}

func New() *Client {
	return &Client{HTTP: &http.Client{Timeout: 45 * time.Second, CheckRedirect: sameOriginRedirect}, UserAgent: "tesserae-remarkable/dev"}
}

// Identity is what the device announces on /discover and /register.
type Identity struct {
	DeviceID  string `json:"device_id"`
	Kind      string `json:"kind"`
	PanelW    int    `json:"panel_w,omitempty"`
	PanelH    int    `json:"panel_h,omitempty"`
	Rotation  *int   `json:"rotation,omitempty"`
	Gamut     string `json:"gamut,omitempty"`
	Name      string `json:"name,omitempty"`
	FWVersion string `json:"fw_version,omitempty"`
	MAC       string `json:"mac"`
	Format    string `json:"format,omitempty"`
}

// Session identifies a paired device.
type Session struct {
	Base     string
	DeviceID string
	Token    string
}

// PairResult is the decoded /discover or /register response.
type PairResult struct {
	Status          int            `json:"status"`
	Registered      bool           `json:"registered"`
	Discovered      bool           `json:"discovered"`
	DeviceToken     string         `json:"device_token"`
	DeviceID        string         `json:"device_id"`
	DeviceIDChanged bool           `json:"device_id_changed"`
	RetryAfterS     int            `json:"retry_after_s"`
	Config          map[string]any `json:"config"`
	ServerTime      int64          `json:"server_time"`
	NextStep        string         `json:"next_step"`
	ReusedExisting  bool           `json:"reused_existing"`
	Error           string         `json:"error"`
}

// RetryAfter is how long the server asked us to wait before the next
// discover poll, defaulting to 30 seconds.
func (p PairResult) RetryAfter() time.Duration {
	if p.RetryAfterS <= 0 {
		return 30 * time.Second
	}
	return time.Duration(p.RetryAfterS) * time.Second
}

// FrameEnvelope is the JSON body of a 200 /frame response. Renderer-specific
// hints are optional; unknown fields are ignored so new renderers do not
// break the client.
type FrameEnvelope struct {
	URL        string        `json:"url"`
	Format     string        `json:"format"`
	PanelW     int           `json:"panel_w"`
	PanelH     int           `json:"panel_h"`
	NativeW    int           `json:"native_w"`
	NativeH    int           `json:"native_h"`
	RenderID   string        `json:"render_id"`
	RendererID string        `json:"renderer_id"`
	Rotate     int           `json:"rotate"`
	Scale      string        `json:"scale"`
	BG         string        `json:"bg"`
	Saturation float64       `json:"saturation"`
	Rotation   *RotationInfo `json:"rotation"`
}

// RotationInfo describes where the device sits in a server-side rotation.
type RotationInfo struct {
	RotationID     string `json:"rotation_id"`
	StepIndex      int    `json:"step_index"`
	StepPageID     string `json:"step_page_id"`
	StepCount      int    `json:"step_count"`
	ManualOverride bool   `json:"manual_override"`
	OverrideUntil  string `json:"override_until"`
}

// FrameResult carries the HTTP outcome of a frame poll. Status is 200 when
// Envelope is populated, 304 when the cached frame is still current, and 204
// when the server has no frame for this device yet.
type FrameResult struct {
	Status          int
	ETag            string
	ContentLocation string
	Envelope        FrameEnvelope
}

// StatusResponse is the decoded /status reply.
type StatusResponse struct {
	Config          map[string]any `json:"config"`
	NextPollS       int            `json:"next_poll_s"`
	WakeAt          int64          `json:"wake_at"`
	ServerTime      int64          `json:"server_time"`
	LocalTime       string         `json:"local_time"`
	TZ              string         `json:"tz"`
	TZOffsetSeconds int            `json:"tz_offset_seconds"`
	DSTActive       bool           `json:"dst_active"`
	Rotation        *RotationInfo  `json:"rotation"`
}

// SleepInterval returns config.sleep_interval_s when present.
func (s StatusResponse) SleepInterval() (time.Duration, bool) {
	return configDuration(s.Config, "sleep_interval_s")
}

// AwakePoll returns config.awake_poll_s when present.
func (s StatusResponse) AwakePoll() (time.Duration, bool) {
	return configDuration(s.Config, "awake_poll_s")
}

// AlwaysOn reports config.always_on.
func (s StatusResponse) AlwaysOn() bool {
	v, ok := s.Config["always_on"]
	if !ok {
		return false
	}
	b, _ := v.(bool)
	return b
}

func configDuration(cfg map[string]any, key string) (time.Duration, bool) {
	v, ok := cfg[key]
	if !ok {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return time.Duration(n) * time.Second, n > 0
	case int:
		return time.Duration(n) * time.Second, n > 0
	case string:
		i, err := strconv.Atoi(n)
		return time.Duration(i) * time.Second, err == nil && i > 0
	}
	return 0, false
}

// HTTPError is a non-success response. RetryAfter is populated from the
// Retry-After header when the server sent one (429).
type HTTPError struct {
	Status     int
	Body       string
	RetryAfter time.Duration
}

func (e *HTTPError) Error() string {
	msg := serverMessage(e.Body)
	if msg != "" {
		return fmt.Sprintf("Tesserae returned HTTP %d: %s", e.Status, msg)
	}
	return fmt.Sprintf("Tesserae returned HTTP %d", e.Status)
}

// IsAuthError reports whether err is a 401 or 403, which means the device
// token is no longer valid and the device must pair again.
func IsAuthError(err error) bool {
	var he *HTTPError
	return errors.As(err, &he) && (he.Status == http.StatusUnauthorized || he.Status == http.StatusForbidden)
}

// RetryAfter extracts the server's Retry-After from err, or zero.
func RetryAfter(err error) time.Duration {
	var he *HTTPError
	if errors.As(err, &he) {
		return he.RetryAfter
	}
	return 0
}

func serverMessage(body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	var m struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(body), &m) == nil {
		if m.Error != "" {
			return m.Error
		}
		if m.Message != "" {
			return m.Message
		}
	}
	if strings.HasPrefix(body, "<") {
		return "the server answered with HTML, not JSON; check the server URL"
	}
	if len(body) > 160 {
		body = body[:160] + "…"
	}
	return body
}

// KindProbe is the outcome of ProbeKind.
type KindProbe int

const (
	KindUnknown KindProbe = iota // could not tell (network, rate limit)
	KindMissing                  // the server has no such device kind
	KindExists                   // the server accepted the kind name
)

// ProbeKind asks the server whether it knows a device kind without pairing.
// /register validates the kind before the pairing code, so a dummy code
// yields "unknown device kind" (400) for a missing kind and "invalid or
// expired pairing code" (403) for one that exists.
func (c *Client) ProbeKind(ctx context.Context, base string, id Identity) (KindProbe, error) {
	_, err := c.pair(ctx, base, "/api/v1/device/register", id, "000000")
	var he *HTTPError
	if !errors.As(err, &he) {
		if err != nil {
			return KindUnknown, err
		}
		return KindExists, nil
	}
	switch {
	case he.Status == http.StatusBadRequest && strings.Contains(strings.ToLower(he.Body), "unknown device kind"):
		return KindMissing, nil
	case he.Status == http.StatusTooManyRequests:
		return KindUnknown, err
	case he.Status >= 500:
		return KindUnknown, err
	}
	return KindExists, nil
}

// Discover announces the device. Until the admin registers it the result has
// Registered false; afterwards (or when the MAC is already known) it carries
// the token.
func (c *Client) Discover(ctx context.Context, base string, id Identity) (PairResult, error) {
	return c.pair(ctx, base, "/api/v1/device/discover", id, "")
}

// Register pairs with a 6-digit code minted in Settings -> Devices.
func (c *Client) Register(ctx context.Context, base string, id Identity, code string) (PairResult, error) {
	code = strings.TrimSpace(code)
	if len(code) != 6 {
		return PairResult{}, errors.New("a pairing code has six digits")
	}
	return c.pair(ctx, base, "/api/v1/device/register", id, code)
}

func (c *Client) pair(ctx context.Context, base, path string, id Identity, code string) (PairResult, error) {
	if id.DeviceID == "" || id.MAC == "" {
		return PairResult{}, errors.New("device id and MAC address are required to pair")
	}
	body, _ := json.Marshal(id)
	req, err := c.newRequest(ctx, http.MethodPost, base, path, bytes.NewReader(body))
	if err != nil {
		return PairResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if code != "" {
		req.Header.Set("X-Pairing-Code", code)
	}
	var out PairResult
	resp, raw, err := c.do(req, 1<<20)
	if err != nil {
		return out, err
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return out, &HTTPError{Status: resp.StatusCode, Body: string(raw), RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"), time.Now())}
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, fmt.Errorf("decode pairing response: %w", err)
	}
	if out.Status == 0 {
		out.Status = resp.StatusCode
	}
	if out.DeviceToken != "" {
		out.Registered = true
	}
	if v := resp.Header.Get("X-Tesserae-Device-Id"); v != "" {
		out.DeviceID = v
		out.DeviceIDChanged = strings.EqualFold(resp.Header.Get("X-Tesserae-Device-Id-Changed"), "true")
	}
	if out.DeviceID == "" {
		out.DeviceID = id.DeviceID
	}
	return out, nil
}

// Frame polls for the current frame. etag is the last render_id painted (or
// empty to force a 200); query carries optional button / touch parameters.
func (c *Client) Frame(ctx context.Context, s Session, etag string, query url.Values) (FrameResult, error) {
	path := "/api/v1/device/" + url.PathEscape(s.DeviceID) + "/frame"
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	req, err := c.newRequest(ctx, http.MethodGet, s.Base, path, nil)
	if err != nil {
		return FrameResult{}, err
	}
	c.authorize(req, s)
	if etag != "" {
		req.Header.Set("If-None-Match", quoteETag(etag))
	}
	resp, raw, err := c.do(req, 1<<20)
	if err != nil {
		return FrameResult{}, err
	}
	out := FrameResult{Status: resp.StatusCode, ETag: strings.Trim(resp.Header.Get("ETag"), `"`), ContentLocation: resp.Header.Get("Content-Location")}
	switch resp.StatusCode {
	case http.StatusOK:
		if err := json.Unmarshal(raw, &out.Envelope); err != nil {
			return out, fmt.Errorf("decode frame envelope: %w", err)
		}
		if out.Envelope.URL == "" {
			return out, errors.New("frame envelope has no url")
		}
		out.Envelope.URL = c.absolute(s.Base, out.Envelope.URL)
		if out.ETag == "" {
			out.ETag = out.Envelope.RenderID
		}
		return out, nil
	case http.StatusNotModified, http.StatusNoContent:
		if out.ContentLocation != "" {
			out.ContentLocation = c.absolute(s.Base, out.ContentLocation)
		}
		return out, nil
	}
	return out, &HTTPError{Status: resp.StatusCode, Body: string(raw), RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"), time.Now())}
}

// Status posts a heartbeat and returns the server's schedule and config.
func (c *Client) Status(ctx context.Context, s Session, body any) (StatusResponse, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return StatusResponse{}, err
	}
	req, err := c.newRequest(ctx, http.MethodPost, s.Base, "/api/v1/device/"+url.PathEscape(s.DeviceID)+"/status", bytes.NewReader(payload))
	if err != nil {
		return StatusResponse{}, err
	}
	c.authorize(req, s)
	req.Header.Set("Content-Type", "application/json")
	// The status reply can be large (overlay documents ride on it).
	resp, raw, err := c.do(req, 4<<20)
	if err != nil {
		return StatusResponse{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return StatusResponse{}, &HTTPError{Status: resp.StatusCode, Body: string(raw), RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"), time.Now())}
	}
	var out StatusResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, fmt.Errorf("decode status response: %w", err)
	}
	return out, nil
}

// Log forwards one line to Settings -> Events. Failures are returned but
// callers should treat them as advisory.
func (c *Client) Log(ctx context.Context, s Session, level, msg string) error {
	if s.Token == "" {
		return errors.New("not paired")
	}
	payload, _ := json.Marshal(map[string]string{"level": level, "msg": msg})
	req, err := c.newRequest(ctx, http.MethodPost, s.Base, "/api/v1/device/"+url.PathEscape(s.DeviceID)+"/log", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	c.authorize(req, s)
	req.Header.Set("Content-Type", "application/json")
	resp, raw, err := c.do(req, 64<<10)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return &HTTPError{Status: resp.StatusCode, Body: string(raw)}
	}
	return nil
}

// Download fetches a frame artefact. Frame URLs are unauthenticated on the
// LAN (or carry a signature); the device token is never sent to them.
func (c *Client) Download(ctx context.Context, rawURL string, maxBytes int64) ([]byte, http.Header, error) {
	if err := config.ValidateRemoteURL(rawURL, true); err != nil {
		return nil, nil, fmt.Errorf("frame URL: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	client := *c.HTTP
	client.Timeout = 2 * time.Minute
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		return config.ValidateRemoteURL(req.URL.String(), true)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, nil, &HTTPError{Status: resp.StatusCode, Body: string(b)}
	}
	payload, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(payload)) > maxBytes {
		return nil, nil, fmt.Errorf("frame larger than %d bytes", maxBytes)
	}
	if len(payload) == 0 {
		return nil, nil, errors.New("frame download was empty")
	}
	return payload, resp.Header, nil
}

func (c *Client) newRequest(ctx context.Context, method, base, path string, body io.Reader) (*http.Request, error) {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		return nil, errors.New("server URL is not set")
	}
	if err := config.ValidateRemoteURL(base, false); err != nil {
		return nil, fmt.Errorf("server URL: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	req.Header.Set("Accept", "application/json")
	return req, nil
}

func (c *Client) authorize(req *http.Request, s Session) {
	if s.Token != "" {
		req.Header.Set("Authorization", "Bearer "+s.Token)
	}
}

func (c *Client) do(req *http.Request, limit int64) (*http.Response, []byte, error) {
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return resp, nil, err
	}
	return resp, raw, nil
}

// absolute resolves a server-relative frame URL against the base origin.
func (c *Client) absolute(base, ref string) string {
	if strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://") {
		return ref
	}
	b, err := url.Parse(strings.TrimRight(base, "/"))
	if err != nil {
		return ref
	}
	r, err := url.Parse(ref)
	if err != nil {
		return ref
	}
	return b.ResolveReference(r).String()
}

func quoteETag(etag string) string {
	etag = strings.TrimSpace(etag)
	if strings.HasPrefix(etag, `"`) {
		return etag
	}
	return `"` + etag + `"`
}

func sameOriginRedirect(req *http.Request, via []*http.Request) error {
	if len(via) == 0 {
		return nil
	}
	if len(via) >= 10 {
		return errors.New("too many redirects")
	}
	initial := via[0].URL
	if !strings.EqualFold(initial.Scheme, req.URL.Scheme) || !strings.EqualFold(initial.Host, req.URL.Host) {
		return errors.New("cross-origin redirect refused")
	}
	return nil
}

func parseRetryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil {
		if seconds < 0 {
			return 0
		}
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil && at.After(now) {
		return at.Sub(now)
	}
	return 0
}

// Health checks that base is a Tesserae server by hitting /healthz.
func (c *Client) Health(ctx context.Context, base string) error {
	req, err := c.newRequest(ctx, http.MethodGet, base, "/healthz", nil)
	if err != nil {
		return err
	}
	resp, raw, err := c.do(req, 4<<10)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return &HTTPError{Status: resp.StatusCode, Body: string(raw)}
	}
	if !strings.Contains(strings.ToLower(string(raw)), "ok") {
		return errors.New("the address answered, but not like a Tesserae server")
	}
	return nil
}
