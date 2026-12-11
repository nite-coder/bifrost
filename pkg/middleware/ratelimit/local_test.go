package ratelimit

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nite-coder/bifrost/pkg/timecache"
)

func TestLocalLimiter(t *testing.T) {
	options := Options{
		Limit:      5,
		WindowSize: time.Second,
	}
	limiter := NewLocalLimiter(options)

	t.Run("Basic functionality", func(t *testing.T) {
		key := "test_key"
		now := time.Now()
		ctx := context.Background()

		for i := 1; i < 6; i++ {
			result := limiter.Allow(ctx, key)
			if !result.Allow {
				t.Errorf("Request %d should be allowed", i+1)
			}

			assert.Equal(t, options.Limit, result.Limit)
			/* #nosec G115 */
			assert.Equal(t, uint64(5-i), result.Remaining)
			assert.LessOrEqual(t, float64(1), result.ResetTime.Sub(now).Seconds())
		}
		result := limiter.Allow(ctx, key)
		if result.Allow {
			t.Error("6th request should be denied")
		}
	})

	t.Run("Different keys", func(t *testing.T) {
		ctx := context.Background()

		for i := range 10 {
			key := fmt.Sprintf("key_%d", i)
			result := limiter.Allow(ctx, key)
			if !result.Allow {
				t.Errorf("Request for key %s should be allowed", key)
			}
		}
	})

	t.Run("Window reset", func(t *testing.T) {
		ctx := context.Background()

		key := "reset_key"
		for i := range 5 {
			result := limiter.Allow(ctx, key)
			if !result.Allow {
				t.Errorf("Request %d should be allowed", i+1)
			}
		}

		result := limiter.Allow(ctx, key)
		if result.Allow {
			t.Error("6th request should be denied")
		}

		assert.Eventually(t, func() bool {
			return limiter.Allow(ctx, key).Allow
		}, options.WindowSize+1*time.Second, 100*time.Millisecond, "Request after reset should be allowed")
	})

	t.Run("Concurrent requests", func(t *testing.T) {
		ctx := context.Background()

		key := "concurrent_key"
		concurrentRequests := 100
		allowedCount := atomic.Uint64{}
		var wg sync.WaitGroup

		wg.Add(concurrentRequests)
		for range concurrentRequests {
			go func() {
				defer wg.Done()

				result := limiter.Allow(ctx, key)
				if result.Allow {
					allowedCount.Add(1)
				}
			}()
		}
		wg.Wait()

		if allowedCount.Load() != options.Limit {
			t.Errorf("Expected %d requests to be allowed, but got %d", options.Limit, allowedCount.Load())
		}
	})
}

func TestLocalLimiterSingleClockExpiration(t *testing.T) {
	ctx := context.Background()

	t.Run("resets at exact expiration and reported header second", func(t *testing.T) {
		currentTime := time.Unix(1700000015, 500_000_000)
		limiter := NewLocalLimiter(Options{
			Limit:      1,
			WindowSize: 1500 * time.Millisecond,
		})
		limiter.now = func() time.Time { return currentTime }

		res1 := limiter.Allow(ctx, "k1")
		require.True(t, res1.Allow)
		assert.Equal(t, time.Unix(1700000017, 0), res1.ResetTime)
		assert.Equal(t, int64(1700000017), resetUnixSeconds(res1.ResetTime))

		// 1ns before expiration: still in the same window.
		currentTime = time.Unix(1700000016, 999_999_999)
		res2 := limiter.Allow(ctx, "k1")
		assert.False(t, res2.Allow)
		assert.Equal(t, res1.ResetTime, res2.ResetTime)

		// At exact expiration (matching resetUnixSeconds): new window starts.
		currentTime = time.Unix(resetUnixSeconds(res2.ResetTime), 0)
		res3 := limiter.Allow(ctx, "k1")
		assert.True(t, res3.Allow)
		assert.Equal(t, currentTime.Add(1500*time.Millisecond), res3.ResetTime)
	})

	t.Run("retry at rounded-up header second is never rejected for sub-second expiration", func(t *testing.T) {
		currentTime := time.Unix(1700000015, 900_000_000)
		limiter := NewLocalLimiter(Options{
			Limit:      1,
			WindowSize: 1500 * time.Millisecond,
		})
		limiter.now = func() time.Time { return currentTime }

		res1 := limiter.Allow(ctx, "k2")
		require.True(t, res1.Allow)
		// Window ends at 17.4s -> rounded header reset is 18.
		assert.Equal(t, time.Unix(1700000017, 400_000_000), res1.ResetTime)
		resetSec := resetUnixSeconds(res1.ResetTime)
		assert.Equal(t, int64(1700000018), resetSec)

		// Still rejected at 17.399999999s.
		currentTime = time.Unix(1700000017, 399_999_999)
		res2 := limiter.Allow(ctx, "k2")
		assert.False(t, res2.Allow)

		// Retrying at the exact reported reset second (18.0s) succeeds.
		currentTime = time.Unix(resetSec, 0)
		res3 := limiter.Allow(ctx, "k2")
		assert.True(t, res3.Allow)
	})

	t.Run("default clock ignores lagging timecache", func(t *testing.T) {
		tc := timecache.New(10 * time.Second)
		timecache.Set(tc)
		t.Cleanup(func() {
			timecache.Set(timecache.New(time.Second))
		})

		// Let real time advance past the cached timestamp.
		time.Sleep(20 * time.Millisecond)

		window := 1500 * time.Millisecond
		limiter := NewLocalLimiter(Options{
			Limit:      1,
			WindowSize: window,
		})

		before := time.Now()
		res := limiter.Allow(ctx, "real_clock_key")
		after := time.Now()

		require.True(t, res.Allow)
		assert.False(t, res.ResetTime.Before(before.Add(window)))
		assert.False(t, res.ResetTime.After(after.Add(window)))
	})
}
