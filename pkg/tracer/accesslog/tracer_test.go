package accesslog

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/bytedance/sonic"
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/tracer/stats"
	"github.com/cloudwego/hertz/pkg/common/tracer/traceinfo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nite-coder/bifrost/pkg/config"
	"github.com/nite-coder/bifrost/pkg/variable"
)

var content = `{"label": "hello world ~"}`

func TestEscape(t *testing.T) {
	tests := []struct {
		name       string
		input      string
		escapeType config.EscapeType
		expected   string
	}{
		{"empty string", "", config.DefaultEscape, ""},
		{"default escape", "hello world", config.DefaultEscape, `hello world`},
		{"json escape", content, config.JSONEscape, `{\"label\": \"hello world ~\"}`},
		{"none escape", content, config.NoneEscape, content},
		{"invalid escape", content, " invalid", content},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			actual := string(appendEscaped(nil, []byte(tt.input), tt.escapeType))
			if actual != tt.expected {
				t.Errorf("appendEscaped(%q, %s) = %s, want %s", tt.input, tt.escapeType, actual, tt.expected)
			}
		})
	}
}

func TestAppendEscapeJSON_ControlBytes(t *testing.T) {
	input := make([]byte, 0, 0x20)
	for b := range 0x20 {
		input = append(input, byte(b))
	}
	const want = `\u0000\u0001\u0002\u0003\u0004\u0005\u0006\u0007\b\t\n\u000B\f\r\u000E\u000F` +
		`\u0010\u0011\u0012\u0013\u0014\u0015\u0016\u0017\u0018\u0019\u001A\u001B\u001C\u001D\u001E\u001F`
	got := string(appendEscapeJSON(nil, input))
	assert.Equal(t, want, got)
}

func escapeJSONSonic(comp string) string {
	b, _ := sonic.Marshal(comp)
	return string(b[1 : len(b)-1])
}

func BenchmarkEscapeJSON(b *testing.B) {
	testCases := []struct {
		name  string
		input string
	}{
		{"NoEscape", "This is a normal string without any special characters."},
		{"WithEscape", "This string has \"quotes\" and \\ backslashes and \n newlines."},
		{"AllEscape", "\"\\\n\r\t\b\f"},
		{"WithChinese", `{
			"market": "BTC_USDT",
			"base": "BTC",
			"quote": "USDT",
			"type": "limit",
			"price": "25000",
			"size": "0.0001",
			"side": "sell",
			"user_id": 1,
			"text": "hello world"
		}`},
	}

	for _, tc := range testCases {
		b.Run("Sonic_"+tc.name, func(b *testing.B) {
			for range b.N {
				escapeJSONSonic(tc.input)
			}
		})

		b.Run("Custom_"+tc.name, func(b *testing.B) {
			in := []byte(tc.input)
			for range b.N {
				_ = appendEscapeJSON(nil, in)
			}
		})
	}
}

func newCaptureTracer(t *testing.T, opts config.AccessLogOptions) (*Tracer, *bytes.Buffer) {
	t.Helper()
	tr, err := NewTracer(opts)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tr.Close() })
	var out bytes.Buffer
	tr.writer.mu.Lock()
	tr.writer.writer = bufio.NewWriter(&out)
	tr.writer.mu.Unlock()
	return tr, &out
}

func readCaptured(t *testing.T, tr *Tracer, out *bytes.Buffer) string {
	t.Helper()
	require.NoError(t, tr.writer.Flush())
	return out.String()
}

func TestPrintVariable(t *testing.T) {
	options := config.AccessLogOptions{
		Template: "aa:$error.type, time:$time, body:$http.request.body, status_code:$http.response.status_code, user_id: $var.user_id, http_start: $http.start, http_finish: $http.finish",
	}
	tr, out := newCaptureTracer(t, options)

	hzCtx := app.NewContext(0)
	info := traceinfo.NewTraceInfo()
	info.Stats().SetLevel(stats.LevelDetailed)
	info.Stats().Record(stats.HTTPStart, stats.StatusInfo, "aa")
	info.Stats().Record(stats.HTTPFinish, stats.StatusInfo, "aa")
	hzCtx.SetTraceInfo(info)

	tr.Finish(context.Background(), hzCtx)
	line := readCaptured(t, tr, out)
	assert.Contains(t, line, "aa:,")
	assert.Contains(t, line, "user_id: ,")
	assert.Contains(t, line, "status_code:200,")
	assert.NotContains(t, line, "$error.type")
	assert.NotContains(t, line, "$var.user_id")
	assert.NotContains(t, line, "$http.start")
	assert.NotContains(t, line, "$http.finish")
	assert.True(t, strings.HasSuffix(line, "\n"))
}

func TestTracer_Equivalence(t *testing.T) {
	newReqCtx := func(body string, contentType string, status int, statErr error, withStart bool) *app.RequestContext {
		c := app.NewContext(0)
		c.Request.SetMethod("POST")
		c.Request.SetRequestURI("http://api.example.com/v1/orders?sym=BTC")
		c.Request.Header.SetProtocol("HTTP/1.1")
		c.Request.Header.SetHost("api.example.com")
		if contentType != "" {
			c.Request.Header.SetContentTypeBytes([]byte(contentType))
		}
		if body != "" {
			c.Request.SetBody([]byte(body))
		}
		c.Response.SetStatusCode(status)
		c.Set(variable.RequestOrig, &variable.RequestOriginal{
			ServerID: "apiv1",
			Method:   "POST",
			Protocol: "HTTP/1.1",
			Scheme:   []byte("http"),
			Host:     []byte("api.example.com"),
			Path:     []byte("/v1/orders"),
			Query:    []byte("sym=BTC"),
		})
		c.Set(variable.BifrostRoute, &variable.RequestRoute{
			RouteID:   "orders",
			Route:     "/v1/orders",
			ServiceID: "spot",
		})
		ti := traceinfo.NewTraceInfo()
		ti.Stats().SetLevel(stats.LevelBase)
		if withStart {
			ti.Stats().Record(stats.HTTPStart, stats.StatusInfo, "")
		}
		ti.Stats().Record(stats.HTTPFinish, stats.StatusInfo, "")
		if statErr != nil {
			ti.Stats().SetError(statErr)
		}
		c.SetTraceInfo(ti)
		return c
	}

	tests := []struct {
		name string
		opts config.AccessLogOptions
		ctx  func() *app.RequestContext
		want string
	}{
		{
			name: "prefixes, repeated, unknown, missing values",
			opts: config.AccessLogOptions{
				Template: "req=$http.request host=$http.request.host host2=$http.request.host unk=$unknown err=$error.type st=$http.response.status_code",
			},
			ctx: func() *app.RequestContext {
				return newReqCtx("", "", 201, nil, true)
			},
			want: "req=POST /v1/orders?sym=BTC HTTP/1.1 host=api.example.com host2=api.example.com unk= err= st=201\n",
		},
		{
			name: "json escape all special bytes",
			opts: config.AccessLogOptions{
				Escape:   config.JSONEscape,
				Template: "body=\"$http.request.body\"",
			},
			ctx: func() *app.RequestContext {
				return newReqCtx("a\"b\\c\n\r\t\b\f\x01~", "application/json", 200, nil, true)
			},
			want: "body=\"a\\\"b\\\\c\\n\\r\\t\\b\\f\\u0001~\"\n",
		},
		{
			name: "default escape lowercase unpadded hex",
			opts: config.AccessLogOptions{
				Escape:   config.DefaultEscape,
				Template: "body=$http.request.body",
			},
			ctx: func() *app.RequestContext {
				return newReqCtx("a\"b\\c\n\x7f", "text/plain", 200, nil, true)
			},
			want: "body=a\\x22b\\x5cc\\xa\\x7f\n",
		},
		{
			name: "none escape leaves body verbatim",
			opts: config.AccessLogOptions{
				Escape:   config.NoneEscape,
				Template: "body=$http.request.body",
			},
			ctx: func() *app.RequestContext {
				return newReqCtx(`{"k":"v"}`, "application/json", 200, nil, true)
			},
			want: "body={\"k\":\"v\"}\n",
		},
		{
			name: "grpc content type omits request body",
			opts: config.AccessLogOptions{
				Escape:   config.JSONEscape,
				Template: "body=[$http.request.body] st=$http.response.status_code",
			},
			ctx: func() *app.RequestContext {
				return newReqCtx("secret-protobuf", "application/grpc", 200, nil, true)
			},
			want: "body=[] st=200\n",
		},
		{
			name: "client disconnected maps status to 499",
			opts: config.AccessLogOptions{
				Template: "st=$http.response.status_code",
			},
			ctx: func() *app.RequestContext {
				return newReqCtx("", "", 200, errors.New("client disconnected"), true)
			},
			want: "st=499\n",
		},
		{
			name: "other error keeps original status 200",
			opts: config.AccessLogOptions{
				Template: "st=$http.response.status_code",
			},
			ctx: func() *app.RequestContext {
				return newReqCtx("", "", 200, errors.New("upstream timeout"), true)
			},
			want: "st=200\n",
		},
		{
			name: "wrong type RequestOrig renders HTTPRequestPath empty",
			opts: config.AccessLogOptions{
				Template: "[$http.request.path]",
			},
			ctx: func() *app.RequestContext {
				c := app.NewContext(0)
				c.Request.SetRequestURI("/p/q?z=1")
				c.Set(variable.RequestOrig, "not-a-struct")
				ti := traceinfo.NewTraceInfo()
				ti.Stats().SetLevel(stats.LevelBase)
				ti.Stats().Record(stats.HTTPStart, stats.StatusInfo, "")
				ti.Stats().Record(stats.HTTPFinish, stats.StatusInfo, "")
				c.SetTraceInfo(ti)
				return c
			},
			want: "[]\n",
		},
		{
			name: "no HTTPStart event writes nothing",
			opts: config.AccessLogOptions{
				Template: "st=$http.response.status_code",
			},
			ctx: func() *app.RequestContext {
				return newReqCtx("", "", 200, nil, false)
			},
			want: "",
		},
		{
			name: "repeated time uses single cached timestamp",
			opts: config.AccessLogOptions{
				Template: "$time|$time",
			},
			ctx: func() *app.RequestContext {
				return newReqCtx("", "", 200, nil, true)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr, out := newCaptureTracer(t, tt.opts)
			tr.Finish(context.Background(), tt.ctx())
			got := readCaptured(t, tr, out)
			if tt.name == "repeated time uses single cached timestamp" {
				parts := strings.Split(strings.TrimSuffix(got, "\n"), "|")
				require.Len(t, parts, 2)
				assert.Equal(t, parts[0], parts[1])
				assert.NotEmpty(t, parts[0])
				return
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestTracer_BufferReuseRace(t *testing.T) {
	tr, out := newCaptureTracer(t, config.AccessLogOptions{
		Escape:   config.JSONEscape,
		Template: "$http.request.host $http.request.path $http.request.body $http.response.status_code",
	})

	hostBuf := []byte("api.example.com")
	pathBuf := []byte("/v1/orders")
	bodyBuf := []byte(`{"id":"1"}`)

	c := app.NewContext(0)
	c.Request.SetBodyRaw(bodyBuf)
	c.Response.SetStatusCode(200)
	c.Set(variable.RequestOrig, &variable.RequestOriginal{
		Host: hostBuf,
		Path: pathBuf,
	})
	ti := traceinfo.NewTraceInfo()
	ti.Stats().SetLevel(stats.LevelBase)
	ti.Stats().Record(stats.HTTPStart, stats.StatusInfo, "")
	c.SetTraceInfo(ti)

	tr.Finish(context.Background(), c)
	// Overwrite request buffers after Finish returns.
	for i := range hostBuf {
		hostBuf[i] = 'X'
	}
	for i := range pathBuf {
		pathBuf[i] = 'Y'
	}
	for i := range bodyBuf {
		bodyBuf[i] = 'Z'
	}
	assert.Equal(t, "api.example.com /v1/orders {\\\"id\\\":\\\"1\\\"} 200\n", readCaptured(t, tr, out))

	// Concurrent Finish calls share bytebufferpool safely under -race.
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			cc := app.NewContext(0)
			cc.Request.SetBody([]byte(`{"k":"v"}`))
			cc.Response.SetStatusCode(200)
			cc.Set(variable.RequestOrig, &variable.RequestOriginal{
				Host: []byte("h.test"),
				Path: []byte("/p"),
			})
			tti := traceinfo.NewTraceInfo()
			tti.Stats().SetLevel(stats.LevelBase)
			tti.Stats().Record(stats.HTTPStart, stats.StatusInfo, "")
			cc.SetTraceInfo(tti)
			for range 50 {
				tr.Finish(context.Background(), cc)
			}
		})
	}
	wg.Wait()
	lines := strings.Split(strings.TrimSuffix(readCaptured(t, tr, out), "\n"), "\n")
	require.Len(t, lines, 1+8*50)
	for _, line := range lines[1:] {
		assert.Equal(t, "h.test /p {\\\"k\\\":\\\"v\\\"} 200", line)
	}
}
