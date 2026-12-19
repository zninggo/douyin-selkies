package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/zninggo/douyin-selkies/internal/dy"
)

// readiness checks shared with MyDouyin's app/web.go (Apache-2.0, see NOTICE).
const signPageCheckJS = `
if (!location.hostname.endsWith("douyin.com") || document.readyState !== "complete") return "wait";
if (!window.__mdSignPage) return typeof window.bdms === "object" ? "ready" : "wait";
if (typeof window.bdms !== "object" || window.__mdSignReady !== true) return "wait";
if (typeof window.ucSecureConsumerSDK !== "object" || typeof window.DTraitSDK === "undefined") return "fallback";
const st = window.ucSecureConsumerSDK.getStatus && window.ucSecureConsumerSDK.getStatus();
if (!st) return "fallback";
if (st.state === "ready") return "ready";
if (st.state === "starting") return "wait";
return "fallback";
`

const fullPageCheckJS = `
if (location.origin !== "https://www.douyin.com" || document.readyState !== "complete") return "wait";
if (window.__mdSignPage) return "wait";
return typeof window.bdms === "object" ? "ready" : "wait";
`

// Web implements dy.Web over a Chrome page driven by CDP: the page is the
// real Douyin page (login, captcha and writes all happen there), which is
// what the writes need — official scripts sign and bind the session.
type Web struct {
	Base string // DevTools HTTP endpoint, e.g. http://127.0.0.1:9222

	opMu          sync.Mutex // serializes Eval/Load so navigation cannot race mid-flight fetch
	mu            sync.Mutex
	cdp           *cdp
	at            string // URL path currently loaded
	ready         bool
	pointerWarmed bool
	lastUse       time.Time
}

// NewWeb makes a Web for the DevTools endpoint at base.
func NewWeb(base string) *Web {
	return &Web{Base: base}
}

func (w *Web) connect(ctx context.Context) (*cdp, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cdp != nil {
		select {
		case <-w.cdp.closed:
			w.cdp = nil
			w.ready = false
			w.pointerWarmed = false
		default:
			return w.cdp, nil
		}
	}
	if err := waitReady(ctx, w.Base); err != nil {
		return nil, err
	}
	wsURL, err := existingOrNewTab(ctx, w.Base)
	if err != nil {
		return nil, err
	}
	c, err := dial(ctx, wsURL)
	if err != nil {
		return nil, err
	}
	// Do not enable Page/Runtime/Network event domains unless we need event
	// streams: Runtime.enable in particular leaves side effects anti-bot
	// scripts probe for, while Runtime.evaluate, Page.navigate, and
	// Network.getAllCookies all work without enabling those domains.
	w.cdp = c
	return c, nil
}

func existingOrNewTab(ctx context.Context, base string) (string, error) {
	tabs, err := listTabs(ctx, base)
	if err == nil {
		// Pass 1: prefer an existing www.douyin.com tab over blank tabs.
		for _, t := range tabs {
			if t.Type != "" && t.Type != "page" {
				continue
			}
			if t.WebSocketDebuggerURL != "" && strings.HasPrefix(t.URL, "https://www.douyin.com") {
				return t.WebSocketDebuggerURL, nil
			}
		}
		// Pass 2: any douyin.com or parked blank tab.
		for _, t := range tabs {
			if t.Type != "" && t.Type != "page" {
				continue
			}
			if t.WebSocketDebuggerURL != "" && (strings.Contains(t.URL, "douyin.com") || t.URL == "" || strings.HasPrefix(t.URL, "about:blank") || strings.HasPrefix(t.URL, "chrome://newtab")) {
				return t.WebSocketDebuggerURL, nil
			}
		}
		for _, t := range tabs {
			if t.Type != "" && t.Type != "page" {
				continue
			}
			if t.WebSocketDebuggerURL != "" {
				return t.WebSocketDebuggerURL, nil
			}
		}
	}
	return newTab(ctx, base, "about:blank")
}

// Eval implements dy.Web: runs js once the page's scripts are up and returns
// the JSON of what it returned. If the tab is parked on about:blank or another
// origin (e.g. live.douyin.com), it navigates to https://www.douyin.com/ first.
func (w *Web) Eval(ctx context.Context, js string) ([]byte, error) {
	w.opMu.Lock()
	defer w.opMu.Unlock()
	c, err := w.connect(ctx)
	if err != nil {
		return nil, err
	}
	raw, err := c.evaluate(ctx, `return location.origin`)
	if err != nil {
		return nil, err
	}
	origin := strings.Trim(string(raw), `"`)
	if origin != "https://www.douyin.com" {
		if err := w.loadLocked(ctx, c, "https://www.douyin.com/"); err != nil {
			return nil, err
		}
	}
	if err := w.ensureReady(ctx, c); err != nil {
		return nil, err
	}
	return c.evaluate(ctx, js)
}

func (w *Web) ensureReady(ctx context.Context, c *cdp) error {
	// Always verify live origin + bdms once so manual navigation in noVNC never
	// leaves a stale ready flag.
	if raw, err := c.evaluate(ctx, fullPageCheckJS); err == nil && strings.Trim(string(raw), `"`) == "ready" {
		w.warmPointer(ctx, c)
		w.mu.Lock()
		w.ready = true
		w.mu.Unlock()
		return nil
	}
	w.mu.Lock()
	w.ready = false
	w.mu.Unlock()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return err
		}
		raw, err := c.evaluate(ctx, fullPageCheckJS)
		if err == nil {
			state := strings.Trim(string(raw), `"`)
			if state == "ready" {
				w.warmPointer(ctx, c)
				w.mu.Lock()
				w.ready = true
				w.mu.Unlock()
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
	return errors.New("抖音页面未就绪（bdms 未出现）")
}

// Load implements dy.Web: navigates the page (if elsewhere) and waits for it.
func (w *Web) Load(ctx context.Context, target string, layout bool) error {
	w.opMu.Lock()
	defer w.opMu.Unlock()
	c, err := w.connect(ctx)
	if err != nil {
		return err
	}
	return w.loadLocked(ctx, c, target)
}

// ResetPage forces a fresh navigation to https://www.douyin.com/ so any
// temporary prototype hooks (such as shareJS) are completely discarded.
func (w *Web) ResetPage(ctx context.Context) error {
	w.opMu.Lock()
	defer w.opMu.Unlock()
	c, err := w.connect(ctx)
	if err != nil {
		return err
	}
	var nav struct {
		ErrorText string `json:"errorText"`
	}
	if err := c.call(ctx, "Page.navigate", map[string]any{"url": "https://www.douyin.com/"}, &nav); err != nil {
		return err
	}
	if nav.ErrorText != "" {
		return fmt.Errorf("reset navigate: %s", nav.ErrorText)
	}
	w.mu.Lock()
	w.ready = false
	w.pointerWarmed = false
	w.at = "https://www.douyin.com/"
	w.mu.Unlock()
	return w.ensureReady(ctx, c)
}

func (w *Web) loadLocked(ctx context.Context, c *cdp, target string) error {
	cur := ""
	raw, err := c.evaluate(ctx, `return location.href`)
	if err == nil {
		cur = strings.Trim(string(raw), `"`)
	}
	same := false
	if target != "" && cur != "" {
		cu, e1 := url.Parse(cur)
		tu, e2 := url.Parse(target)
		same = e1 == nil && e2 == nil && cu.Host == tu.Host && cu.Path == tu.Path
	}
	if target == "" || same {
		return w.ensureReady(ctx, c)
	}
	var nav struct {
		ErrorText string `json:"errorText"`
	}
	if err := c.call(ctx, "Page.navigate", map[string]any{"url": target}, &nav); err != nil {
		return err
	}
	if nav.ErrorText != "" {
		return fmt.Errorf("navigate: %s", nav.ErrorText)
	}
	w.mu.Lock()
	w.ready = false
	w.pointerWarmed = false
	w.at = target
	w.mu.Unlock()
	return w.ensureReady(ctx, c)
}

// warmPointer sends real browser-level mouseMoved events via CDP Input domain
// (producing isTrusted===true events without polluting window.__md* globals),
// clamped to the live viewport and respecting ctx cancellation.
func (w *Web) warmPointer(ctx context.Context, c *cdp) {
	w.mu.Lock()
	if w.pointerWarmed {
		w.mu.Unlock()
		return
	}
	w.pointerWarmed = true
	w.mu.Unlock()

	vw, vh := 1280, 720
	if raw, err := c.evaluate(ctx, `return { w: innerWidth || 1280, h: innerHeight || 720 }`); err == nil {
		var sz struct {
			W int `json:"w"`
			H int `json:"h"`
		}
		if json.Unmarshal(raw, &sz) == nil && sz.W > 100 && sz.H > 100 {
			vw, vh = sz.W, sz.H
		}
	}
	x := float64(vw/5 + rand.IntN(max(1, vw*3/5)))
	y := float64(vh/5 + rand.IntN(max(1, vh*3/5)))
	steps := 3 + rand.IntN(4)
	for i := 0; i < steps; i++ {
		if ctx.Err() != nil {
			return
		}
		dx := float64(rand.IntN(81) - 40)
		dy := float64(rand.IntN(61) - 30)
		x = min(max(x+dx, 20), float64(vw-20))
		y = min(max(y+dy, 20), float64(vh-20))
		_ = c.call(ctx, "Input.dispatchMouseEvent", map[string]any{
			"type": "mouseMoved",
			"x":    x,
			"y":    y,
		}, nil)
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Duration(70+rand.IntN(160)) * time.Millisecond):
		}
	}
}

// Cookies implements dy.Web: the page's douyin.com cookies.
func (w *Web) Cookies() ([]dy.Cookie, error) {
	w.opMu.Lock()
	defer w.opMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := w.connect(ctx)
	if err != nil {
		return nil, err
	}
	var out struct {
		Cookies []struct {
			Name     string  `json:"name"`
			Value    string  `json:"value"`
			Domain   string  `json:"domain"`
			Path     string  `json:"path"`
			Expires  float64 `json:"expires"`
			Secure   bool    `json:"secure"`
			HTTPOnly bool    `json:"httpOnly"`
		} `json:"cookies"`
	}
	if err := c.call(ctx, "Network.getAllCookies", nil, &out); err != nil {
		return nil, err
	}
	var cs []dy.Cookie
	for _, k := range out.Cookies {
		host := strings.TrimPrefix(k.Domain, ".")
		if host != "douyin.com" && !strings.HasSuffix(host, ".douyin.com") {
			continue
		}
		exp := int64(k.Expires)
		if exp < 0 {
			exp = 0
		}
		cs = append(cs, dy.Cookie{Name: k.Name, Value: k.Value, Domain: k.Domain, Path: k.Path,
			Expires: exp, Secure: k.Secure, HTTPOnly: k.HTTPOnly})
	}
	return cs, nil
}

// Identity reads the page's real browser identity, so Go-side requests,
// headers, and a_bogus can match the page that signs writes. It works on
// about:blank too, so startup can capture hardware/GPU traits without loading
// douyin.com until actually needed.
func (w *Web) Identity(ctx context.Context) (dy.DeviceIdentity, error) {
	w.opMu.Lock()
	defer w.opMu.Unlock()
	c, err := w.connect(ctx)
	if err != nil {
		return dy.DeviceIdentity{}, err
	}
	raw, err := c.evaluate(ctx, `
let chUa = "", chUaFullVersion = "", chUaMobile = "", chUaPlatform = "", chUaPlatformVersion = "", chUaArch = "", chUaBitness = "";
try {
  const uad = navigator.userAgentData;
  if (uad) {
    if (Array.isArray(uad.brands) && uad.brands.length) {
      chUa = uad.brands.map(b => '"' + b.brand + '";v="' + b.version + '"').join(", ");
    }
    chUaMobile = uad.mobile ? "?1" : "?0";
    if (uad.platform) chUaPlatform = '"' + uad.platform + '"';
    if (typeof uad.getHighEntropyValues === "function") {
      const hv = await uad.getHighEntropyValues(["uaFullVersion", "platformVersion", "architecture", "bitness"]);
      chUaFullVersion = hv.uaFullVersion || "";
      chUaPlatformVersion = hv.platformVersion || "";
      chUaArch = hv.architecture || "";
      chUaBitness = hv.bitness || "";
    }
  }
} catch (_) {}

let webglVendor = "", webglRenderer = "", webglUnmaskedVendor = "", webglUnmaskedRenderer = "";
try {
  const canvas = document.createElement("canvas");
  const gl = canvas.getContext("webgl") || canvas.getContext("experimental-webgl");
  if (gl) {
    webglVendor = String(gl.getParameter(gl.VENDOR) || "");
    webglRenderer = String(gl.getParameter(gl.RENDERER) || "");
    const dbg = gl.getExtension("WEBGL_debug_renderer_info");
    if (dbg) {
      webglUnmaskedVendor = String(gl.getParameter(dbg.UNMASKED_VENDOR_WEBGL) || "");
      webglUnmaskedRenderer = String(gl.getParameter(dbg.UNMASKED_RENDERER_WEBGL) || "");
    }
    const lose = gl.getExtension("WEBGL_lose_context");
    if (lose) lose.loseContext();
  }
} catch (_) {}

let timezone = "";
try {
  timezone = Intl.DateTimeFormat().resolvedOptions().timeZone || "";
} catch (_) {}

return {
  ua: navigator.userAgent,
  platform: navigator.platform,
  language: navigator.language,
  languages: Array.isArray(navigator.languages) ? navigator.languages.slice() : [],
  timezone,
  timezoneOffset: new Date().getTimezoneOffset(),
  screenWidth: screen.width, screenHeight: screen.height,
  innerWidth: innerWidth, innerHeight: innerHeight,
  outerWidth: outerWidth, outerHeight: outerHeight,
  availWidth: screen.availWidth, availHeight: screen.availHeight,
  devicePixelRatio: Number(window.devicePixelRatio || 0),
  colorDepth: Number(screen.colorDepth || 0),
  pixelDepth: Number(screen.pixelDepth || 0),
  cpuCores: navigator.hardwareConcurrency || 0,
  deviceMemory: navigator.deviceMemory || 0,
  maxTouchPoints: Number(navigator.maxTouchPoints || 0),
  vendor: String(navigator.vendor || ""),
  productSub: String(navigator.productSub || ""),
  pdfViewerEnabled: typeof navigator.pdfViewerEnabled === "boolean" ? navigator.pdfViewerEnabled : null,
  doNotTrack: navigator.doNotTrack == null ? "" : String(navigator.doNotTrack),
  webdriver: Boolean(navigator.webdriver),
  chUa, chUaFullVersion, chUaMobile, chUaPlatform, chUaPlatformVersion, chUaArch, chUaBitness,
  webglVendor, webglRenderer, webglUnmaskedVendor, webglUnmaskedRenderer
};`)
	if err != nil {
		return dy.DeviceIdentity{}, err
	}
	var v struct {
		UA                    string   `json:"ua"`
		Platform              string   `json:"platform"`
		Language              string   `json:"language"`
		Languages             []string `json:"languages"`
		TimeZone              string   `json:"timezone"`
		TimezoneOffset        int      `json:"timezoneOffset"`
		ScreenWidth           int      `json:"screenWidth"`
		ScreenHeight          int      `json:"screenHeight"`
		InnerWidth            int      `json:"innerWidth"`
		InnerHeight           int      `json:"innerHeight"`
		OuterWidth            int      `json:"outerWidth"`
		OuterHeight           int      `json:"outerHeight"`
		AvailWidth            int      `json:"availWidth"`
		AvailHeight           int      `json:"availHeight"`
		DevicePixelRatio      float64  `json:"devicePixelRatio"`
		ColorDepth            int      `json:"colorDepth"`
		PixelDepth            int      `json:"pixelDepth"`
		CPUCores              int      `json:"cpuCores"`
		DeviceMemory          float64  `json:"deviceMemory"`
		MaxTouchPoints        int      `json:"maxTouchPoints"`
		Vendor                string   `json:"vendor"`
		ProductSub            string   `json:"productSub"`
		PDFViewerEnabled      *bool    `json:"pdfViewerEnabled"`
		DoNotTrack            string   `json:"doNotTrack"`
		Webdriver             bool     `json:"webdriver"`
		ChUa                  string   `json:"chUa"`
		ChUaFullVersion       string   `json:"chUaFullVersion"`
		ChUaMobile            string   `json:"chUaMobile"`
		ChUaPlatform          string   `json:"chUaPlatform"`
		ChUaPlatformVersion   string   `json:"chUaPlatformVersion"`
		ChUaArch              string   `json:"chUaArch"`
		ChUaBitness           string   `json:"chUaBitness"`
		WebGLVendor           string   `json:"webglVendor"`
		WebGLRenderer         string   `json:"webglRenderer"`
		WebGLUnmaskedVendor   string   `json:"webglUnmaskedVendor"`
		WebGLUnmaskedRenderer string   `json:"webglUnmaskedRenderer"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return dy.DeviceIdentity{}, err
	}
	mem := int(v.DeviceMemory)
	if v.DeviceMemory > 0 && mem < 1 {
		mem = 1
	}
	return dy.DeviceIdentity{
		UA:                    v.UA,
		Platform:              v.Platform,
		Language:              v.Language,
		Languages:             v.Languages,
		TimeZone:              v.TimeZone,
		TimezoneOffset:        v.TimezoneOffset,
		ScreenWidth:           v.ScreenWidth,
		ScreenHeight:          v.ScreenHeight,
		InnerWidth:            v.InnerWidth,
		InnerHeight:           v.InnerHeight,
		OuterWidth:            v.OuterWidth,
		OuterHeight:           v.OuterHeight,
		AvailWidth:            v.AvailWidth,
		AvailHeight:           v.AvailHeight,
		DevicePixelRatio:      v.DevicePixelRatio,
		ColorDepth:            v.ColorDepth,
		PixelDepth:            v.PixelDepth,
		CPUCores:              v.CPUCores,
		DeviceMemory:          mem,
		MaxTouchPoints:        v.MaxTouchPoints,
		Vendor:                v.Vendor,
		ProductSub:            v.ProductSub,
		PDFViewerEnabled:      v.PDFViewerEnabled,
		DoNotTrack:            v.DoNotTrack,
		Webdriver:             v.Webdriver,
		ChUa:                  v.ChUa,
		ChUaFullVersion:       v.ChUaFullVersion,
		ChUaMobile:            v.ChUaMobile,
		ChUaPlatform:          v.ChUaPlatform,
		ChUaPlatformVersion:   v.ChUaPlatformVersion,
		ChUaArch:              v.ChUaArch,
		ChUaBitness:           v.ChUaBitness,
		WebGLVendor:           v.WebGLVendor,
		WebGLRenderer:         v.WebGLRenderer,
		WebGLUnmaskedVendor:   v.WebGLUnmaskedVendor,
		WebGLUnmaskedRenderer: v.WebGLUnmaskedRenderer,
		Source:                "page",
		CollectedAt:           time.Now().UTC().Format(time.RFC3339),
	}, nil
}

// Close drops the CDP connection without closing the page.
func (w *Web) Close() {
	w.mu.Lock()
	c := w.cdp
	w.cdp = nil
	w.ready = false
	w.pointerWarmed = false
	w.mu.Unlock()
	if c != nil {
		c.close()
	}
}
