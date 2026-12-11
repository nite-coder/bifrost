package ratelimit

import (
	"context"
	"time"

	"github.com/nite-coder/blackbear/pkg/cast"
	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/nite-coder/bifrost/pkg/log"
	"github.com/nite-coder/bifrost/pkg/timecache"
)

// RedisLimiter implements rate limiting using Redis.
type RedisLimiter struct {
	options *Options
	client  redis.UniversalClient
	script  *redis.Script
}

// NewRedisLimiter creates a new RedisLimiter instance.
func NewRedisLimiter(client redis.UniversalClient, options Options) *RedisLimiter {
	return &RedisLimiter{
		client:  client,
		options: &options,
		script:  redis.NewScript(luaScript),
	}
}

const (
	luaScript = `
    local key = KEYS[1]
	local tokens, limit, window = tonumber(ARGV[1]), tonumber(ARGV[2]), tonumber(ARGV[3])
	local t = redis.call("TIME")
	local now = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)

    local current = redis.call("INCRBY", key, tokens)
    local pttl = redis.call("PTTL", key)

	if pttl < 0 then
		redis.call("PEXPIRE", key, window)
		pttl = window
	end

    local remaining = limit - current
    if remaining < 0 then remaining = 0 end

    return {current, limit, remaining, now + pttl}
    `
)

// Allow checks if the given key is allowed to proceed based on rate limits in Redis.
func (l *RedisLimiter) Allow(ctx context.Context, key string) *AllowResult {
	logger := log.FromContext(ctx)

	var err error

	tracer := otel.Tracer("bifrost")
	if tracer != nil {
		spanOptions := []trace.SpanStartOption{
			trace.WithSpanKind(trace.SpanKindClient),
		}

		_, span := tracer.Start(ctx, "ratelimit_redis", spanOptions...)

		defer func() {
			if err != nil {
				span.SetStatus(otelcodes.Error, "")
			}

			span.End()
		}()
	}

	keys := []string{key}
	args := []any{1, l.options.Limit, int(l.options.WindowSize.Milliseconds())}

	result, err := l.script.Run(
		ctx,
		l.client,
		keys,
		args,
	).Result()
	if err != nil {
		// downgrade
		logger.WarnContext(ctx, "ratelimit: redis eval error", "error", err)
		now := timecache.Now()
		return &AllowResult{
			Allow:     true,
			Limit:     l.options.Limit,
			Remaining: l.options.Limit,
			ResetTime: now.Add(l.options.WindowSize),
		}
	}

	resultArray, ok := result.([]any)
	if !ok || len(resultArray) < 4 {
		// downgrade
		logger.WarnContext(ctx, "ratelimit: redis result format error")
		now := timecache.Now()
		return &AllowResult{
			Allow:     true,
			Limit:     l.options.Limit,
			Remaining: l.options.Limit,
			ResetTime: now.Add(l.options.WindowSize),
		}
	}

	current, _ := cast.ToUint64(resultArray[0])
	remaining, _ := cast.ToUint64(resultArray[2])
	resetMilli, _ := cast.ToInt64(resultArray[3])
	resetTime := time.UnixMilli(resetMilli)

	allowResult := GetAllowResult()
	allowResult.Allow = current <= l.options.Limit
	allowResult.Limit = l.options.Limit
	allowResult.Remaining = remaining
	allowResult.ResetTime = resetTime
	return allowResult
}
