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
