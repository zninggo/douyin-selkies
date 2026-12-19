// Command douyin-selkies serves the Douyin API over a browser-backed session.
// The browser page (Chrome, driven by CDP) is the signing/verification host;
// all top-level actions go through a rate-limiting gate.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/zninggo/douyin-selkies/internal/adapter"
	"github.com/zninggo/douyin-selkies/internal/api"
	"github.com/zninggo/douyin-selkies/internal/browser"
	"github.com/zninggo/douyin-selkies/internal/gate"
)

func main() {
	var (
		dataDir         = flag.String("data", envOr("DS_DATA_DIR", "/tmp/douyin-selkies"), "data directory (cookies.json, device.json, guard.json)")
		listen          = flag.String("listen", envOr("DS_LISTEN", "127.0.0.1:8790"), "API listen address")
		cdpBase         = flag.String("cdp", envOr("DS_CDP_URL", "http://127.0.0.1:9222"), "Chrome DevTools HTTP endpoint")
		token           = flag.String("token", os.Getenv("DS_API_TOKEN"), "Bearer token for the API (empty = no auth)")
		wmin            = flag.Duration("write-min-interval", envDuration("DS_WRITE_MIN_INTERVAL", 3*time.Minute), "minimum gap between writes")
		wjitter         = flag.Duration("write-jitter", envDuration("DS_WRITE_JITTER", 10*time.Minute), "extra random gap added to writes")
		wperHour        = flag.Int("write-per-hour", envInt("DS_WRITE_PER_HOUR", 4), "writes per hour")
		wperDay         = flag.Int("write-per-day", envInt("DS_WRITE_PER_DAY", 30), "writes per day")
		rmin            = flag.Duration("read-min-interval", envDuration("DS_READ_MIN_INTERVAL", 1200*time.Millisecond), "minimum gap between reads")
		rjitter         = flag.Duration("read-jitter", envDuration("DS_READ_JITTER", 400*time.Millisecond), "extra random gap added to reads")
		rperMinute      = flag.Int("read-per-minute", envInt("DS_READ_PER_MINUTE", 40), "reads per minute")
		breaker         = flag.Duration("breaker-cooldown", envDuration("DS_BREAKER_COOLDOWN", 30*time.Minute), "how long a tripped write breaker stays open")
		readViaBrowser  = flag.Bool("read-via-browser", envBool("DS_READ_VIA_BROWSER", true), "route web/IM reads through Chrome page fetch to match browser TLS/HTTP2")
		allowHighRiskIM = flag.Bool("allow-high-risk-im", envBool("DS_ALLOW_HIGH_RISK_IM", false), "enable /v1/douyin/im/send and /v1/douyin/im/share (disabled by default for account safety)")
		allowNoAuth     = flag.Bool("allow-no-auth", envBool("DS_ALLOW_NO_AUTH", false), "allow starting without DS_API_TOKEN on a non-loopback listen address")
	)
	flag.Parse()

	web := browser.NewWeb(*cdpBase)
	ad, err := adapter.New(*dataDir, web)
	if err != nil {
		log.Fatalf("adapter: %v", err)
	}
	ad.SetPreferPageReads(*readViaBrowser)

	limits := gate.DefaultLimits()
	limits.WriteMinInterval = *wmin
	limits.WriteJitter = *wjitter
	limits.WritePerHour = *wperHour
	limits.WritePerDay = *wperDay
	limits.ReadMinInterval = *rmin
	limits.ReadJitter = *rjitter
	limits.ReadPerMinute = *rperMinute
	limits.BreakerCooldown = *breaker
	if limits.WriteMinInterval <= 0 || limits.WritePerHour <= 0 || limits.WritePerDay <= 0 {
		log.Printf("WARN: write rate limits are partially disabled (min=%s hour=%d day=%d); account risk is elevated",
			limits.WriteMinInterval, limits.WritePerHour, limits.WritePerDay)
	}
	if limits.ReadMinInterval <= 0 || limits.ReadPerMinute <= 0 {
		log.Printf("WARN: read rate limits are partially disabled (min=%s perMin=%d); empty-body throttling risk is elevated",
			limits.ReadMinInterval, limits.ReadPerMinute)
	}
	if limits.BreakerCooldown <= 0 {
		log.Printf("WARN: DS_BREAKER_COOLDOWN=%s disables risk circuit breaking", limits.BreakerCooldown)
	}
	g := gate.New(limits)
	if err := g.SetStateFile(filepath.Join(*dataDir, "gate-state.json")); err != nil {
		log.Printf("gate: warn: failed to load persisted state: %v", err)
	}

	if *token == "" {
		if !isLoopbackListen(*listen) && !*allowNoAuth {
			log.Fatalf("refusing to listen on non-loopback %q without DS_API_TOKEN (set DS_API_TOKEN or explicitly opt in with DS_ALLOW_NO_AUTH=true)", *listen)
		}
		log.Printf("WARN: DS_API_TOKEN is empty; API endpoints have no bearer auth (listen=%s)", *listen)
	}

	srv := &http.Server{
		Addr:              *listen,
		Handler:           api.LogRequests((&api.Server{Backend: ad, Gate: g, Token: *token, AllowHighRiskIM: *allowHighRiskIM}).Handler()),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(c)
		web.Close()
	}()
	log.Printf("douyin-selkies API on %s (data %s, cdp %s, readViaBrowser=%v, allowHighRiskIM=%v)", *listen, *dataDir, *cdpBase, *readViaBrowser, *allowHighRiskIM)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("listen: %v", err)
	}
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func envDuration(k string, d time.Duration) time.Duration {
	if v := os.Getenv(k); v != "" {
		if p, err := time.ParseDuration(v); err == nil {
			return p
		}
	}
	return d
}

func envInt(k string, d int) int {
	if v := os.Getenv(k); v != "" {
		var n int
		if _, err := fmt.Sscan(v, &n); err == nil {
			return n
		}
	}
	return d
}

func envBool(k string, d bool) bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv(k)))
	switch v {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return d
	}
}

func isLoopbackListen(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
