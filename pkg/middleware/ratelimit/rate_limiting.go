package ratelimit

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/nite-coder/bifrost/pkg/connector/redis"
	"github.com/nite-coder/bifrost/pkg/middleware"
	"github.com/nite-coder/bifrost/pkg/variable"
)

const (
	allocationFactor       = 2
	defaultLimitStatusCode = 429
)

// Limiter defines the interface for different rate limiting strategies.
type Limiter interface {
	Allow(ctx context.Context, key string) *AllowResult
}

// AllowResult contains the result of a rate limit check.
type AllowResult struct {
	ResetTime time.Time
	Limit     uint64
	Remaining uint64
	Allow     bool
}

// StrategyMode defines the rate limiting strategy to use.
type StrategyMode string

const (
	// Local strategy use local memory for rate limiting.
	Local StrategyMode = "local"
	// Redis strategy use redis for rate limiting.
	Redis StrategyMode = "redis"
	// LocalAsyncRedis strategy use local memory for rate limiting and sync to redis asynchronously.
	LocalAsyncRedis StrategyMode = "local_async_redis" // #nosec G101
)

// Options defines the configuration for the rate limiting middleware.
type Options struct {
	Strategy                 StrategyMode  `mapstructure:"strategy"`
	LimitBy                  string        `mapstructure:"limit_by"`
	HeaderLimit              string        `mapstructure:"header_limit"`
	HeaderRemaining          string        `mapstructure:"header_remaining"`
	HeaderReset              string        `mapstructure:"header_reset"`
	RejectedHTTPContentType  string        `mapstructure:"rejected_http_content_type"`
	RejectedHTTPResponseBody string        `mapstructure:"rejected_http_response_body"`
	RedisID                  string        `mapstructure:"redis_id"`
	Limit                    uint64        `mapstructure:"limit"`
	WindowSize               time.Duration `mapstructure:"window_size"`
	RejectedHTTPStatusCode   int           `mapstructure:"rejected_http_status_code"`
}

// RateLimitingMiddleware is a middleware that performs rate limiting.
type RateLimitingMiddleware struct {
	options    *Options
	limiter    Limiter
	directives []string
}

// NewMiddleware creates a new RateLimitingMiddleware instance.
func NewMiddleware(options Options) (*RateLimitingMiddleware, error) {
	if options.RejectedHTTPStatusCode == 0 {
		options.RejectedHTTPStatusCode = defaultLimitStatusCode
	}
	if options.WindowSize == 0 {
		return nil, errors.New("window_size must be greater than 0")
	}
	d := variable.ParseDirectives(options.LimitBy)
	m := &RateLimitingMiddleware{
		options:    &options,
		directives: d,
	}
	switch options.Strategy {
	case Local:
		m.limiter = NewLocalLimiter(options)
	case Redis:
		client, found := redis.Get(options.RedisID)
		if !found {
			return nil, fmt.Errorf("redis id '%s' not found for rate_limit middleware", options.RedisID)
		}
		m.limiter = NewRedisLimiter(client, options)
	default:
		return nil, fmt.Errorf("strategy '%s' is invalid for rate_limit middleware", options.Strategy)
	}
	return m, nil
}

func (m *RateLimitingMiddleware) ServeHTTP(ctx context.Context, c *app.RequestContext) {
	isAllow := c.GetBool(variable.Allow)
	if isAllow {
		c.Next(ctx)
		return
	}
	key := m.options.LimitBy
	vals := buildReplacer(m.directives, c)
	if len(vals) > 0 {
		replacer := strings.NewReplacer(vals...)
		key = replacer.Replace(key)
	}
	if len(key) > 0 {
		result := m.limiter.Allow(ctx, key)
		defer PutAllowResult(result)
		if result.Allow {
			c.Next(ctx)
			m.setRateLimitHeaders(c, result)
			return
		}

		m.setRateLimitHeaders(c, result)
		c.SetStatusCode(m.options.RejectedHTTPStatusCode)
		if len(m.options.RejectedHTTPContentType) > 0 {
			c.Response.Header.Set("Content-Type", m.options.RejectedHTTPContentType)
		}
		if len(m.options.RejectedHTTPResponseBody) > 0 {
			c.Response.SetBody([]byte(m.options.RejectedHTTPResponseBody))
		}
		c.Abort()
		return
	}
	c.Next(ctx)
}

func (m *RateLimitingMiddleware) setRateLimitHeaders(c *app.RequestContext, result *AllowResult) {
	if len(m.options.HeaderLimit) > 0 {
		c.Response.Header.Set(m.options.HeaderLimit, strconv.FormatUint(result.Limit, 10))
	}
	if len(m.options.HeaderRemaining) > 0 {
		c.Response.Header.Set(m.options.HeaderRemaining, strconv.FormatUint(result.Remaining, 10))
	}
	if len(m.options.HeaderReset) > 0 {
		c.Response.Header.Set(m.options.HeaderReset, strconv.FormatInt(resetUnixSeconds(result.ResetTime), 10))
	}
}

// resetUnixSeconds rounds t up to the next whole second when it has sub-second precision
// so clients retrying at the reported reset second do not hit the expiring window.
func resetUnixSeconds(t time.Time) int64 {
	if t.Nanosecond() > 0 {
		return t.Unix() + 1
	}
	return t.Unix()
}

func buildReplacer(directives []string, c *app.RequestContext) []string {
	if len(directives) == 0 {
		return nil
	}
	replacements := make([]string, 0, len(directives)*allocationFactor)
	for _, key := range directives {
		val := variable.GetString(key, c)
		replacements = append(replacements, key, val)
	}
	return replacements
}

// Init registers the rate_limit middleware.
func Init() error {
	return middleware.Register([]string{"rate_limit"}, func(option Options) (app.HandlerFunc, error) {
		if len(option.LimitBy) == 0 {
			return nil, errors.New("limit_by cannot be empty")
		}

		switch option.Strategy {
		case Local, Redis:
		case "":
			return nil, errors.New("strategy cannot be empty")
		default:
			return nil, fmt.Errorf("strategy '%s' is invalid", option.Strategy)
		}

		if option.WindowSize == 0 {
			return nil, errors.New("window_size must be greater than 0 for rate_limit middleware")
		}

		m, err := NewMiddleware(option)
		if err != nil {
			return nil, err
		}
		return m.ServeHTTP, nil
	})
}
