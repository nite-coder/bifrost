package ratelimit

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nite-coder/bifrost/pkg/middleware"
)

func TestRateLimitMiddleware(t *testing.T) {
	_ = Init()
	h := middleware.Factory("rate_limit")

	params := map[string]any{
		"strategy":                    "local",
		"limit":                       3,
		"window_size":                 10 * time.Second,
		"limit_by":                    "ip:$client_ip",
		"header_limit":                "X-RateLimit-Limit",
		"header_remaining":            "X-RateLimit-Remaining",
		"rejected_http_status_code":   429,
		"rejected_http_response_body": "too many requests",
	}

	t.Run("local strategy", func(t *testing.T) {
		m, err := h(params)
		require.NoError(t, err)

		ctx := context.Background()

		hzCtx := app.NewContext(0)
		hzCtx.Request.SetMethod("GET")
		hzCtx.Request.URI().SetPath("/foo")

		m(ctx, hzCtx) // first request
		assert.Equal(t, 200, hzCtx.Response.StatusCode())
		assert.Equal(t, "3", hzCtx.Response.Header.Get("X-RateLimit-Limit"))
		assert.Equal(t, "2", hzCtx.Response.Header.Get("X-RateLimit-Remaining"))

		m(ctx, hzCtx) // secord request
		m(ctx, hzCtx) // third request
		assert.Equal(t, 200, hzCtx.Response.StatusCode())
		assert.Equal(t, "3", hzCtx.Response.Header.Get("X-RateLimit-Limit"))
		assert.Equal(t, "0", hzCtx.Response.Header.Get("X-RateLimit-Remaining"))

		// blocked
		m(ctx, hzCtx)
		assert.Equal(t, 429, hzCtx.Response.StatusCode())
		assert.Equal(t, "3", hzCtx.Response.Header.Get("X-RateLimit-Limit"))
		assert.Equal(t, "0", hzCtx.Response.Header.Get("X-RateLimit-Remaining"))
		assert.Equal(t, "too many requests", string(hzCtx.Response.Body()))
	})
}

type stubLimiter struct {
	allow     bool
	remaining uint64
	resetTime time.Time
}

func (s *stubLimiter) Allow(_ context.Context, _ string) *AllowResult {
	res := GetAllowResult()
	res.Allow = s.allow
	res.Limit = 10
	res.Remaining = s.remaining
	res.ResetTime = s.resetTime
	return res
}

func TestResetUnixSeconds(t *testing.T) {
	tests := []struct {
		name string
		t    time.Time
		want int64
	}{
		{
			name: "exact whole second",
			t:    time.Unix(1700000012, 0),
			want: 1700000012,
		},
		{
			name: "one nanosecond past second",
			t:    time.Unix(1700000012, 1),
			want: 1700000013,
		},
		{
			name: "400ms past second",
			t:    time.Unix(1700000012, 400_000_000),
			want: 1700000013,
		},
		{
			name: "999ms past second",
			t:    time.Unix(1700000012, 999_999_999),
			want: 1700000013,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, resetUnixSeconds(tt.t))
		})
	}
}

func TestRateLimitMiddlewareHeaderReset(t *testing.T) {
	tests := []struct {
		name       string
		allow      bool
		remaining  uint64
		resetTime  time.Time
		wantStatus int
		wantReset  string
	}{
		{
			name:       "allowed with sub-second reset rounds up",
			allow:      true,
			remaining:  9,
			resetTime:  time.Unix(1700000012, 400_000_000),
			wantStatus: 200,
			wantReset:  strconv.FormatInt(1700000013, 10),
		},
		{
			name:       "rejected with sub-second reset rounds up",
			allow:      false,
			remaining:  0,
			resetTime:  time.Unix(1700000012, 400_000_000),
			wantStatus: 429,
			wantReset:  strconv.FormatInt(1700000013, 10),
		},
		{
			name:       "exact second reset stays unchanged",
			allow:      true,
			remaining:  9,
			resetTime:  time.Unix(1700000012, 0),
			wantStatus: 200,
			wantReset:  strconv.FormatInt(1700000012, 10),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &RateLimitingMiddleware{
				options: &Options{
					LimitBy:                "ip:$client_ip",
					HeaderLimit:            "X-RateLimit-Limit",
					HeaderRemaining:        "X-RateLimit-Remaining",
					HeaderReset:            "X-RateLimit-Reset",
					RejectedHTTPStatusCode: 429,
				},
				limiter: &stubLimiter{
					allow:     tt.allow,
					remaining: tt.remaining,
					resetTime: tt.resetTime,
				},
			}

			hzCtx := app.NewContext(0)
			hzCtx.Request.SetMethod("GET")
			hzCtx.Request.URI().SetPath("/foo")

			m.ServeHTTP(context.Background(), hzCtx)

			assert.Equal(t, tt.wantStatus, hzCtx.Response.StatusCode())
			assert.Equal(t, tt.wantReset, hzCtx.Response.Header.Get("X-RateLimit-Reset"))
		})
	}

	t.Run("local limiter allows retry at reported reset second", func(t *testing.T) {
		currentTime := time.Unix(1700000015, 900_000_000)
		limiter := NewLocalLimiter(Options{
			Limit:      1,
			WindowSize: 1500 * time.Millisecond,
		})
		limiter.now = func() time.Time { return currentTime }

		m := &RateLimitingMiddleware{
			options: &Options{
				LimitBy:                "ip:$client_ip",
				HeaderLimit:            "X-RateLimit-Limit",
				HeaderRemaining:        "X-RateLimit-Remaining",
				HeaderReset:            "X-RateLimit-Reset",
				RejectedHTTPStatusCode: 429,
			},
			limiter: limiter,
		}

		ctx := context.Background()

		req1 := app.NewContext(0)
		req1.Request.SetMethod("GET")
		req1.Request.URI().SetPath("/foo")
		m.ServeHTTP(ctx, req1)
		require.Equal(t, 200, req1.Response.StatusCode())

		// Second request within the same window is rejected and reports reset=18.
		currentTime = time.Unix(1700000016, 500_000_000)
		req2 := app.NewContext(0)
		req2.Request.SetMethod("GET")
		req2.Request.URI().SetPath("/foo")
		m.ServeHTTP(ctx, req2)
		require.Equal(t, 429, req2.Response.StatusCode())
		resetHeader := req2.Response.Header.Get("X-RateLimit-Reset")
		assert.Equal(t, "1700000018", resetHeader)

		resetSec, err := strconv.ParseInt(resetHeader, 10, 64)
		require.NoError(t, err)

		// Retrying at the exact reported reset second is allowed.
		currentTime = time.Unix(resetSec, 0)
		req3 := app.NewContext(0)
		req3.Request.SetMethod("GET")
		req3.Request.URI().SetPath("/foo")
		m.ServeHTTP(ctx, req3)
		assert.Equal(t, 200, req3.Response.StatusCode())
	})
}
