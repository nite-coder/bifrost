package metrics

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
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

	// Verify legacy tracer metrics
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
