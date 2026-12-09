// Package ratelimit counts requests per key in fixed windows.
//
// Redis shares the counters between API instances. If Redis is unreachable the
// limiter falls back to counting in memory: requests stay limited, and nothing
// financial depends on Redis at all.
package ratelimit

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	redisTimeout = 150 * time.Millisecond
	redisRetry   = 5 * time.Second
)

// Limiter is safe for concurrent use.
type Limiter struct {
	redis *redis.Client // nil disables Redis
	now   func() time.Time

	mu        sync.Mutex
	local     map[string]*bucket
	downUntil time.Time
	sweptAt   time.Time
}

type bucket struct {
	count   int
	expires time.Time
}

// New builds a limiter; client may be nil.
func New(client *redis.Client) *Limiter {
	return &Limiter{redis: client, now: time.Now, local: map[string]*bucket{}}
}

// Allow records one request and reports whether it is within max per window.
func (l *Limiter) Allow(ctx context.Context, key string, max int, window time.Duration) bool {
	if max <= 0 {
		return true
	}
	if count, ok := l.remote(ctx, key, window); ok {
		return count <= int64(max)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if now.Sub(l.sweptAt) > time.Minute {
		for k, b := range l.local {
			if now.After(b.expires) {
				delete(l.local, k)
			}
		}
		l.sweptAt = now
	}
	b := l.local[key]
	if b == nil || !now.Before(b.expires) {
		b = &bucket{expires: now.Add(window)}
		l.local[key] = b
	}
	b.count++
	return b.count <= max
}

func (l *Limiter) remote(ctx context.Context, key string, window time.Duration) (int64, bool) {
	if l.redis == nil {
		return 0, false
	}
	l.mu.Lock()
	skip := l.now().Before(l.downUntil)
	l.mu.Unlock()
	if skip {
		return 0, false
	}
	ctx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	name := "mp:rl:" + key
	pipe := l.redis.TxPipeline()
	pipe.SetNX(ctx, name, 0, window)
	count := pipe.Incr(ctx, name)
	if _, err := pipe.Exec(ctx); err != nil {
		l.mu.Lock()
		l.downUntil = l.now().Add(redisRetry)
		l.mu.Unlock()
		slog.Warn("redis unavailable, rate limiting in memory", "error", err)
		return 0, false
	}
	return count.Val(), true
}

// RedisUp reports whether the last attempt to use Redis worked.
func (l *Limiter) RedisUp(ctx context.Context) bool {
	if l.redis == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	return l.redis.Ping(ctx).Err() == nil
}
