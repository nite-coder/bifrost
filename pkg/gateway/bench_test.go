package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/tracer"
	"github.com/cloudwego/hertz/pkg/common/tracer/stats"
	"github.com/cloudwego/hertz/pkg/common/tracer/traceinfo"
	"github.com/stretchr/testify/require"

	"github.com/nite-coder/bifrost/pkg/config"
	"github.com/nite-coder/bifrost/pkg/middleware/ratelimit"
	"github.com/nite-coder/bifrost/pkg/middleware/setvars"
	"github.com/nite-coder/bifrost/pkg/resolver"
	"github.com/nite-coder/bifrost/pkg/telemetry/metrics"
	"github.com/nite-coder/bifrost/pkg/tracer/accesslog"
	"github.com/nite-coder/bifrost/pkg/variable"
)

var (
	benchMetricsOnce   sync.Once
	benchMetricsTracer tracer.Tracer
)

func getBenchMetricsTracer() tracer.Tracer {
	benchMetricsOnce.Do(func() {
		benchMetricsTracer = metrics.NewTracer()
	})
	return benchMetricsTracer
}

func BenchmarkEngineProxyRequest(b *testing.B) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	b.Cleanup(upstream.Close)

	rlMW, err := ratelimit.NewMiddleware(ratelimit.Options{
		Strategy:   ratelimit.Local,
		LimitBy:    "ip:$client_ip:$http.request.path",
		Limit:      1_000_000_000,
		WindowSize: time.Minute,
	})
	require.NoError(b, err)

	svMW := setvars.NewMiddleware([]*setvars.Options{
		{
			Key:     variable.HTTPRoute,
			Value:   "/api/v1/orders",
			Default: "",
		},
		{
			Key:     "user_id",
			Value:   "$http.request.header.x-user-id",
			Default: "anon",
		},
	})

	accessTracer, err := accesslog.NewTracer(config.AccessLogOptions{
		Output: "",
		Escape: config.JSONEscape,
		Template: `{"time":"$time","client_ip":"$client_ip","server":"$server_id","route":"$route_id",` +
			`"service":"$service_id","req":"$http.request","host":"$http.request.host",` +
			`"method":"$http.request.method","path":"$http.request.path","query":"$http.request.query",` +
			`"status":$http.response.status_code,"req_size":$http.request.size,"resp_size":$http.response.size,` +
			`"dur":"$http.request.duration","up_dur":"$upstream.duration","ua":"$http.request.header.user-agent"}`,
	})
	require.NoError(b, err)
	b.Cleanup(func() { _ = accessTracer.Close() })

	metricsTracer := getBenchMetricsTracer()

	dnsResolver, err := resolver.NewResolver(resolver.Options{})
	require.NoError(b, err)

	bifrost := &Bifrost{
		resolver: dnsResolver,
		options: &config.Options{
			Servers: map[string]config.ServerOptions{
				"benchServer": {
					ID: "benchServer",
					Middlewares: []config.MiddlwareOptions{
						{Use: "sv"},
						{Use: "rl"},
					},
				},
			},
			Routes: []*config.RouteOptions{
				{
					ID:        "benchRoute",
					Paths:     []string{"/api/v1/orders"},
					ServiceID: "benchService",
				},
			},
			Services: map[string]config.ServiceOptions{
				"benchService": {
					URL: upstream.URL,
				},
			},
		},
		middlewares: map[string]app.HandlerFunc{
			"sv": svMW.ServeHTTP,
			"rl": rlMW.ServeHTTP,
		},
	}

	services, err := loadServices(bifrost)
	require.NoError(b, err)
	bifrost.services = services
	b.Cleanup(func() {
		for _, svc := range services {
			_ = svc.Close()
		}
	})

	engine, err := newEngine(bifrost, bifrost.options.Servers["benchServer"])
	require.NoError(b, err)

	c := app.NewContext(0)
	c.SetEnableTrace(true)
	ti := traceinfo.NewTraceInfo()
	ti.Stats().SetLevel(stats.LevelBase)
	c.SetTraceInfo(ti)
	c.SetClientIPFunc(func(_ *app.RequestContext) string { return "127.0.0.1" })

	bgCtx := context.Background()
	uri := "http://api.example.com/api/v1/orders?symbol=BTCUSDT"
	ua := []byte("bifrost-bench/1.0")
	uid := []byte("42")
	method := "GET"

	runOnce := func() {
		c.Request.SetMethod(method)
		c.Request.SetRequestURI(uri)
		c.Request.Header.SetProtocol("HTTP/1.1")
		c.Request.Header.SetHost("api.example.com")
		c.Request.Header.SetUserAgentBytes(ua)
		c.Request.Header.SetBytesKV([]byte("X-User-Id"), uid)

		c.GetTraceInfo().Stats().Record(stats.HTTPStart, stats.StatusInfo, "")
		ctx := metricsTracer.Start(bgCtx, c)
		ctx = accessTracer.Start(ctx, c)

		engine.ServeHTTP(ctx, c)

		c.GetTraceInfo().Stats().Record(stats.HTTPFinish, stats.StatusInfo, "")
		accessTracer.Finish(ctx, c)
		metricsTracer.Finish(ctx, c)

		c.Reset()
		c.SetEnableTrace(true)
		c.SetTraceInfo(ti)
	}
	runOnce() // warm upstream connection, route caches, and metric series

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		runOnce()
	}
}

func BenchmarkInitMiddleware(b *testing.B) {
	mw := newInitMiddleware("benchServer", nil)
	c := app.NewContext(0)
	ctx := context.Background()
	c.Request.SetMethod("GET")
	c.Request.SetRequestURI("http://api.example.com/api/v1/orders?symbol=BTCUSDT&limit=50")
	c.Request.Header.SetProtocol("HTTP/1.1")
	c.Request.Header.SetHost("api.example.com")

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		mw.ServeHTTP(ctx, c)
		c.Keys = nil
		c.SetIndex(-1)
	}
}
