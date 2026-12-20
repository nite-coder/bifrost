package variable

import (
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/tracer/stats"
	"github.com/cloudwego/hertz/pkg/common/tracer/traceinfo"
)

var benchSink string

func newBenchContext() *app.RequestContext {
	c := app.NewContext(0)
	c.SetClientIPFunc(func(_ *app.RequestContext) string { return "10.0.0.1" })
	c.Request.SetMethod("GET")
	c.Request.SetRequestURI("http://api.example.com/api/v1/orders?symbol=BTCUSDT&limit=100")
	c.Request.Header.SetProtocol("HTTP/1.1")
	c.Request.Header.SetHost("api.example.com")
	c.Request.Header.Set("User-Agent", "bifrost-bench/1.0")
	c.Set(RequestOrig, &RequestOriginal{
		ServerID: "apiv1",
		Method:   "GET",
		Protocol: "HTTP/1.1",
		Scheme:   []byte("https"),
		Host:     []byte("api.example.com"),
		Path:     []byte("/api/v1/orders"),
		Query:    []byte("symbol=BTCUSDT&limit=100"),
	})
	c.Set(BifrostRoute, &RequestRoute{
		RouteID:   "orders",
		Route:     "/api/v1/orders",
		ServiceID: "spot",
	})
	c.Set(UpstreamDuration, 12*time.Millisecond)
	c.Set(UpstreamResponoseStatusCode, 200)
	ti := traceinfo.NewTraceInfo()
	ti.Stats().SetLevel(stats.LevelBase)
	ti.Stats().SetRecvSize(256)
	ti.Stats().SetSendSize(512)
	ti.Stats().Record(stats.HTTPStart, stats.StatusInfo, "")
	ti.Stats().Record(stats.HTTPFinish, stats.StatusInfo, "")
	c.SetTraceInfo(ti)
	return c
}

func BenchmarkGetString(b *testing.B) {
	c := newBenchContext()
	keys := []string{
		HTTPRequest,
		HTTPRequestURI,
		HTTPRequestPath,
		HTTPRequestHost,
		HTTPRequestQuery,
		UpstreamRequest,
		UpstreamRequestURI,
		HTTPRequestSize,
		HTTPResponseSize,
		HTTPStart,
		HTTPFinish,
		UpstreamResponoseStatusCode,
		UpstreamDuration,
		HTTPRequestDuration,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		var s string
		for _, k := range keys {
			s = GetString(k, c)
		}
		benchSink = s
	}
}

func BenchmarkAppendString(b *testing.B) {
	c := newBenchContext()
	keys := []string{
		HTTPRequest,
		HTTPRequestURI,
		HTTPRequestPath,
		HTTPRequestHost,
		HTTPRequestQuery,
		UpstreamRequest,
		UpstreamRequestURI,
		HTTPRequestSize,
		HTTPResponseSize,
		HTTPStart,
		HTTPFinish,
		UpstreamResponoseStatusCode,
		UpstreamDuration,
		HTTPRequestDuration,
	}
	buf := make([]byte, 0, 256)

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		buf = buf[:0]
		for _, k := range keys {
			buf = AppendString(buf, k, c)
		}
	}
	_ = buf
}
