package gate

import (
	"context"
	"errors"
	"log"
	"math/rand/v2"
	"strings"
	"sync"
	"time"
)

// ErrBreakerOpen is returned while the write breaker is tripped.
var ErrBreakerOpen = errors.New("写操作已熔断：检测到验证/登录风险，需人工处理后再启用")

// Limits are the pacing rules for one account. Defaults follow measured
// observations on Douyin's web API: reads serial and >=1s apart, writes far
// rarer and randomly spaced, and a hard stop on risk signals.
type Limits struct {
	WriteMinInterval time.Duration // minimum gap between two writes
	WriteJitter      time.Duration // extra random gap added on top of the minimum
	WritePerHour     int
	WritePerDay      int
	ReadMinInterval  time.Duration // minimum gap between two reads
	ReadPerMinute    int
	BreakerCooldown  time.Duration // how long a tripped breaker stays open
}

// DefaultLimits are conservative: ~4 writes/hour at most, random 3-13 min
// gaps, at most 30 writes/day, reads paced to one per 1.2s.
func DefaultLimits() Limits {
	return Limits{
		WriteMinInterval: 3 * time.Minute,
		WriteJitter:      10 * time.Minute,
		WritePerHour:     4,
		WritePerDay:      30,
		ReadMinInterval:  1200 * time.Millisecond,
		ReadPerMinute:    40,
		BreakerCooldown:  30 * time.Minute,
	}
}

// Gate enforces Limits for one account and trips on risk signals.
type Gate struct {
	lim   Limits
	now   func() time.Time
	sleep func(context.Context, time.Duration) error
	rng   *rand.Rand
	mu    sync.Mutex
	write sync.Mutex // serializes writes: never two at once

	lastWrite time.Time
	lastRead  time.Time
	writesHr  []time.Time
	writesDay []time.Time
	readsMin  []time.Time

	breakerUntil time.Time
	breakerWhy   string
}

// New makes a Gate. A nil rng uses a time-seeded one.
func New(lim Limits) *Gate {
	return &Gate{lim: lim, now: time.Now, sleep: waitCtx, rng: rand.New(rand.NewPCG(uint64(time.Now().UnixNano()), 1))}
}

func waitCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// SetNow is for tests.
func (g *Gate) SetNow(f func() time.Time) { g.now = f }

// Breaker reports whether writes are currently blocked, and why.
func (g *Gate) Breaker() (open bool, why string, until time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.now().Before(g.breakerUntil) {
		return true, g.breakerWhy, g.breakerUntil
	}
	return false, "", time.Time{}
}

// Trip opens the breaker for the cooldown period.
func (g *Gate) Trip(reason string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.breakerUntil = g.now().Add(g.lim.BreakerCooldown)
	g.breakerWhy = reason
	log.Printf("gate: breaker tripped for %s: %s", g.lim.BreakerCooldown, reason)
}

// Reset clears the breaker (manual resume).
func (g *Gate) Reset() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.breakerUntil = time.Time{}
	g.breakerWhy = ""
}

func (g *Gate) pruneLocked(t time.Time) {
	cutHr, cutDay, cutMin := t.Add(-time.Hour), t.Add(-24*time.Hour), t.Add(-time.Minute)
	g.writesHr = keepAfter(g.writesHr, cutHr)
	g.writesDay = keepAfter(g.writesDay, cutDay)
	g.readsMin = keepAfter(g.readsMin, cutMin)
}

func keepAfter(ts []time.Time, cut time.Time) []time.Time {
	i := 0
	for i < len(ts) && ts[i].Before(cut) {
		i++
	}
	return ts[i:]
}

// DoRead waits for a read slot, runs fn, and records it. Reads are not
// counted against the breaker.
func (g *Gate) DoRead(ctx context.Context, fn func() error) error {
	g.mu.Lock()
	t := g.now()
	g.pruneLocked(t)
	wait := time.Duration(0)
	if !g.lastRead.IsZero() {
		if d := g.lim.ReadMinInterval - t.Sub(g.lastRead); d > 0 {
			wait = d
		}
	}
	if len(g.readsMin) >= g.lim.ReadPerMinute {
		if d := g.readsMin[0].Add(time.Minute).Sub(t); d > wait {
			wait = d
		}
	}
	g.mu.Unlock()
	if wait > 0 {
		if err := g.sleep(ctx, wait); err != nil {
			return err
		}
	}
	g.mu.Lock()
	t = g.now()
	g.lastRead = t
	g.readsMin = append(g.readsMin, t)
	g.mu.Unlock()
	return fn()
}

// DoWrite enforces minimum interval + random jitter + hourly/daily quotas,
// serializes writes, runs fn, and trips the breaker when fn returns a risk
// signal (verification required, logged out, KICK).
func (g *Gate) DoWrite(ctx context.Context, fn func() error) error {
	if open, why, until := g.Breaker(); open {
		return errors.Join(ErrBreakerOpen, errors.New(why+"，解除时间 "+until.Format(time.RFC3339)))
	}
	g.write.Lock()
	defer g.write.Unlock()

	g.mu.Lock()
	t := g.now()
	g.pruneLocked(t)
	if len(g.writesHr) >= g.lim.WritePerHour {
		g.mu.Unlock()
		return errors.New("写操作超过每小时限额")
	}
	if len(g.writesDay) >= g.lim.WritePerDay {
		g.mu.Unlock()
		return errors.New("写操作超过每日限额")
	}
	wait := time.Duration(0)
	if !g.lastWrite.IsZero() {
		gap := g.lim.WriteMinInterval + time.Duration(g.rng.Int64N(int64(g.lim.WriteJitter)+1))
		if d := gap - t.Sub(g.lastWrite); d > 0 {
			wait = d
		}
	}
	g.lastWrite = t.Add(wait) // reserve the slot before releasing the lock
	g.mu.Unlock()

	if wait > 0 {
		log.Printf("gate: write waits %s", wait.Round(time.Second))
		if err := g.sleep(ctx, wait); err != nil {
			g.mu.Lock()
			g.lastWrite = time.Time{} // the reserved slot was never used
			g.mu.Unlock()
			return err
		}
	}
	err := fn()
	g.mu.Lock()
	now := g.now()
	g.pruneLocked(now)
	g.writesHr = append(g.writesHr, now)
	g.writesDay = append(g.writesDay, now)
	g.mu.Unlock()
	if err != nil && IsRiskSignal(err) {
		g.Trip(err.Error())
	}
	return err
}

// IsRiskSignal reports whether an error from dy looks like Douyin asking for
// verification or revoking the session, rather than a plain business error.
func IsRiskSignal(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	for _, s := range []string{"验证", "未登录", "KICK", "吊销", "517", "风控", "limit", "too many", "安全"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}
