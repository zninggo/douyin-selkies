package dy

import (
	"net/http"
	"strings"
	"testing"

	"github.com/zninggo/douyin-selkies/internal/sign"
)

func TestDeviceIdentityDefaults(t *testing.T) {
	deviceIdentity.Store(nil)
	if got := deviceUA(); !strings.Contains(got, "Windows NT 10.0") {
		t.Fatalf("default UA changed: %q", got)
	}
	q := baseQuery()
	for _, want := range []string{"screen_width=1920", "screen_height=1080", "browser_platform=Win32", "browser_version=130.0.0.0"} {
		if !strings.Contains(q, want) {
			t.Fatalf("default query missing %q: %s", want, q)
		}
	}
}

func TestSetDeviceIdentityDrivesQueryAndSigner(t *testing.T) {
	defer deviceIdentity.Store(nil)
	c := &Client{signer: sign.New("")}
	const ua = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36"
	c.SetDeviceIdentity(DeviceIdentity{UA: ua, Platform: "Linux x86_64", ScreenWidth: 1280, ScreenHeight: 800})
	if got := deviceUA(); got != ua {
		t.Fatalf("UA = %q", got)
	}
	q := baseQuery()
	for _, want := range []string{"screen_width=1280", "screen_height=800", "browser_platform=Linux x86_64", "browser_version=146.0.0.0", "os_name=Linux", "browser_language=zh-CN"} {
		if !strings.Contains(q, want) {
			t.Fatalf("query missing %q: %s", want, q)
		}
	}
	if c.signer == nil {
		t.Fatal("signer missing")
	}
	if c.signer.UserAgent != ua {
		t.Fatalf("signer UA = %q", c.signer.UserAgent)
	}
	if c.signer.BrowserInfo != "1280|800|1280|800|1280|800|1280|800|Linux x86_64" {
		t.Fatalf("signer BrowserInfo = %q", c.signer.BrowserInfo)
	}
}

func TestIdentityHeadersAndValidation(t *testing.T) {
	defer deviceIdentity.Store(nil)
	const ua = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36"
	c := &Client{signer: sign.New("")}
	c.SetDeviceIdentity(DeviceIdentity{
		UA:                    ua,
		Platform:              "Linux x86_64",
		Language:              "zh-CN",
		Languages:             []string{"zh-CN", "zh", "en"},
		TimeZone:              "Asia/Shanghai",
		ScreenWidth:           1920,
		ScreenHeight:          1080,
		InnerWidth:            1920,
		InnerHeight:           950,
		OuterWidth:            1920,
		OuterHeight:           1030,
		AvailWidth:            1920,
		AvailHeight:           1080,
		DevicePixelRatio:      1,
		ColorDepth:            24,
		CPUCores:              8,
		DeviceMemory:          8,
		ChUa:                  `"Chromium";v="146", "Not-A.Brand";v="24", "Google Chrome";v="146"`,
		ChUaMobile:            "?0",
		ChUaPlatform:          `"Linux"`,
		WebGLUnmaskedRenderer: "ANGLE (Google, Vulkan 1.3.0 (SwiftShader Device (Subzero) (0x0000C0DE)))",
		Source:                "page",
	})

	h := http.Header{}
	applyBrowserHeaders(h, http.MethodPost)
	if got := h.Get("User-Agent"); got != ua {
		t.Fatalf("User-Agent = %q", got)
	}
	if got := h.Get("Accept-Language"); got != "zh-CN,zh;q=0.9,en;q=0.8" {
		t.Fatalf("Accept-Language = %q", got)
	}
	if got := h.Get("Sec-Ch-Ua-Platform"); got != `"Linux"` {
		t.Fatalf("Sec-Ch-Ua-Platform = %q", got)
	}
	if got := h.Get("Sec-Ch-Ua"); !strings.Contains(got, `"Google Chrome";v="146"`) {
		t.Fatalf("Sec-Ch-Ua = %q", got)
	}
	if got := h.Get("Origin"); got != "https://www.douyin.com" {
		t.Fatalf("Origin = %q", got)
	}
	if got := h.Get("Sec-Fetch-Site"); got != "same-origin" {
		t.Fatalf("Sec-Fetch-Site = %q", got)
	}

	rep := c.IdentityReport()
	if !rep.Consistent {
		t.Fatalf("expected consistent report, got issues: %+v", rep.Issues)
	}
	if !rep.SoftwareRenderer {
		t.Fatalf("expected SoftwareRenderer=true for SwiftShader")
	}
	foundWebGL := false
	for _, it := range rep.Issues {
		if it.Field == "webgl_renderer" && it.Severity == "warn" {
			foundWebGL = true
		}
	}
	if !foundWebGL {
		t.Fatalf("expected webgl_renderer warn issue, got: %+v", rep.Issues)
	}
}

func TestIdentityValidationCatchesMismatch(t *testing.T) {
	id := completeDevice(DeviceIdentity{
		UA:             "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36",
		Platform:       "Win32",
		ChUaPlatform:   `"Windows"`,
		ChUa:           `"Google Chrome";v="130"`,
		Webdriver:      true,
		ScreenWidth:    1920,
		ScreenHeight:   1080,
		InnerWidth:     1920,
		InnerHeight:    900,
		OuterWidth:     1920,
		OuterHeight:    950,
		AvailWidth:     1920,
		AvailHeight:    1080,
		Source:         "page",
		TimeZone:       "Asia/Shanghai",
		WebGLRenderer:  "WebKit WebGL",
		BrowserVersion: "130.0.0.0",
	})
	issues := id.Validate()
	fields := map[string]string{}
	for _, it := range issues {
		fields[it.Field] = it.Severity
	}
	for _, want := range []string{"platform", "ch_ua_platform", "ch_ua", "browser_version", "webdriver"} {
		if fields[want] != "error" {
			t.Fatalf("expected error on %q, got %q (all: %+v)", want, fields[want], issues)
		}
	}
}
