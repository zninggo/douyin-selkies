package gate

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestDoWriteSerialAndQuota(t *testing.T) {
	base := time.Unix(0, 0)
	now := base
	lim := Limits{WriteMinInterval: time.Minute, WriteJitter: 4 * time.Minute, WritePerHour: 2, WritePerDay: 10, ReadMinInterval: time.Second, ReadPerMinute: 10, BreakerCooldown: time.Minute}
	g := New(lim)
	var slept []time.Duration
	g.sleep = func(_ context.Context, d time.Duration) error { slept = append(slept, d); now = now.Add(d); return nil }
	g.SetNow(func() time.Time { return now })

	n := 0
	fn := func() error { n++; return nil }
	if err := g.DoWrite(context.Background(), fn); err != nil {
		t.Fatal(err)
	}
	// second write waits >= 1min, <= 5min
	if err := g.DoWrite(context.Background(), fn); err != nil {
		t.Fatal(err)
	}
	if len(slept) != 1 || slept[0] < time.Minute || slept[0] > 5*time.Minute {
		t.Fatalf("expected one random gap in [1m,5m], got %v", slept)
	}
	// hourly quota = 2: third write is rejected without waiting
	if err := g.DoWrite(context.Background(), fn); err == nil {
		t.Fatal("expected hourly quota error")
	}
	if n != 2 {
		t.Fatalf("fn ran %d times, want 2", n)
	}
}

func TestBreakerTripsOnRisk(t *testing.T) {
	now := time.Unix(0, 0)
	lim := DefaultLimits()
	g := New(lim)
	g.SetNow(func() time.Time { return now })
	g.sleep = func(_ context.Context, d time.Duration) error { now = now.Add(d); return nil }
	// the risk error is surfaced to the caller, not swallowed or replaced
	err := g.DoWrite(context.Background(), func() error { return errors.New("抖音要求先完成验证") })
	if err == nil || err.Error() != "抖音要求先完成验证" {
		t.Fatalf("want the original risk error, got %v", err)
	}
	open, why, _ := g.Breaker()
	if !open || why == "" {
		t.Fatal("breaker should be open after a risk signal")
	}
	if err := g.DoWrite(context.Background(), func() error { return nil }); !errors.Is(err, ErrBreakerOpen) {
		t.Fatalf("want ErrBreakerOpen, got %v", err)
	}
	g.Reset()
	if open, _, _ := g.Breaker(); open {
		t.Fatal("breaker should be closed after Reset")
	}
}

func TestDoWriteCancelPreservesCooldown(t *testing.T) {
	now := time.Unix(1_000, 0)
	lim := Limits{WriteMinInterval: time.Minute, WriteJitter: 0, WritePerHour: 10, WritePerDay: 20, BreakerCooldown: time.Minute}
	g := New(lim)
	g.SetNow(func() time.Time { return now })
	g.sleep = func(ctx context.Context, d time.Duration) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		now = now.Add(d)
		return nil
	}
	if err := g.DoWrite(context.Background(), func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := g.DoWrite(canceled, func() error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	var waited time.Duration
	g.sleep = func(_ context.Context, d time.Duration) error {
		waited = d
		now = now.Add(d)
		return nil
	}
	if err := g.DoWrite(context.Background(), func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if waited != time.Minute {
		t.Fatalf("expected cooldown preserved (1m), got %v", waited)
	}
}

func TestDoReadSerializesAndTripsOnRisk(t *testing.T) {
	now := time.Unix(2_000, 0)
	lim := Limits{ReadMinInterval: time.Second, ReadJitter: 0, ReadPerMinute: 10, BreakerCooldown: 5 * time.Minute}
	g := New(lim)
	g.SetNow(func() time.Time { return now })
	var sleeps []time.Duration
	g.sleep = func(_ context.Context, d time.Duration) error {
		sleeps = append(sleeps, d)
		now = now.Add(d)
		return nil
	}
	if err := g.DoRead(context.Background(), func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := g.DoRead(context.Background(), func() error { return errors.New("HTTP 403 forbidden") }); err == nil {
		t.Fatal("expected error")
	}
	if len(sleeps) != 1 || sleeps[0] != time.Second {
		t.Fatalf("expected one 1s read gap, got %v", sleeps)
	}
	if open, why, _ := g.Breaker(); !open || why == "" {
		t.Fatalf("expected read 403 risk to trip breaker, got open=%v why=%q", open, why)
	}
}

func TestStatePersistenceAcrossRestart(t *testing.T) {
	now := time.Unix(3_000, 0)
	stateFile := t.TempDir() + "/gate-state.json"
	lim := Limits{WriteMinInterval: time.Minute, WriteJitter: 0, WritePerHour: 1, WritePerDay: 5, BreakerCooldown: 10 * time.Minute}

	g1 := New(lim)
	g1.SetNow(func() time.Time { return now })
	g1.sleep = func(_ context.Context, d time.Duration) error { now = now.Add(d); return nil }
	if err := g1.SetStateFile(stateFile); err != nil {
		t.Fatal(err)
	}
	if err := g1.DoWrite(context.Background(), func() error { return errors.New("HTTP 429 too many") }); err == nil {
		t.Fatal("expected error")
	}

	// Simulate restart with a fresh Gate instance pointing at the same state file.
	g2 := New(lim)
	g2.SetNow(func() time.Time { return now.Add(time.Minute) })
	if err := g2.SetStateFile(stateFile); err != nil {
		t.Fatal(err)
	}
	if open, _, _ := g2.Breaker(); !open {
		t.Fatal("expected breaker state to persist across restart")
	}
	g2.Reset()
	// Hourly quota of 1 from before restart must still block a second write.
	if err := g2.DoWrite(context.Background(), func() error { return nil }); err == nil {
		t.Fatal("expected persisted hourly write quota to remain enforced")
	}
}

func TestDoWriteRechecksBreakerAfterSleep(t *testing.T) {
	now := time.Unix(4_000, 0)
	lim := Limits{WriteMinInterval: time.Minute, WriteJitter: 0, WritePerHour: 10, WritePerDay: 20, BreakerCooldown: 10 * time.Minute}
	g := New(lim)
	g.SetNow(func() time.Time { return now })
	g.sleep = func(_ context.Context, d time.Duration) error {
		now = now.Add(d)
		// Simulate a concurrent read tripping the breaker while this write slept.
		g.Trip("read: 抖音说没登录，请重新扫码登录")
		return nil
	}
	if err := g.DoWrite(context.Background(), func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	ran := false
	err := g.DoWrite(context.Background(), func() error { ran = true; return nil })
	if !errors.Is(err, ErrBreakerOpen) || ran {
		t.Fatalf("expected ErrBreakerOpen without running fn, got err=%v ran=%v", err, ran)
	}
}

func TestIsRiskSignalCoversDouyinErrors(t *testing.T) {
	for _, msg := range []string{
		"抖音说没登录，请重新扫码登录",
		"抖音返回空响应，请稍后刷新评论区确认",
		"dy: /aweme/v1/web/tab/feed/ HTTP 444",
		"dy: /aweme/v1/web/user/profile/self/: status 8",
		"im error 8610 受限",
		"抖音没接受（HTTP 200）：{}",
		"操作过于频繁，请稍后再试",
		"这条私信仅自己可见，对方未收到",
		"请在抖音 App 完成实名认证后再发送私信",
		"私信发送失败（状态码 7914）",
		"写请求超时，结果未确认，请稍后核对后再决定是否重试",
	} {
		if !IsRiskSignal(errors.New(msg)) {
			t.Fatalf("expected IsRiskSignal(%q) == true", msg)
		}
	}
	for _, msg := range []string{
		"dy: video 7412403981234567890 not found",
		`未找到分享目标 "7429123"`,
		`抖音没接受（HTTP 200）：{"status_code":2,"status_msg":"already digg"}`,
		"dy: /aweme/v1/web/aweme/detail/: status 2",
	} {
		if IsRiskSignal(errors.New(msg)) {
			t.Fatalf("expected IsRiskSignal(%q) == false", msg)
		}
	}
}

func TestDoReadBlockedWhenBreakerOpen(t *testing.T) {
	now := time.Unix(5_000, 0)
	g := New(DefaultLimits())
	g.SetNow(func() time.Time { return now })
	g.Trip("抖音要求先完成验证")

	ran := false
	err := g.DoRead(context.Background(), func() error { ran = true; return nil })
	if !errors.Is(err, ErrBreakerOpen) || ran {
		t.Fatalf("expected DoRead blocked with ErrBreakerOpen, got err=%v ran=%v", err, ran)
	}
}

func TestDoWritePinsJitterAcrossCancel(t *testing.T) {
	now := time.Unix(6_000, 0)
	lim := Limits{WriteMinInterval: time.Minute, WriteJitter: 10 * time.Minute, WritePerHour: 10, WritePerDay: 20, BreakerCooldown: time.Minute}
	g := New(lim)
	g.SetNow(func() time.Time { return now })

	var firstWait, secondWait time.Duration
	cancelFirst := true
	g.sleep = func(_ context.Context, d time.Duration) error {
		if cancelFirst {
			cancelFirst = false
			firstWait = d
			return context.Canceled
		}
		secondWait = d
		now = now.Add(d)
		return nil
	}
	if err := g.DoWrite(context.Background(), func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := g.DoWrite(context.Background(), func() error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if err := g.DoWrite(context.Background(), func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if firstWait == 0 || secondWait != firstWait {
		t.Fatalf("expected pinned jitter wait %v across cancel, got %v", firstWait, secondWait)
	}
}
