package ratelimit

import (
	"context"
	"sync"
	"time"

	"github.com/nite-coder/blackbear/pkg/cache/v2"
)

// LocalLimiter implements rate limiting using local memory.
type LocalLimiter struct {
	options *Options
	cache   *cache.Cache[string, *item]
	now     func() time.Time
	mu      sync.Mutex
}

type item struct {
	expiration time.Time
	counter    uint64
}

// NewLocalLimiter creates a new LocalLimiter instance.
func NewLocalLimiter(options Options) *LocalLimiter {
	const defaultCacheCleanupInterval = 10 * time.Minute
	return &LocalLimiter{
		options: &options,
		cache:   cache.NewCache[string, *item](defaultCacheCleanupInterval),
		now:     time.Now,
	}
}

// Allow checks if the given key is allowed to proceed based on rate limits.
func (l *LocalLimiter) Allow(_ context.Context, key string) *AllowResult {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()

	result := GetAllowResult()
	result.Limit = l.options.Limit

	itemVal, found := l.cache.Get(key)

	if !found || !now.Before(itemVal.expiration) {
		val := &item{
			expiration: now.Add(l.options.WindowSize),
			counter:    1,
		}

		// Keep the cache entry slightly longer than WindowSize so memory eviction
		// never expires a window before itemVal.expiration does.
		l.cache.PutWithTTL(key, val, l.options.WindowSize+time.Second)
		result.Allow = true
		result.Remaining = l.options.Limit - val.counter
		result.ResetTime = val.expiration
		return result
	}

	current := itemVal.counter
	if current >= l.options.Limit {
		result.Allow = false
		result.Remaining = 0
		result.ResetTime = itemVal.expiration
		return result
	}

	itemVal.counter++
	result.Allow = true
	result.Remaining = l.options.Limit - itemVal.counter
	result.ResetTime = itemVal.expiration
	return result
}
