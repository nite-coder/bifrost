package metrics

import (
	"context"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/tracer/stats"
	"github.com/cloudwego/hertz/pkg/common/tracer/traceinfo"
	prom "github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc/codes"

	"github.com/nite-coder/bifrost/pkg/variable"
)

func newBenchServerTracer() *serverTracer {
	return &serverTracer{
		httpServerRequestBodySize: prom.NewCounterVec(
			prom.CounterOpts{Name: "bench_req_body_size", Help: "bench"},
			[]string{labelServerID},
		),
		httpServerResponseBodySize: prom.NewCounterVec(
			prom.CounterOpts{Name: "bench_resp_body_size", Help: "bench"},
			[]string{labelServerID},
		),
		httpServerRequests: prom.NewCounterVec(
			prom.CounterOpts{Name: "bench_reqs", Help: "bench"},
			[]string{
				labelMethod,
				labelPath,
				labelStatusCode,
				labelGRPCStatusCode,
				labelServerID,
				labelRouteID,
				labelServiceID,
			},
		),
		httpServerActiveRequests: prom.NewGauge(
			prom.GaugeOpts{Name: "bench_active", Help: "bench"},
		),
		httpServerRequestDuration: prom.NewHistogramVec(
			prom.HistogramOpts{Name: "bench_req_dur", Help: "bench", Buckets: defaultBuckets},
			[]string{labelMethod, labelPath, labelStatusCode, labelServerID, labelRouteID, labelServiceID},
		),
		httpBifrostRequestDuration: prom.NewHistogramVec(
			prom.HistogramOpts{Name: "bench_bifrost_dur", Help: "bench", Buckets: defaultBuckets},
			[]string{labelMethod, labelPath, labelStatusCode, labelServerID, labelRouteID, labelServiceID},
		),
	}
}

func newBenchMetricsContext(withRoute bool, withGRPC bool) *app.RequestContext {
	c := app.NewContext(0)
	c.Request.SetMethod("GET")
	c.Request.SetRequestURI("http://api.example.com/api/v1/orders?symbol=BTCUSDT")
	c.Request.Header.SetProtocol("HTTP/1.1")
	c.Response.SetStatusCode(200)
	c.Set(variable.RequestOrig, &variable.RequestOriginal{
		ServerID: "apiv1",
		Method:   "GET",
		Protocol: "HTTP/1.1",
		Scheme:   []byte("https"),
		Host:     []byte("api.example.com"),
		Path:     []byte("/api/v1/orders"),
		Query:    []byte("symbol=BTCUSDT"),
	})
	if withRoute {
		c.Set(variable.BifrostRoute, &variable.RequestRoute{
			RouteID:   "orders",
			Route:     "/api/v1/orders",
			ServiceID: "spot",
		})
	} else {
		c.Set(variable.BifrostRoute, &variable.RequestRoute{
			RouteID:   "orders",
			ServiceID: "spot",
		})
	}
	if withGRPC {
		c.Set(variable.GRPCStatusCode, codes.OK)
	}
	c.Set(variable.UpstreamDuration, 5*time.Millisecond)
	ti := traceinfo.NewTraceInfo()
	ti.Stats().SetLevel(stats.LevelBase)
	ti.Stats().SetRecvSize(256)
	ti.Stats().SetSendSize(512)
	ti.Stats().Record(stats.HTTPStart, stats.StatusInfo, "")
	ti.Stats().Record(stats.HTTPFinish, stats.StatusInfo, "")
	c.SetTraceInfo(ti)
	return c
}

func BenchmarkServerTracerFinish(b *testing.B) {
	ctx := context.Background()

	b.Run("Routed", func(b *testing.B) {
		tr := newBenchServerTracer()
		c := newBenchMetricsContext(true, false)
		tr.Finish(ctx, c) // warm series

		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			tr.Finish(ctx, c)
		}
	})

	b.Run("FallbackPathAndGRPC", func(b *testing.B) {
		tr := newBenchServerTracer()
		c := newBenchMetricsContext(false, true)
		tr.Finish(ctx, c) // warm series

		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			tr.Finish(ctx, c)
		}
	})
}
