package accesslog

import (
	"context"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/tracer/stats"
	"github.com/cloudwego/hertz/pkg/common/tracer/traceinfo"
	"github.com/stretchr/testify/require"

	"github.com/nite-coder/bifrost/pkg/config"
	"github.com/nite-coder/bifrost/pkg/variable"
)

func BenchmarkTracerFinish(b *testing.B) {
	opts := config.AccessLogOptions{
		Output: "",
		Escape: config.JSONEscape,
		Template: `{"time":"$time","client_ip":"$client_ip","server":"$server_id","route":"$route_id",` +
			`"service":"$service_id","req":"$http.request","host":"$http.request.host",` +
			`"method":"$http.request.method","path":"$http.request.path","query":"$http.request.query",` +
			`"body":"$http.request.body","status":$http.response.status_code,"req_size":$http.request.size,` +
			`"resp_size":$http.response.size,"dur":"$http.request.duration","up_dur":"$upstream.duration",` +
			`"ua":"$http.request.header.user-agent"}`,
	}
	tr, err := NewTracer(opts)
	require.NoError(b, err)
	b.Cleanup(func() { _ = tr.Close() })

	c := app.NewContext(0)
	c.SetClientIPFunc(func(_ *app.RequestContext) string { return "10.0.0.1" })
	c.Request.SetMethod("POST")
	c.Request.SetRequestURI("http://api.example.com/api/v1/orders?symbol=BTCUSDT")
	c.Request.Header.SetProtocol("HTTP/1.1")
	c.Request.Header.SetHost("api.example.com")
	c.Request.Header.Set("User-Agent", "bifrost-bench/1.0")
	c.Request.SetBody([]byte(`{"symbol":"BTCUSDT","side":"BUY","qty":"1.5"}`))
	c.Response.SetStatusCode(200)
	c.Set(variable.RequestOrig, &variable.RequestOriginal{
		ServerID: "apiv1",
		Method:   "POST",
		Protocol: "HTTP/1.1",
		Scheme:   []byte("https"),
		Host:     []byte("api.example.com"),
		Path:     []byte("/api/v1/orders"),
		Query:    []byte("symbol=BTCUSDT"),
	})
	c.Set(variable.BifrostRoute, &variable.RequestRoute{
		RouteID:   "orders",
		Route:     "/api/v1/orders",
		ServiceID: "spot",
	})
	c.Set(variable.UpstreamDuration, 12*time.Millisecond)
	ti := traceinfo.NewTraceInfo()
	ti.Stats().SetLevel(stats.LevelBase)
	ti.Stats().SetRecvSize(256)
	ti.Stats().SetSendSize(512)
	ti.Stats().Record(stats.HTTPStart, stats.StatusInfo, "")
	ti.Stats().Record(stats.HTTPFinish, stats.StatusInfo, "")
	c.SetTraceInfo(ti)

	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		tr.Finish(ctx, c)
	}
}
