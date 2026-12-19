package dy

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
)

// DeviceIdentity is the browser identity the Go client pretends to be. It must
// match the page that signs writes (same Chrome, same window, same platform),
// otherwise the same session presents two different machines to Douyin.
type DeviceIdentity struct {
	UA             string `json:"ua"`
	Platform       string `json:"platform"` // navigator.platform, e.g. "Linux x86_64"
	Language       string `json:"language"` // navigator.language, e.g. "zh-CN"
	ScreenWidth    int    `json:"screen_width"`
	ScreenHeight   int    `json:"screen_height"`
	InnerWidth     int    `json:"inner_width"`
	InnerHeight    int    `json:"inner_height"`
	OuterWidth     int    `json:"outer_width"`
	OuterHeight    int    `json:"outer_height"`
	AvailWidth     int    `json:"avail_width"`
	AvailHeight    int    `json:"avail_height"`
	CPUCores       int    `json:"cpu_cores"`
	DeviceMemory   int    `json:"device_memory"`
	BrowserName    string `json:"browser_name"`
	BrowserVersion string `json:"browser_version"`
	OSName         string `json:"os_name"`
	OSVersion      string `json:"os_version"`

	// Extended browser environment fields collected from the live page so Go
	// requests and diagnostics reflect the real Chrome session.
	Languages        []string `json:"languages,omitempty"`
	TimeZone         string   `json:"timezone,omitempty"`
	TimezoneOffset   int      `json:"timezone_offset,omitempty"`
	DevicePixelRatio float64  `json:"device_pixel_ratio,omitempty"`
	ColorDepth       int      `json:"color_depth,omitempty"`
	PixelDepth       int      `json:"pixel_depth,omitempty"`
	MaxTouchPoints   int      `json:"max_touch_points,omitempty"`
	Vendor           string   `json:"vendor,omitempty"`
	ProductSub       string   `json:"product_sub,omitempty"`
	PDFViewerEnabled *bool    `json:"pdf_viewer_enabled,omitempty"`
	DoNotTrack       string   `json:"do_not_track,omitempty"`
	Webdriver        bool     `json:"webdriver,omitempty"`

	// Client Hints (navigator.userAgentData) used to align Go HTTP headers.
	ChUa                string `json:"ch_ua,omitempty"`
	ChUaFullVersion     string `json:"ch_ua_full_version,omitempty"`
	ChUaMobile          string `json:"ch_ua_mobile,omitempty"`
	ChUaPlatform        string `json:"ch_ua_platform,omitempty"`
	ChUaPlatformVersion string `json:"ch_ua_platform_version,omitempty"`
	ChUaArch            string `json:"ch_ua_arch,omitempty"`
	ChUaBitness         string `json:"ch_ua_bitness,omitempty"`

	// WebGL renderer signals (read-only probe; never spoofed in JS).
	WebGLVendor           string `json:"webgl_vendor,omitempty"`
	WebGLRenderer         string `json:"webgl_renderer,omitempty"`
	WebGLUnmaskedVendor   string `json:"webgl_unmasked_vendor,omitempty"`
	WebGLUnmaskedRenderer string `json:"webgl_unmasked_renderer,omitempty"`

	// Provenance of this snapshot: "page" when measured from Chrome, empty or
	// "default" when falling back to defaultDevice.
	Source      string `json:"source,omitempty"`
	CollectedAt string `json:"collected_at,omitempty"`
}

// IdentityIssue reports a mismatch or risk signal inside a DeviceIdentity.
type IdentityIssue struct {
	Severity string `json:"severity"` // "error" or "warn"
	Field    string `json:"field"`
	Message  string `json:"message"`
}

// IdentityReport summarizes the active browser identity and its health checks.
type IdentityReport struct {
	Identity         DeviceIdentity  `json:"identity"`
	Issues           []IdentityIssue `json:"issues"`
	SoftwareRenderer bool            `json:"software_renderer"`
	Consistent       bool            `json:"consistent"`
}

// defaultDevice keeps the Windows Chrome identity MyDouyin used, for callers
// that never set a browser identity (tests, CLI use).
var defaultDevice = DeviceIdentity{
	UA:             "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36",
	Platform:       "Win32",
	Language:       "zh-CN",
	ScreenWidth:    1920,
	ScreenHeight:   1080,
	InnerWidth:     1920,
	InnerHeight:    947,
	OuterWidth:     1920,
	OuterHeight:    1032,
	AvailWidth:     1920,
	AvailHeight:    1032,
	CPUCores:       8,
	DeviceMemory:   8,
	BrowserName:    "Chrome",
	BrowserVersion: "130.0.0.0",
	OSName:         "Windows",
	OSVersion:      "10",
	Source:         "default",
}

var deviceIdentity atomic.Pointer[DeviceIdentity]

// SetDeviceIdentity sets the identity Go-side requests and a_bogus use, and
// points the client's signer at it. The page's measured values must win.
func (c *Client) SetDeviceIdentity(d DeviceIdentity) {
	d = completeDevice(d)
	deviceIdentity.Store(&d)
	if c != nil && c.signer != nil {
		c.signer.SetIdentity(d.UA, d.browserInfo())
	}
}

// DeviceIdentity returns the active completed browser identity.
func (c *Client) DeviceIdentity() DeviceIdentity {
	return currentDevice()
}

// IdentityReport inspects the active identity for consistency and risk signals.
func (c *Client) IdentityReport() IdentityReport {
	d := currentDevice()
	issues := d.Validate()
	consistent := true
	for _, it := range issues {
		if it.Severity == "error" {
			consistent = false
			break
		}
	}
	return IdentityReport{
		Identity:         d,
		Issues:           issues,
		SoftwareRenderer: d.IsSoftwareRenderer(),
		Consistent:       consistent,
	}
}

func completeDevice(d DeviceIdentity) DeviceIdentity {
	if d.UA == "" {
		d.UA = defaultDevice.UA
	}
	if d.Platform == "" {
		d.Platform = defaultDevice.Platform
	}
	if d.Language == "" {
		d.Language = defaultDevice.Language
	}
	if len(d.Languages) == 0 && d.Language != "" {
		if i := strings.IndexByte(d.Language, '-'); i > 0 {
			d.Languages = []string{d.Language, d.Language[:i]}
		} else {
			d.Languages = []string{d.Language}
		}
	}
	if d.ScreenWidth <= 0 {
		d.ScreenWidth = defaultDevice.ScreenWidth
	}
	if d.ScreenHeight <= 0 {
		d.ScreenHeight = defaultDevice.ScreenHeight
	}
	if d.InnerWidth <= 0 {
		d.InnerWidth = d.ScreenWidth
	}
	if d.InnerHeight <= 0 {
		d.InnerHeight = d.ScreenHeight
	}
	if d.OuterWidth <= 0 {
		d.OuterWidth = d.InnerWidth
	}
	if d.OuterHeight <= 0 {
		d.OuterHeight = d.InnerHeight
	}
	if d.AvailWidth <= 0 {
		d.AvailWidth = d.ScreenWidth
	}
	if d.AvailHeight <= 0 {
		d.AvailHeight = d.ScreenHeight
	}
	if d.CPUCores <= 0 {
		d.CPUCores = defaultDevice.CPUCores
	}
	if d.DeviceMemory <= 0 {
		d.DeviceMemory = defaultDevice.DeviceMemory
	}
	if d.BrowserName == "" {
		d.BrowserName = "Chrome"
	}
	if d.BrowserVersion == "" {
		d.BrowserVersion = browserVersionFromUA(d.UA)
	}
	if d.OSName == "" {
		d.OSName = osNameFromUA(d.UA)
	}
	if d.OSVersion == "" {
		d.OSVersion = osVersionFromUA(d.UA)
	}
	if d.Source == "" {
		d.Source = "default"
	}
	return d
}

// AcceptLanguage builds a Chrome-style Accept-Language header from the identity.
func (d DeviceIdentity) AcceptLanguage() string {
	langs := d.Languages
	if len(langs) == 0 {
		if d.Language == "" {
			return "zh-CN,zh;q=0.9"
		}
		if i := strings.IndexByte(d.Language, '-'); i > 0 {
			return d.Language + "," + d.Language[:i] + ";q=0.9"
		}
		return d.Language
	}
	var b strings.Builder
	for i, l := range langs {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(l)
		if i > 0 {
			q := 10 - i
			if q < 1 {
				q = 1
			}
			fmt.Fprintf(&b, ";q=0.%d", q)
		}
	}
	if b.Len() == 0 {
		return "zh-CN,zh;q=0.9"
	}
	return b.String()
}

// SecChUa returns the measured Sec-Ch-Ua header value, or derives a matching
// Chrome brand list from BrowserVersion when the page did not supply userAgentData.
func (d DeviceIdentity) SecChUa() string {
	if d.ChUa != "" {
		return d.ChUa
	}
	major := majorVersion(d.BrowserVersion)
	if major == "" {
		major = majorVersion(browserVersionFromUA(d.UA))
	}
	if major == "" {
		return ""
	}
	return fmt.Sprintf(`"Not/A)Brand";v="8", "Chromium";v="%s", "Google Chrome";v="%s"`, major, major)
}

// SecChUaMobile returns "?0" for desktop sessions or the measured value.
func (d DeviceIdentity) SecChUaMobile() string {
	if d.ChUaMobile != "" {
		return d.ChUaMobile
	}
	if strings.Contains(d.UA, "Mobile") || strings.Contains(d.UA, "Android") {
		return "?1"
	}
	return "?0"
}

// SecChUaPlatform returns the quoted Client Hints platform header value.
func (d DeviceIdentity) SecChUaPlatform() string {
	if d.ChUaPlatform != "" {
		return quoteChPlatform(d.ChUaPlatform)
	}
	switch d.OSName {
	case "Windows":
		return `"Windows"`
	case "Macintosh":
		return `"macOS"`
	case "Linux":
		return `"Linux"`
	}
	return quoteChPlatform(osNameFromUA(d.UA))
}

func quoteChPlatform(p string) string {
	p = strings.TrimSpace(p)
	p = strings.Trim(p, `"`)
	if p == "" {
		return ""
	}
	switch strings.ToLower(p) {
	case "macintosh", "macos", "mac os x":
		p = "macOS"
	case "windows":
		p = "Windows"
	case "linux":
		p = "Linux"
	}
	return `"` + p + `"`
}

// IsSoftwareRenderer reports whether the measured WebGL renderer indicates a
// CPU/software rasterizer (common when a container lacks /dev/dri GPU access).
func (d DeviceIdentity) IsSoftwareRenderer() bool {
	r := strings.ToLower(d.WebGLUnmaskedRenderer + " " + d.WebGLRenderer)
	if strings.TrimSpace(r) == "" {
		return false
	}
	for _, needle := range []string{
		"swiftshader",
		"llvmpipe",
		"softpipe",
		"software rasterizer",
		"mesa offscreen",
		"subzero",
	} {
		if strings.Contains(r, needle) {
			return true
		}
	}
	return false
}

// Validate checks cross-field consistency and common anti-bot risk signals.
func (d DeviceIdentity) Validate() []IdentityIssue {
	var out []IdentityIssue
	add := func(sev, field, msg string) {
		out = append(out, IdentityIssue{Severity: sev, Field: field, Message: msg})
	}

	if d.Source != "page" {
		add("warn", "source", "尚未从真实 Chrome 页面采集身份，当前使用的是默认/回退档案")
	}

	uaOS := osNameFromUA(d.UA)
	uaVer := browserVersionFromUA(d.UA)

	// UA vs navigator.platform
	platLower := strings.ToLower(d.Platform)
	switch uaOS {
	case "Linux":
		if platLower != "" && !strings.Contains(platLower, "linux") && !strings.Contains(platLower, "x11") {
			add("error", "platform", fmt.Sprintf("UA 为 Linux 但 navigator.platform=%q", d.Platform))
		}
	case "Windows":
		if platLower != "" && !strings.Contains(platLower, "win") {
			add("error", "platform", fmt.Sprintf("UA 为 Windows 但 navigator.platform=%q", d.Platform))
		}
	case "Macintosh":
		if platLower != "" && !strings.Contains(platLower, "mac") {
			add("error", "platform", fmt.Sprintf("UA 为 Macintosh 但 navigator.platform=%q", d.Platform))
		}
	}

	// UA vs OSName / BrowserVersion
	if d.OSName != "" && d.OSName != uaOS {
		add("error", "os_name", fmt.Sprintf("UA 推导 OS=%q 与 os_name=%q 不一致", uaOS, d.OSName))
	}
	if d.BrowserVersion != "" && uaVer != "" && majorVersion(d.BrowserVersion) != majorVersion(uaVer) {
		add("error", "browser_version", fmt.Sprintf("UA Chrome 版本=%q 与 browser_version=%q 主版本不一致", uaVer, d.BrowserVersion))
	}

	// Client Hints vs UA/OS
	if d.ChUaPlatform != "" {
		cp := strings.ToLower(strings.Trim(d.ChUaPlatform, `"`))
		want := strings.ToLower(strings.Trim(quoteChPlatform(uaOS), `"`))
		if want != "" && cp != want {
			add("error", "ch_ua_platform", fmt.Sprintf("Sec-Ch-Ua-Platform=%q 与 UA OS=%q 不一致", d.ChUaPlatform, uaOS))
		}
	}
	if d.ChUa != "" && uaVer != "" {
		wantMajor := majorVersion(uaVer)
		if m := chChromeMajorRE.FindStringSubmatch(d.ChUa); len(m) == 2 && m[1] != wantMajor {
			add("error", "ch_ua", fmt.Sprintf("Sec-Ch-Ua Chrome 主版本=%s 与 UA 主版本=%s 不一致", m[1], wantMajor))
		}
	}

	// Window geometry sanity
	if d.ScreenWidth <= 0 || d.ScreenHeight <= 0 {
		add("error", "screen", "screen 宽高必须大于 0")
	} else {
		if d.AvailWidth > d.ScreenWidth || d.AvailHeight > d.ScreenHeight {
			add("warn", "avail", fmt.Sprintf("avail(%dx%d) 大于 screen(%dx%d)", d.AvailWidth, d.AvailHeight, d.ScreenWidth, d.ScreenHeight))
		}
		if d.InnerWidth > d.ScreenWidth || d.InnerHeight > d.ScreenHeight {
			add("warn", "inner", fmt.Sprintf("inner(%dx%d) 大于 screen(%dx%d)", d.InnerWidth, d.InnerHeight, d.ScreenWidth, d.ScreenHeight))
		}
		if d.OuterWidth > 0 && d.InnerWidth > 0 && d.OuterWidth < d.InnerWidth {
			add("warn", "outer", fmt.Sprintf("outerWidth(%d) 小于 innerWidth(%d)", d.OuterWidth, d.InnerWidth))
		}
		if d.OuterHeight > 0 && d.InnerHeight > 0 && d.OuterHeight < d.InnerHeight {
			add("warn", "outer", fmt.Sprintf("outerHeight(%d) 小于 innerHeight(%d)", d.OuterHeight, d.InnerHeight))
		}
	}

	// Language consistency
	if len(d.Languages) > 0 && d.Language != "" {
		if primaryLang(d.Languages[0]) != primaryLang(d.Language) {
			add("warn", "languages", fmt.Sprintf("navigator.languages[0]=%q 与 language=%q 主语言不一致", d.Languages[0], d.Language))
		}
	}

	// Hardware / display sanity
	if d.CPUCores <= 0 || d.CPUCores > 256 {
		add("warn", "cpu_cores", fmt.Sprintf("cpu_cores=%d 异常", d.CPUCores))
	}
	if d.DeviceMemory < 0 || d.DeviceMemory > 64 {
		add("warn", "device_memory", fmt.Sprintf("device_memory=%d 异常", d.DeviceMemory))
	}
	if d.DevicePixelRatio < 0 || d.DevicePixelRatio > 5 {
		add("warn", "device_pixel_ratio", fmt.Sprintf("device_pixel_ratio=%.2f 异常", d.DevicePixelRatio))
	}
	if d.ColorDepth != 0 && d.ColorDepth != 16 && d.ColorDepth != 24 && d.ColorDepth != 30 && d.ColorDepth != 32 {
		add("warn", "color_depth", fmt.Sprintf("color_depth=%d 非常见值", d.ColorDepth))
	}
	if d.Source == "page" && d.TimeZone == "" {
		add("warn", "timezone", "未能从页面读取 timezone")
	}

	// Automation / container software rendering signals
	if d.Webdriver {
		add("error", "webdriver", "检测到 navigator.webdriver=true（自动化特征暴露）")
	}
	if d.IsSoftwareRenderer() {
		renderer := d.WebGLUnmaskedRenderer
		if renderer == "" {
			renderer = d.WebGLRenderer
		}
		add("warn", "webgl_renderer", fmt.Sprintf("检测到软件渲染器 %q（容器可能缺少 /dev/dri GPU 透传）", renderer))
	} else if d.Source == "page" && d.WebGLUnmaskedRenderer == "" && d.WebGLRenderer == "" {
		add("warn", "webgl_renderer", "未能从页面读取 WebGL 渲染器信息")
	}

	return out
}

var (
	chromeVersionRE = regexp.MustCompile(`Chrome/([\d.]+)`)
	chChromeMajorRE = regexp.MustCompile(`"Google Chrome";v="(\d+)"`)
)

func majorVersion(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if i := strings.IndexByte(v, '.'); i > 0 {
		v = v[:i]
	}
	if _, err := strconv.Atoi(v); err != nil {
		return ""
	}
	return v
}

func primaryLang(l string) string {
	l = strings.ToLower(strings.TrimSpace(l))
	if i := strings.IndexByte(l, '-'); i > 0 {
		return l[:i]
	}
	return l
}

func browserVersionFromUA(ua string) string {
	if m := chromeVersionRE.FindStringSubmatch(ua); len(m) == 2 {
		return m[1]
	}
	return defaultDevice.BrowserVersion
}

func osNameFromUA(ua string) string {
	switch {
	case strings.Contains(ua, "Windows"):
		return "Windows"
	case strings.Contains(ua, "Macintosh"):
		return "Macintosh"
	case strings.Contains(ua, "Linux"):
		return "Linux"
	}
	return defaultDevice.OSName
}

func osVersionFromUA(ua string) string {
	switch {
	case strings.Contains(ua, "Windows NT 10.0"):
		return "10"
	case strings.Contains(ua, "Windows NT 6.1"):
		return "7"
	case strings.Contains(ua, "Linux"):
		return "Linux"
	case strings.Contains(ua, "Macintosh"):
		return "Mac OS X"
	}
	return defaultDevice.OSVersion
}

func currentDevice() DeviceIdentity {
	if d := deviceIdentity.Load(); d != nil {
		return *d
	}
	return defaultDevice
}

func deviceUA() string { return currentDevice().UA }

// browserInfo is the a_bogus payload field: inner|outer|avail|screen|platform.
func (d DeviceIdentity) browserInfo() string {
	return itoa(d.InnerWidth) + "|" + itoa(d.InnerHeight) + "|" +
		itoa(d.OuterWidth) + "|" + itoa(d.OuterHeight) + "|" +
		itoa(d.AvailWidth) + "|" + itoa(d.AvailHeight) + "|" +
		itoa(d.ScreenWidth) + "|" + itoa(d.ScreenHeight) + "|" + d.Platform
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// baseQuery is the web query shared by direct Go reads, built from the
// current device identity so reads and the page's writes look like one machine.
func baseQuery() string {
	d := currentDevice()
	return "device_platform=webapp&aid=6383&channel=channel_pc_web&pc_client_type=1&version_code=190500&version_name=19.5.0&cookie_enabled=true" +
		"&screen_width=" + itoa(d.ScreenWidth) + "&screen_height=" + itoa(d.ScreenHeight) +
		"&browser_language=" + url.QueryEscape(d.Language) +
		"&browser_platform=" + url.QueryEscape(d.Platform) +
		"&browser_name=" + url.QueryEscape(d.BrowserName) +
		"&browser_version=" + url.QueryEscape(d.BrowserVersion) +
		"&browser_online=true&engine_name=Blink&engine_version=" + url.QueryEscape(d.BrowserVersion) +
		"&os_name=" + url.QueryEscape(d.OSName) +
		"&os_version=" + url.QueryEscape(d.OSVersion) +
		"&cpu_core_num=" + itoa(d.CPUCores) +
		"&device_memory=" + itoa(d.DeviceMemory) +
		"&platform=PC"
}

// applyBrowserHeaders populates standard Chrome CORS/Client-Hints headers from
// the active DeviceIdentity so direct Go requests match the live browser page.
func applyBrowserHeaders(h http.Header, method string) {
	d := currentDevice()
	h.Set("User-Agent", d.UA)
	if h.Get("Accept") == "" {
		h.Set("Accept", "application/json, text/plain, */*")
	}
	if al := d.AcceptLanguage(); al != "" {
		h.Set("Accept-Language", al)
	}
	if ch := d.SecChUa(); ch != "" {
		h.Set("Sec-Ch-Ua", ch)
	}
	if mob := d.SecChUaMobile(); mob != "" {
		h.Set("Sec-Ch-Ua-Mobile", mob)
	}
	if plat := d.SecChUaPlatform(); plat != "" {
		h.Set("Sec-Ch-Ua-Platform", plat)
	}
	if h.Get("Sec-Fetch-Site") == "" {
		h.Set("Sec-Fetch-Site", "same-origin")
	}
	if h.Get("Sec-Fetch-Mode") == "" {
		h.Set("Sec-Fetch-Mode", "cors")
	}
	if h.Get("Sec-Fetch-Dest") == "" {
		h.Set("Sec-Fetch-Dest", "empty")
	}
	if method == http.MethodPost && h.Get("Origin") == "" {
		h.Set("Origin", "https://www.douyin.com")
	}
}
