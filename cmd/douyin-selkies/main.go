// Command douyin-selkies serves the Douyin API over a browser-backed session.
// The browser page (Chrome, driven by CDP) is the signing/verification host;
// all top-level actions go through a rate-limiting gate.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/zninggo/douyin-selkies/internal/adapter"
	"github.com/zninggo/douyin-selkies/internal/api"
	"github.com/zninggo/douyin-selkies/internal/browser"
	"github.com/zninggo/douyin-selkies/internal/gate"
)

func main() {
	var (
		dataDir    = flag.String("data", envOr("DS_DATA_DIR", "/tmp/douyin-selkies"), "data directory (cookies.json, device.json, guard.json)")
		listen     = flag.String("listen", envOr("DS_LISTEN", "127.0.0.1:8790"), "API listen address")
		cdpBase    = flag.String("cdp", envOr("DS_CDP_URL", "http://127.0.0.1:9222"), "Chrome DevTools HTTP endpoint")
		token      = flag.String("token", os.Getenv("DS_API_TOKEN"), "Bearer token for the API (empty = no auth)")
		wmin       = flag.Duration("write-min-interval", envDuration("DS_WRITE_MIN_INTERVAL", 3*time.Minute), "minimum gap between writes")
		wjitter    = flag.Duration("write-jitter", envDuration("DS_WRITE_JITTER", 10*time.Minute), "extra random gap added to writes")
		wperHour   = flag.Int("write-per-hour", envInt("DS_WRITE_PER_HOUR", 4), "writes per hour")
		wperDay    = flag.Int("write-per-day", envInt("DS_WRITE_PER_DAY", 30), "writes per day")
		rmin       = flag.Duration("read-min-interval", envDuration("DS_READ_MIN_INTERVAL", 1200*time.Millisecond), "minimum gap between reads")
		rperMinute = flag.Int("read-per-minute", envInt("DS_READ_PER_MINUTE", 40), "reads per minute")
		breaker    = flag.Duration("breaker-cooldown", envDuration("DS_BREAKER_COOLDOWN", 30*time.Minute), "how long a tripped write breaker stays open")
	)
	flag.Parse()

	web := browser.NewWeb(*cdpBase)
	ad, err := adapter.New(*dataDir, web)
	if err != nil {
		log.Fatalf("adapter: %v", err)
	}

	limits := gate.DefaultLimits()
	limits.WriteMinInterval = *wmin
	limits.WriteJitter = *wjitter
	limits.WritePerHour = *wperHour
	limits.WritePerDay = *wperDay
	limits.ReadMinInterval = *rmin
	limits.ReadPerMinute = *rperMinute
	limits.BreakerCooldown = *breaker
	g := gate.New(limits)

	srv := &http.Server{
		Addr:    *listen,
		Handler: api.LogRequests((&api.Server{Backend: ad, Gate: g, Token: *token}).Handler()),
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
	log.Printf("douyin-selkies API on %s (data %s, cdp %s)", *listen, *dataDir, *cdpBase)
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
