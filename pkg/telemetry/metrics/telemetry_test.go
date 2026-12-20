package metrics

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/tracer/stats"
	"github.com/cloudwego/hertz/pkg/common/tracer/traceinfo"
	prom "github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	"github.com/nite-coder/bifrost/pkg/config"
	"github.com/nite-coder/bifrost/pkg/variable"
)

func TestTracer(t *testing.T) {
	opts := config.MetricsOptions{
		Prometheus: config.PrometheusOptions{
			Enabled: true,
		},
	}
	provider, err := NewProvider(context.Background(), opts)
	require.NoError(t, err)
	defer provider.Shutdown(context.Background())

	promOpts := []Option{}
	promOpts = append(promOpts, WithHistogramBuckets(defaultBuckets))
	promTracer := NewTracer(promOpts...)

	h := server.Default(
		server.WithHostPorts("127.0.0.1:6666"),
		server.WithTracer(promTracer),
	)

	// Use the provider with the middleware to enable OTel metrics in the /metrics endpoint
	h.Use(NewMetricMiddleware("/metrics", provider).ServeHTTP)

	h.GET("/test_get", func(_ context.Context, ctx *app.RequestContext) {
		ctx.String(200, "hello get")
	})

	h.POST("/test_post", func(_ context.Context, c *app.RequestContext) {
		c.Set(variable.GRPCStatusCode, codes.OK)
		c.String(200, "hello post")
	})

	// Record a custom OTel metric
	meter := provider.MeterProvider().Meter("test-meter")
	counter, err := meter.Int64Counter("otel_custom_counter")
	require.NoError(t, err)
	counter.Add(context.Background(), 5)

	go h.Spin()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
		defer cancel()
		_ = h.Shutdown(ctx)
	}()

	assert.Eventually(t, func() bool {
		conn, e := net.DialTimeout("tcp", "127.0.0.1:6666", 100*time.Millisecond)
		if e == nil {
			_ = conn.Close()
			return true
		}
		return false
	}, 5*time.Second, 100*time.Millisecond, "Server failed to start")

	for range 10 {
		resp, e := http.Get("http://127.0.0.1:6666/test_get")
		require.NoError(t, e)
		if resp != nil {
			_ = resp.Body.Close()
		}
		resp, e = http.Post("http://127.0.0.1:6666/test_post", "application/json", strings.NewReader(""))
		require.NoError(t, e)
		if resp != nil {
			_ = resp.Body.Close()
		}
	}

	// Record at least one value to make the lazy Prometheus vectors non-empty so they appear in scrape output
	HTTPServerOpenConnections.WithLabelValues("apiv1").Set(1)
	HTTPServiceOpenConnections.WithLabelValues("service1", "127.0.0.1:80").Set(1)
	AIRequestTTFB.WithLabelValues("gpt-4o", "openai/gpt-4o").Observe(0.1)
	AIRequestDuration.WithLabelValues("gpt-4o", "openai/gpt-4o").Observe(0.5)
	AIGenerationTPS.WithLabelValues("gpt-4o", "openai/gpt-4o").Observe(50.0)
	AIInputTokens.WithLabelValues("gpt-4o", "openai/gpt-4o").Inc()
	AIInputCachedTokens.WithLabelValues("gpt-4o", "openai/gpt-4o").Inc()
	AIOutputTokens.WithLabelValues("gpt-4o", "openai/gpt-4o").Inc()
	AIOutputReasoningTokens.WithLabelValues("gpt-4o", "openai/gpt-4o").Inc()
	AITotalTokens.WithLabelValues("gpt-4o", "openai/gpt-4o").Inc()

	var metricsResStr string
	require.Eventually(t, func() bool {
		metricsRes, e := http.Get("http://127.0.0.1:6666/metrics")
		if e != nil {
			return false
		}
		defer func() { _ = metricsRes.Body.Close() }()
		if metricsRes.StatusCode != http.StatusOK {
			return false
		}
		metricsResBytes, e := io.ReadAll(metricsRes.Body)
		if e != nil {
			return false
		}
		metricsResStr = string(metricsResBytes)
		// Wait until Hertz finishes post-response tracer.Finish for all 10 GET and 10 POST requests.
		return strings.Contains(
			metricsResStr,
			`http_bifrost_request_duration_count{method="GET",path="/test_get",route_id="unknown",server_id="unknown",service_id="unknown",status_code="200"} 10`,
		) && strings.Contains(
			metricsResStr,
			`http_bifrost_request_duration_count{method="POST",path="/test_post",route_id="unknown",server_id="unknown",service_id="unknown",status_code="200"} 10`,
		)
	}, 5*time.Second, 10*time.Millisecond)

	// Verify server tracer HTTP request and duration metrics
	assert.Contains(
		t,
		metricsResStr,
		`http_server_requests_total{grpc_status_code="",method="GET",path="/test_get",route_id="unknown",server_id="unknown",service_id="unknown",status_code="200"} 10`,
	)
	assert.Contains(
		t,
		metricsResStr,
		`http_server_requests_total{grpc_status_code="OK",method="POST",path="/test_post",route_id="unknown",server_id="unknown",service_id="unknown",status_code="200"} 10`,
	)
	assert.Contains(
		t,
		metricsResStr,
		`http_bifrost_request_duration_bucket{method="GET",path="/test_get",route_id="unknown",server_id="unknown",service_id="unknown",status_code="200",le="+Inf"} 10`,
	)
	assert.Contains(
		t,
		metricsResStr,
		`http_bifrost_request_duration_bucket{method="POST",path="/test_post",route_id="unknown",server_id="unknown",service_id="unknown",status_code="200",le="+Inf"} 10`,
	)
	assert.Contains(
		t,
		metricsResStr,
		`http_bifrost_request_duration_count{method="GET",path="/test_get",route_id="unknown",server_id="unknown",service_id="unknown",status_code="200"} 10`,
	)
	assert.Contains(
		t,
		metricsResStr,
		`http_bifrost_request_duration_count{method="POST",path="/test_post",route_id="unknown",server_id="unknown",service_id="unknown",status_code="200"} 10`,
	)
	assert.Contains(
		t,
		metricsResStr,
		`http_server_request_duration_count{method="GET",path="/test_get",route_id="unknown",server_id="unknown",service_id="unknown",status_code="200"} 10`,
	)
	assert.Contains(
		t,
		metricsResStr,
		`http_server_request_duration_count{method="POST",path="/test_post",route_id="unknown",server_id="unknown",service_id="unknown",status_code="200"} 10`,
	)

	// Verify custom OTel metric (converted to Prometheus format)
	// OTel metrics might have scope labels
	assert.Contains(t, metricsResStr, `otel_custom_counter_total{otel_scope_name="test-meter"`)

	// Verify new consolidated metrics are registered and outputted (at least headers/definitions)
	assert.Contains(t, metricsResStr, `bifrost_ai_request_ttfb_seconds`)
	assert.Contains(t, metricsResStr, `bifrost_ai_request_duration_seconds`)
	assert.Contains(t, metricsResStr, `bifrost_ai_generation_tps`)
	assert.Contains(t, metricsResStr, `bifrost_ai_input_tokens_total`)
	assert.Contains(t, metricsResStr, `bifrost_ai_input_cached_tokens_total`)
	assert.Contains(t, metricsResStr, `bifrost_ai_output_tokens_total`)
	assert.Contains(t, metricsResStr, `bifrost_ai_output_reasoning_tokens_total`)
	assert.Contains(t, metricsResStr, `bifrost_ai_total_tokens_total`)
	assert.Contains(t, metricsResStr, `http_server_open_connections`)
	assert.Contains(t, metricsResStr, `http_service_open_connections`)
}

func gatherMetricLabels(t *testing.T, reg *prom.Registry, metricName string) []map[string]string {
	t.Helper()
	fams, err := reg.Gather()
	require.NoError(t, err)
	var out []map[string]string
	for _, fam := range fams {
		if fam.GetName() != metricName {
			continue
		}
		for _, m := range fam.GetMetric() {
			lm := make(map[string]string, len(m.GetLabel()))
			for _, lp := range m.GetLabel() {
				lm[lp.GetName()] = lp.GetValue()
			}
			out = append(out, lm)
		}
	}
	return out
}

func newIsolatedServerTracer(t *testing.T) (*serverTracer, *prom.Registry) {
	t.Helper()
	tr := newBenchServerTracer()
	reg := prom.NewRegistry()
	reg.MustRegister(
		tr.httpServerRequestBodySize,
		tr.httpServerResponseBodySize,
		tr.httpServerRequests,
		tr.httpServerActiveRequests,
		tr.httpServerRequestDuration,
		tr.httpBifrostRequestDuration,
	)
	return tr, reg
}

func TestServerTracer_Equivalence(t *testing.T) {
	tests := []struct {
		name           string
		setup          func(c *app.RequestContext)
		wantReqLabels  map[string]string
		wantSizeServer string
		wantFinished   bool
	}{
		{
			name: "routed with distinct labels and codes.OK",
			setup: func(c *app.RequestContext) {
				c.Response.SetStatusCode(201)
				c.Set(variable.RequestOrig, &variable.RequestOriginal{
					ServerID: "server-beta",
					Method:   "POST",
					Path:     []byte("/orders/123"),
				})
				c.Set(variable.BifrostRoute, &variable.RequestRoute{
					RouteID:   "route-alpha",
					Route:     "/orders/{id}",
					ServiceID: "service-gamma",
				})
				c.Set(variable.GRPCStatusCode, codes.OK)
			},
			wantReqLabels: map[string]string{
				"method":           "POST",
				"path":             "/orders/{id}",
				"status_code":      "201",
				"grpc_status_code": "OK",
				"server_id":        "server-beta",
				"route_id":         "route-alpha",
				"service_id":       "service-gamma",
			},
			wantSizeServer: "server-beta",
			wantFinished:   true,
		},
		{
			name: "empty server_id uses unknown for common labels and empty for body size",
			setup: func(c *app.RequestContext) {
				c.Request.SetMethod("GET")
				c.Request.URI().SetPath("/fallback")
				c.Response.SetStatusCode(404)
			},
			wantReqLabels: map[string]string{
				"method":           "GET",
				"path":             "/fallback",
				"status_code":      "404",
				"grpc_status_code": "",
				"server_id":        "unknown",
				"route_id":         "unknown",
				"service_id":       "unknown",
			},
			wantSizeServer: "",
			wantFinished:   true,
		},
		{
			name: "dynamic service_id and non-cached status code 999 and fallback method",
			setup: func(c *app.RequestContext) {
				c.Response.SetStatusCode(999)
				c.Set("dyn_svc", "dyn-backend")
				c.Set(variable.RequestOrig, &variable.RequestOriginal{
					ServerID: "gw",
					Path:     []byte("/dyn"),
				})
				c.Set(variable.BifrostRoute, &variable.RequestRoute{
					RouteID:   "r1",
					ServiceID: "$var.dyn_svc",
				})
				c.Set(variable.GRPCStatusCode, "CUSTOM")
			},
			wantReqLabels: map[string]string{
				"method":           "GET",
				"path":             "/dyn",
				"status_code":      "999",
				"grpc_status_code": "CUSTOM",
				"server_id":        "gw",
				"route_id":         "r1",
				"service_id":       "dyn-backend",
			},
			wantSizeServer: "gw",
			wantFinished:   true,
		},
		{
			name: "missing HTTPStart skips recording and does not decrement active gauge",
			setup: func(c *app.RequestContext) {
				ti := traceinfo.NewTraceInfo()
				ti.Stats().SetLevel(stats.LevelBase)
				ti.Stats().Record(stats.HTTPFinish, stats.StatusInfo, "")
				c.SetTraceInfo(ti)
			},
			wantFinished: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr, reg := newIsolatedServerTracer(t)
			c := app.NewContext(0)
			ti := traceinfo.NewTraceInfo()
			ti.Stats().SetLevel(stats.LevelBase)
			ti.Stats().SetRecvSize(10)
			ti.Stats().SetSendSize(20)
			ti.Stats().Record(stats.HTTPStart, stats.StatusInfo, "")
			ti.Stats().Record(stats.HTTPFinish, stats.StatusInfo, "")
			c.SetTraceInfo(ti)

			tr.httpServerActiveRequests.Set(1)
			tt.setup(c)
			tr.Finish(context.Background(), c)

			var m dto.Metric
			require.NoError(t, tr.httpServerActiveRequests.Write(&m))

			if !tt.wantFinished {
				assert.InDelta(t, float64(1), m.GetGauge().GetValue(), 0)
				assert.Empty(t, gatherMetricLabels(t, reg, "bench_reqs_total"))
				return
			}

			assert.InDelta(t, float64(0), m.GetGauge().GetValue(), 0)
			reqLabels := gatherMetricLabels(t, reg, "bench_reqs_total")
			require.Len(t, reqLabels, 1)
			assert.Equal(t, tt.wantReqLabels, reqLabels[0])

			wantDurLabels := map[string]string{
				"method":      tt.wantReqLabels["method"],
				"path":        tt.wantReqLabels["path"],
				"status_code": tt.wantReqLabels["status_code"],
				"server_id":   tt.wantReqLabels["server_id"],
				"route_id":    tt.wantReqLabels["route_id"],
				"service_id":  tt.wantReqLabels["service_id"],
			}
			reqDurLabels := gatherMetricLabels(t, reg, "bench_req_dur")
			require.Len(t, reqDurLabels, 1)
			assert.Equal(t, wantDurLabels, reqDurLabels[0])

			bifrostDurLabels := gatherMetricLabels(t, reg, "bench_bifrost_dur")
			require.Len(t, bifrostDurLabels, 1)
			assert.Equal(t, wantDurLabels, bifrostDurLabels[0])

			sizeLabels := gatherMetricLabels(t, reg, "bench_req_body_size_total")
			require.Len(t, sizeLabels, 1)
			assert.Equal(t, tt.wantSizeServer, sizeLabels[0]["server_id"])

			respSizeLabels := gatherMetricLabels(t, reg, "bench_resp_body_size_total")
			require.Len(t, respSizeLabels, 1)
			assert.Equal(t, tt.wantSizeServer, respSizeLabels[0]["server_id"])
		})
	}
}

func TestServerTracer_BufferReuseRace(t *testing.T) {
	tr, reg := newIsolatedServerTracer(t)

	pathBuf := []byte("/ephemeral/path")
	c := app.NewContext(0)
	c.Request.SetMethod("GET")
	c.Response.SetStatusCode(200)
	c.Set(variable.RequestOrig, &variable.RequestOriginal{
		ServerID: "apiv1",
		Method:   "GET",
		Path:     pathBuf,
	})
	ti := traceinfo.NewTraceInfo()
	ti.Stats().SetLevel(stats.LevelBase)
	ti.Stats().Record(stats.HTTPStart, stats.StatusInfo, "")
	ti.Stats().Record(stats.HTTPFinish, stats.StatusInfo, "")
	c.SetTraceInfo(ti)

	tr.Finish(context.Background(), c)
	for i := range pathBuf {
		pathBuf[i] = 'X'
	}

	labels := gatherMetricLabels(t, reg, "bench_reqs_total")
	require.Len(t, labels, 1)
	assert.Equal(t, "/ephemeral/path", labels[0]["path"])

	// Concurrent Finish calls hitting existing and new series under -race.
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			cc := app.NewContext(0)
			cc.Request.SetMethod("GET")
			cc.Response.SetStatusCode(200)
			p := []byte("/worker")
			if id%2 == 0 {
				p = []byte("/ephemeral/path")
			}
			cc.Set(variable.RequestOrig, &variable.RequestOriginal{
				ServerID: "apiv1",
				Method:   "GET",
				Path:     p,
			})
			tti := traceinfo.NewTraceInfo()
			tti.Stats().SetLevel(stats.LevelBase)
			tti.Stats().Record(stats.HTTPStart, stats.StatusInfo, "")
			tti.Stats().Record(stats.HTTPFinish, stats.StatusInfo, "")
			cc.SetTraceInfo(tti)
			for range 50 {
				tr.Finish(context.Background(), cc)
			}
		}(g)
	}
	wg.Wait()

	allLabels := gatherMetricLabels(t, reg, "bench_reqs_total")
	assert.Len(t, allLabels, 2)
}
