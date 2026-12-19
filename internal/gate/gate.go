package gate

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"math/rand/v2"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/zninggo/douyin-selkies/internal/atomicfile"
)

// ErrBreakerOpen is returned while the risk breaker is tripped (blocking both reads and writes).
var ErrBreakerOpen = errors.New("操作已熔断：检测到验证/登录风险，需人工处理后再启用")

// Limits are the pacing rules for one account. Defaults follow measured
// observations on Douyin's web API: reads serial and >=1s apart, writes far
// rarer and randomly spaced, and a hard stop on risk signals.
type Limits struct {
	WriteMinInterval time.Duration // minimum gap between two writes
	WriteJitter      time.Duration // extra random gap added on top of the minimum
	WritePerHour     int
	WritePerDay      int
	ReadMinInterval  time.Duration // minimum gap between two reads
	ReadJitter       time.Duration // extra random gap added on top of ReadMinInterval
	ReadPerMinute    int
	BreakerCooldown  time.Duration // how long a tripped breaker stays open
}

// DefaultLimits are conservative: ~4 writes/hour at most, random 3-13 min
// gaps, at most 30 writes/day, reads strictly serialized with >=1.2s+jitter.
func DefaultLimits() Limits {
	return Limits{
		WriteMinInterval: 3 * time.Minute,
		WriteJitter:      10 * time.Minute,
		WritePerHour:     4,
		WritePerDay:      30,
		ReadMinInterval:  1200 * time.Millisecond,
		ReadJitter:       400 * time.Millisecond,
		ReadPerMinute:    40,
		BreakerCooldown:  30 * time.Minute,
	}
}

// Gate enforces Limits for one account and trips on risk signals.
type Gate struct {
	lim       Limits
	now       func() time.Time
	sleep     func(context.Context, time.Duration) error
	rng       *rand.Rand
	mu        sync.Mutex
	readSem   chan struct{} // 1-buffered semaphore: serializes reads with ctx cancellation
	writeSem  chan struct{} // 1-buffered semaphore: serializes writes with ctx cancellation
	statePath string

	lastWrite   time.Time
	nextWriteAt time.Time
	lastRead    time.Time
	writesHr    []time.Time
	writesDay   []time.Time
	readsMin    []time.Time

	breakerUntil time.Time
	breakerWhy   string
}

type persistedState struct {
	LastWrite    time.Time   `json:"last_write,omitempty"`
	NextWriteAt  time.Time   `json:"next_write_at,omitempty"`
	LastRead     time.Time   `json:"last_read,omitempty"`
	WritesHr     []time.Time `json:"writes_hr,omitempty"`
	WritesDay    []time.Time `json:"writes_day,omitempty"`
	ReadsMin     []time.Time `json:"reads_min,omitempty"`
	BreakerUntil time.Time   `json:"breaker_until,omitempty"`
	BreakerWhy   string      `json:"breaker_why,omitempty"`
}

// New makes a Gate. A nil rng uses a time-seeded one.
func New(lim Limits) *Gate {
	return &Gate{
		lim:      lim,
		now:      time.Now,
		sleep:    waitCtx,
		rng:      rand.New(rand.NewPCG(uint64(time.Now().UnixNano()), 1)),
		readSem:  make(chan struct{}, 1),
		writeSem: make(chan struct{}, 1),
	}
}

func acquireSem(ctx context.Context, sem chan struct{}) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// SetStateFile loads any saved quota/breaker state from path and persists
// future changes atomically so container restarts do not reset risk controls.
func (g *Gate) SetStateFile(path string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.statePath = path
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var st persistedState
	if err := json.Unmarshal(raw, &st); err != nil {
		return err
	}
	t := g.now()
	g.lastWrite = st.LastWrite
	g.nextWriteAt = st.NextWriteAt
	g.lastRead = st.LastRead
	g.writesHr = st.WritesHr
	g.writesDay = st.WritesDay
	g.readsMin = st.ReadsMin
	g.pruneLocked(t)
	if t.Before(st.BreakerUntil) {
		g.breakerUntil = st.BreakerUntil
		g.breakerWhy = st.BreakerWhy
	}
	return nil
}

func (g *Gate) snapshotLocked() (string, persistedState) {
	return g.statePath, persistedState{
		LastWrite:    g.lastWrite,
		NextWriteAt:  g.nextWriteAt,
		LastRead:     g.lastRead,
		WritesHr:     append([]time.Time(nil), g.writesHr...),
		WritesDay:    append([]time.Time(nil), g.writesDay...),
		ReadsMin:     append([]time.Time(nil), g.readsMin...),
		BreakerUntil: g.breakerUntil,
		BreakerWhy:   g.breakerWhy,
	}
}

func saveState(path string, st persistedState) {
	if path == "" {
		return
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return
	}
	if err := atomicfile.Write(path, b, 0o600); err != nil {
		log.Printf("gate: warn: failed to persist state to %s: %v", path, err)
	}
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
	g.breakerUntil = g.now().Add(g.lim.BreakerCooldown)
	g.breakerWhy = reason
	path, st := g.snapshotLocked()
	g.mu.Unlock()
	saveState(path, st)
	log.Printf("gate: breaker tripped for %s: %s", g.lim.BreakerCooldown, reason)
}

// Reset clears the breaker (manual resume).
func (g *Gate) Reset() {
	g.mu.Lock()
	g.breakerUntil = time.Time{}
	g.breakerWhy = ""
	path, st := g.snapshotLocked()
	g.mu.Unlock()
	saveState(path, st)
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

// DoRead blocks when the breaker is open, serializes reads (ctx-aware), waits
// for a paced slot (with jitter, also spaced after the most recent write),
// runs fn, and trips the breaker if the read encounters a risk signal.
func (g *Gate) DoRead(ctx context.Context, fn func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if open, why, until := g.Breaker(); open {
		return errors.Join(ErrBreakerOpen, errors.New(why+"，解除时间 "+until.Format(time.RFC3339)))
	}
	if err := acquireSem(ctx, g.readSem); err != nil {
		return err
	}
	defer func() { <-g.readSem }()

	if open, why, until := g.Breaker(); open {
		return errors.Join(ErrBreakerOpen, errors.New(why+"，解除时间 "+until.Format(time.RFC3339)))
	}

	g.mu.Lock()
	t := g.now()
	g.pruneLocked(t)
	wait := g.readGapLocked(t)
	if g.lim.ReadPerMinute > 0 && len(g.readsMin) >= g.lim.ReadPerMinute {
		if d := g.readsMin[0].Add(time.Minute).Sub(t); d > wait {
			wait = d
		}
	}
	prevLastRead := g.lastRead
	g.lastRead = t.Add(wait)
	g.mu.Unlock()

	if wait > 0 {
		if err := g.sleep(ctx, wait); err != nil {
			g.mu.Lock()
			g.lastRead = prevLastRead
			g.mu.Unlock()
			return err
		}
		if open, why, until := g.Breaker(); open {
			g.mu.Lock()
			g.lastRead = prevLastRead
			g.mu.Unlock()
			return errors.Join(ErrBreakerOpen, errors.New(why+"，解除时间 "+until.Format(time.RFC3339)))
		}
	}
	if err := ctx.Err(); err != nil {
		g.mu.Lock()
		g.lastRead = prevLastRead
		g.mu.Unlock()
		return err
	}
	err := fn()
	g.mu.Lock()
	now := g.now()
	g.pruneLocked(now)
	g.lastRead = now
	g.readsMin = append(g.readsMin, now)
	path, st := g.snapshotLocked()
	g.mu.Unlock()
	saveState(path, st)
	if err != nil && IsRiskSignal(err) {
		g.Trip("read: " + err.Error())
	}
	return err
}

func (g *Gate) readGapLocked(t time.Time) time.Duration {
	ref := g.lastRead
	if g.lastWrite.After(ref) {
		ref = g.lastWrite
	}
	if ref.IsZero() {
		return 0
	}
	gap := g.lim.ReadMinInterval
	if g.lim.ReadJitter > 0 {
		gap += time.Duration(g.rng.Int64N(int64(g.lim.ReadJitter) + 1))
	}
	if elapsed := t.Sub(ref); elapsed >= 0 && elapsed < gap {
		return gap - elapsed
	}
	return 0
}

// DoWrite enforces minimum interval + pinned random jitter + hourly/daily
// quotas, serializes writes (and mutually excludes in-flight reads while the
// write executes), runs fn, and trips the breaker when fn returns a risk
// signal.
func (g *Gate) DoWrite(ctx context.Context, fn func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if open, why, until := g.Breaker(); open {
		return errors.Join(ErrBreakerOpen, errors.New(why+"，解除时间 "+until.Format(time.RFC3339)))
	}
	if err := acquireSem(ctx, g.writeSem); err != nil {
		return err
	}
	defer func() { <-g.writeSem }()

	if open, why, until := g.Breaker(); open {
		return errors.Join(ErrBreakerOpen, errors.New(why+"，解除时间 "+until.Format(time.RFC3339)))
	}

	g.mu.Lock()
	t := g.now()
	g.pruneLocked(t)
	if g.lim.WritePerHour > 0 && len(g.writesHr) >= g.lim.WritePerHour {
		g.mu.Unlock()
		return errors.New("写操作超过每小时限额")
	}
	if g.lim.WritePerDay > 0 && len(g.writesDay) >= g.lim.WritePerDay {
		g.mu.Unlock()
		return errors.New("写操作超过每日限额")
	}
	wait := time.Duration(0)
	persistNext := false
	if !g.lastWrite.IsZero() {
		// Pin the next random write timestamp so canceled/timed-out callers
		// cannot repeatedly re-roll jitter down toward WriteMinInterval.
		if g.nextWriteAt.IsZero() || !g.nextWriteAt.After(g.lastWrite) {
			gap := g.lim.WriteMinInterval
			if g.lim.WriteJitter > 0 {
				gap += time.Duration(g.rng.Int64N(int64(g.lim.WriteJitter) + 1))
			}
			if gap > 0 {
				g.nextWriteAt = g.lastWrite.Add(gap)
				persistNext = true
			}
		}
		if !g.nextWriteAt.IsZero() && t.Before(g.nextWriteAt) {
			wait = g.nextWriteAt.Sub(t)
		}
	}
	if rg := g.readGapLocked(t); rg > wait {
		wait = rg
	}
	var nextPath string
	var nextSt persistedState
	if persistNext {
		nextPath, nextSt = g.snapshotLocked()
	}
	g.mu.Unlock()
	if persistNext {
		saveState(nextPath, nextSt)
	}

	if wait > 0 {
		log.Printf("gate: write waits %s", wait.Round(time.Second))
		if err := g.sleep(ctx, wait); err != nil {
			return err
		}
		// Re-check breaker after sleeping: a concurrent read may have tripped it.
		if open, why, until := g.Breaker(); open {
			return errors.Join(ErrBreakerOpen, errors.New(why+"，解除时间 "+until.Format(time.RFC3339)))
		}
	}

	// Acquire read semaphore only around the actual network/page write so long
	// write cooldowns do not stall reads, while in-flight reads and writes
	// never overlap or fire 0ms apart. Lock order is strictly writeSem -> readSem -> mu.
	if err := acquireSem(ctx, g.readSem); err != nil {
		return err
	}
	if open, why, until := g.Breaker(); open {
		<-g.readSem
		return errors.Join(ErrBreakerOpen, errors.New(why+"，解除时间 "+until.Format(time.RFC3339)))
	}
	g.mu.Lock()
	extraWait := g.readGapLocked(g.now())
	g.mu.Unlock()
	if extraWait > 0 {
		if err := g.sleep(ctx, extraWait); err != nil {
			<-g.readSem
			return err
		}
		if open, why, until := g.Breaker(); open {
			<-g.readSem
			return errors.Join(ErrBreakerOpen, errors.New(why+"，解除时间 "+until.Format(time.RFC3339)))
		}
	}
	if err := ctx.Err(); err != nil {
		<-g.readSem
		return err
	}

	err := fn()
	g.mu.Lock()
	now := g.now()
	g.pruneLocked(now)
	g.lastWrite = now
	g.nextWriteAt = time.Time{}
	g.writesHr = append(g.writesHr, now)
	g.writesDay = append(g.writesDay, now)
	path, st := g.snapshotLocked()
	g.mu.Unlock()
	<-g.readSem

	saveState(path, st)
	if err != nil && IsRiskSignal(err) {
		g.Trip(err.Error())
	}
	return err
}

// RiskError may be implemented by structured errors that explicitly indicate a
// Douyin risk-control signal.
type RiskError interface {
	IsRiskSignal() bool
}

var (
	riskHTTPStatusRE = regexp.MustCompile(`(?i)(?:\bhttp\s+(?:401|403|412|429|444|517)\b|\b(?:401|403|412|429|444)\s+(?:unauthorized|forbidden|too many)|（(?:401|403|412|429|444|517|8610)）)`)
	riskBizStatusRE  = regexp.MustCompile(`(?i)(?:\bstatus(?:_code)?\s*(?:=|:)?\s*(?:8|2149|2154|2483|7914|8610)\b|（(?:状态码?|code)\s*(?:8|2149|2154|2483|7914|8610)）|\berror\s+8610\b)`)
	riskEmptyWriteRE = regexp.MustCompile(`(?i)没接受（http\s+200）：\s*(?:\{\}|)$`)
)

// IsRiskSignal reports whether an error from dy looks like Douyin asking for
// verification, refusing with 401/403/412/429/444, returning empty body,
// shadow-restricting, or revoking the session.
func IsRiskSignal(err error) bool {
	if err == nil {
		return false
	}
	var re RiskError
	if errors.As(err, &re) {
		return re.IsRiskSignal()
	}
	msg := strings.ToLower(err.Error())
	if riskHTTPStatusRE.FindStringIndex(msg) != nil || riskBizStatusRE.FindStringIndex(msg) != nil || riskEmptyWriteRE.FindStringIndex(msg) != nil {
		return true
	}
	for _, s := range []string{
		"验证", "未登录", "没登录", "扫码登录", "kick", "吊销", "风控",
		"too many", "rate limit", "安全", "forbidden", "拒绝",
		"empty reply", "空响应", "captcha", "受限", "未接受",
		"过于频繁", "太频繁", "操作频繁", "账号异常",
		"仅自己可见", "实名认证", "设备身份", "结果未确认", "没确认", "系统繁忙",
	} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}
