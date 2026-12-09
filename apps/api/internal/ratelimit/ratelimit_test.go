package ratelimit

import (
	"context"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestLimitPerKeyAndWindow(t *testing.T) {
	now := time.Unix(1000, 0)
	l := New(nil)
	l.now = func() time.Time { return now }
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if !l.Allow(ctx, "a", 3, time.Minute) {
			t.Fatalf("request %d refused", i)
		}
	}
	if l.Allow(ctx, "a", 3, time.Minute) {
		t.Fatal("the fourth request must be refused")
	}
	if !l.Allow(ctx, "b", 3, time.Minute) {
		t.Fatal("keys are independent")
	}
	now = now.Add(time.Minute)
	if !l.Allow(ctx, "a", 3, time.Minute) {
		t.Fatal("a new window resets the count")
	}
	if !l.Allow(ctx, "c", 0, time.Minute) {
		t.Fatal("zero disables the limit")
	}
}

// Losing Redis must neither block requests nor remove the limit.
func TestUnreachableRedisFallsBackToMemory(t *testing.T) {
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1, DialTimeout: 50 * time.Millisecond})
	defer client.Close()
	l := New(client)
	ctx := context.Background()
	start := time.Now()
	allowed := 0
	for i := 0; i < 50; i++ {
		if l.Allow(ctx, "k", 5, time.Minute) {
			allowed++
		}
	}
	if allowed != 5 {
		t.Fatalf("allowed %d, want 5", allowed)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("an outage must not slow every request: %v", elapsed)
	}
	if l.RedisUp(ctx) {
		t.Fatal("reports Redis as up")
	}
}
