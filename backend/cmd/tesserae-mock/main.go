// Command tesserae-mock is a tiny stand-in for a Tesserae server, enough for
// the AppLoad integration harness and for exercising the app without a real
// install. It serves discovery, pairing, status, frame polls and renders.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type mock struct {
	mu            sync.Mutex
	token         string
	code          string
	registerAfter int
	discovers     int
	registered    bool
	deviceID      string
	format        string
	w, h          int
	nextPoll      int
	sequence      atomic.Int64
	statusBodies  []map[string]any
}

func main() {
	listen := flag.String("listen", "127.0.0.1:9988", "listen address")
	token := flag.String("token", "mock-token", "device token handed out on registration")
	code := flag.String("code", "482917", "pairing code accepted by /register")
	registerAfter := flag.Int("register-after", 1, "discover calls to answer unregistered before claiming (0 = immediately)")
	format := flag.String("format", "png", "frame format: png or gray4")
	size := flag.String("panel", "1404x1872", "panel size WxH")
	nextPoll := flag.Int("next-poll", 60, "next_poll_s returned by /status")
	flag.Parse()
	m := &mock{token: *token, code: *code, registerAfter: *registerAfter, format: *format, nextPoll: *nextPoll}
	if _, err := fmt.Sscanf(*size, "%dx%d", &m.w, &m.h); err != nil || m.w <= 0 || m.h <= 0 {
		log.Fatalf("bad panel size %q", *size)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok\n")) })
	mux.HandleFunc("/api/v1/device/discover", m.discover)
	mux.HandleFunc("/api/v1/device/register", m.register)
	mux.HandleFunc("/api/v1/device/", m.device)
	mux.HandleFunc("/renders/", m.render)
	log.Printf("Tesserae mock listening at http://%s", *listen)
	server := &http.Server{Addr: *listen, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	if err := server.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}

func (m *mock) identity(r *http.Request) (map[string]any, bool) {
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		return nil, false
	}
	id, _ := body["device_id"].(string)
	mac, _ := body["mac"].(string)
	return body, id != "" && mac != ""
}

func (m *mock) discover(w http.ResponseWriter, r *http.Request) {
	body, ok := m.identity(r)
	if !ok {
		jsonResponse(w, 400, map[string]any{"status": 400, "error": "device_id and mac are required"})
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.discovers++
	if !m.registered && m.discovers > m.registerAfter {
		m.registered = true
		m.deviceID, _ = body["device_id"].(string)
	}
	if !m.registered {
		jsonResponse(w, 200, map[string]any{"status": 200, "registered": false, "discovered": true, "retry_after_s": 1, "next_step": "click Register"})
		return
	}
	w.Header().Set("X-Tesserae-Device-Id", m.deviceID)
	w.Header().Set("X-Tesserae-Device-Id-Changed", "false")
	jsonResponse(w, 200, map[string]any{"status": 200, "registered": true, "device_token": m.token, "device_id": m.deviceID, "device_id_changed": false, "config": m.config(), "server_time": time.Now().Unix()})
}

func (m *mock) register(w http.ResponseWriter, r *http.Request) {
	body, ok := m.identity(r)
	if !ok {
		jsonResponse(w, 400, map[string]any{"status": 400, "error": "device_id and mac are required"})
		return
	}
	kind, _ := body["kind"].(string)
	if !strings.HasPrefix(kind, "remarkable_") && kind != "esp32_client" {
		jsonResponse(w, 400, map[string]any{"status": 400, "error": fmt.Sprintf("unknown device kind %q", kind)})
		return
	}
	if r.Header.Get("X-Pairing-Code") != m.code {
		jsonResponse(w, 403, map[string]any{"status": 403, "error": "invalid or expired pairing code"})
		return
	}
	m.mu.Lock()
	m.registered = true
	m.deviceID, _ = body["device_id"].(string)
	m.mu.Unlock()
	jsonResponse(w, 201, map[string]any{"status": 201, "device_token": m.token, "device_id": m.deviceID, "server_time": time.Now().Unix(), "config": m.config(), "reused_existing": false})
}

func (m *mock) config() map[string]any {
	return map[string]any{"sleep_interval_s": m.nextPoll, "always_on": false, "awake_poll_s": 15, "button_wake_s": 0}
}

func (m *mock) device(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+m.token && r.Header.Get("X-Tesserae-Token") != m.token {
		jsonResponse(w, 401, map[string]any{"status": 401, "error": "missing or invalid token"})
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/device/"), "/")
	if len(parts) != 2 {
		http.NotFound(w, r)
		return
	}
	m.mu.Lock()
	registeredID := m.deviceID
	m.mu.Unlock()
	if parts[0] != registeredID {
		jsonResponse(w, 403, map[string]any{"status": 403, "error": "token belongs to another device"})
		return
	}
	switch parts[1] {
	case "status":
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		m.mu.Lock()
		m.statusBodies = append(m.statusBodies, body)
		m.mu.Unlock()
		now := time.Now()
		jsonResponse(w, 200, map[string]any{"status": 200, "config": m.config(), "next_poll_s": m.nextPoll, "server_time": now.Unix(), "local_time": now.Format(time.RFC3339), "tz": "Europe/London", "tz_offset_seconds": 0, "dst_active": false})
	case "frame":
		n := m.sequence.Load()
		if n == 0 {
			n = m.sequence.Add(1)
		}
		renderID := fmt.Sprintf("mock%012d", n)
		if strings.Trim(r.Header.Get("If-None-Match"), `"`) == renderID {
			w.Header().Set("ETag", `"`+renderID+`"`)
			w.Header().Set("Content-Location", fmt.Sprintf("http://%s/renders/%s.%s", r.Host, renderID, m.ext()))
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"`+renderID+`"`)
		renderer := "circuitpython_png__" + registeredID
		if m.format == "gray4" {
			renderer = "esp32_gray_bin__" + registeredID
		}
		jsonResponse(w, 200, map[string]any{"url": fmt.Sprintf("http://%s/renders/%s.%s", r.Host, renderID, m.ext()), "format": m.ext(), "panel_w": m.w, "panel_h": m.h, "native_w": m.w, "native_h": m.h, "render_id": renderID, "renderer_id": renderer})
	case "log":
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		log.Printf("device log: %v", body)
		jsonResponse(w, 200, map[string]any{"status": 200, "bytes": 0})
	default:
		http.NotFound(w, r)
	}
}

func (m *mock) ext() string {
	if m.format == "gray4" {
		return "bin"
	}
	return "png"
}

// render serves a synthetic frame: colour bars and a grey ramp with a black
// border, so orientation and greyscale handling are visible on the panel.
func (m *mock) render(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/renders/")
	var n int64
	if _, err := fmt.Sscanf(name, "mock%d.", &n); err != nil {
		http.NotFound(w, r)
		return
	}
	img := testImage(m.w, m.h, n)
	w.Header().Set("Cache-Control", "no-store")
	if strings.HasSuffix(name, ".bin") {
		w.Header().Set("Content-Type", "application/octet-stream")
		out := make([]byte, m.w*m.h/2)
		for y := 0; y < m.h; y++ {
			for x := 0; x < m.w; x += 2 {
				l := color.GrayModel.Convert(img.At(x, y)).(color.Gray).Y / 17
				rgt := color.GrayModel.Convert(img.At(x+1, y)).(color.Gray).Y / 17
				out[(y*m.w+x)/2] = l<<4 | rgt
			}
		}
		_, _ = w.Write(out)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	_ = png.Encode(w, img)
}

func testImage(wid, hei int, n int64) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, wid, hei))
	draw.Draw(img, img.Bounds(), &image.Uniform{color.NRGBA{245, 243, 235, 255}}, image.Point{}, draw.Src)
	colors := []color.NRGBA{{0, 0, 0, 255}, {177, 54, 44, 255}, {225, 148, 33, 255}, {31, 104, 76, 255}, {40, 83, 150, 255}, {108, 65, 143, 255}}
	bar := wid / len(colors)
	for i, c := range colors {
		draw.Draw(img, image.Rect(i*bar, 0, (i+1)*bar, hei/3), &image.Uniform{c}, image.Point{}, draw.Src)
	}
	for i := 0; i < 16; i++ {
		shade := uint8(i * 17)
		draw.Draw(img, image.Rect(i*wid/16, hei/3, (i+1)*wid/16, 2*hei/3), &image.Uniform{color.NRGBA{shade, shade, shade, 255}}, image.Point{}, draw.Src)
	}
	// A triangle pointing at the top-left corner tells the viewer which way is up.
	for y := 0; y < hei/6; y++ {
		draw.Draw(img, image.Rect(0, 2*hei/3+y, hei/6-y, 2*hei/3+y+1), &image.Uniform{color.Black}, image.Point{}, draw.Src)
	}
	border := max(8, wid/100)
	draw.Draw(img, image.Rect(0, 0, wid, border), &image.Uniform{color.Black}, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(0, hei-border, wid, hei), &image.Uniform{color.Black}, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(0, 0, border, hei), &image.Uniform{color.Black}, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(wid-border, 0, wid, hei), &image.Uniform{color.Black}, image.Point{}, draw.Src)
	_ = n
	return img
}

func jsonResponse(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func init() { log.SetOutput(os.Stderr); log.SetFlags(log.LstdFlags | log.LUTC) }
