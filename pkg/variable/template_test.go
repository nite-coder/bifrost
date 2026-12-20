package variable

import (
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/tracer/stats"
	"github.com/cloudwego/hertz/pkg/common/tracer/traceinfo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTemplate_Equivalence(t *testing.T) {
	t.Setenv("TEST_TMPL_ENV", "envval")

	newCtx := func() *app.RequestContext {
		c := app.NewContext(0)
		c.SetClientIPFunc(func(_ *app.RequestContext) string { return "10.0.0.1" })
		c.Request.SetMethod("POST")
		c.Request.SetRequestURI("http://api.example.com/v1/orders?symbol=BTCUSDT")
		c.Request.Header.SetProtocol("HTTP/1.1")
		c.Request.Header.SetHost("api.example.com")
		c.Request.Header.Set("X-Self", "$http.request.host")
		c.Request.Header.Set("X-User", "alice")
		c.Set(RequestOrig, &RequestOriginal{
			ServerID: "apiv1",
			Method:   "POST",
			Protocol: "HTTP/1.1",
			Scheme:   []byte("https"),
			Host:     []byte("api.example.com"),
			Path:     []byte("/v1/orders"),
			Query:    []byte("symbol=BTCUSDT"),
		})
		c.Set(BifrostRoute, &RequestRoute{
			RouteID:   "orders",
			Route:     "/v1/orders",
			ServiceID: "spot",
		})
		c.Set("name", "bifrost")
		return c
	}

	tests := []struct {
		name    string
		tmpl    string
		want    string
		hasDirs bool
		nilCtx  bool
	}{
		{
			name:    "empty template",
			tmpl:    "",
			want:    "",
			hasDirs: false,
		},
		{
			name:    "literal only",
			tmpl:    "/api/v1/static",
			want:    "/api/v1/static",
			hasDirs: false,
		},
		{
			name:    "lone dollar",
			tmpl:    "price=$ end",
			want:    "price=$ end",
			hasDirs: false,
		},
		{
			name:    "double dollar prefix",
			tmpl:    "$$var.name",
			want:    "$bifrost",
			hasDirs: true,
		},
		{
			name:    "trailing dot is literal",
			tmpl:    "$var.name.",
			want:    "bifrost.",
			hasDirs: true,
		},
		{
			name:    "prefix directives do not collide",
			tmpl:    "req=$http.request host=$http.request.host path=$http.request.path uri=$http.request.uri",
			want:    "req=POST /v1/orders?symbol=BTCUSDT HTTP/1.1 host=api.example.com path=/v1/orders uri=/v1/orders?symbol=BTCUSDT",
			hasDirs: true,
		},
		{
			name:    "repeated directives",
			tmpl:    "$http.request.host|$http.request.host|$var.name",
			want:    "api.example.com|api.example.com|bifrost",
			hasDirs: true,
		},
		{
			name:    "unknown directive renders empty",
			tmpl:    "a=$does.not.exist b=$var.name c=$also_missing",
			want:    "a= b=bifrost c=",
			hasDirs: true,
		},
		{
			name:    "directive value containing another directive is not rescanned",
			tmpl:    "x=$http.request.header.x-self y=$http.request.host",
			want:    "x=$http.request.host y=api.example.com",
			hasDirs: true,
		},
		{
			name:    "header and env directives",
			tmpl:    "$http.request.header.x-user:$env.TEST_TMPL_ENV",
			want:    "alice:envval",
			hasDirs: true,
		},
		{
			name:    "nil context still expands env",
			tmpl:    "h=$http.request.host e=$env.TEST_TMPL_ENV",
			want:    "h= e=envval",
			hasDirs: true,
			nilCtx:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpl := ParseTemplate(tt.tmpl)
			assert.Equal(t, tt.hasDirs, tmpl.HasDirectives())

			var c *app.RequestContext
			if !tt.nilCtx {
				c = newCtx()
			}
			got := string(tmpl.Append(nil, c))
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestTemplate_AppendFunc(t *testing.T) {
	tmpl := ParseTemplate("a=$var.empty b=$var.present c=$http.request.path")
	c := app.NewContext(0)
	c.Set("present", "ok")
	c.Request.URI().SetPath("/items")

	got := tmpl.AppendFunc(nil, c, func(dst []byte, key string, ctx *app.RequestContext) ([]byte, bool) {
		if key == "$var.empty" {
			start := len(dst)
			dst = AppendString(dst, key, ctx)
			if len(dst) == start {
				dst = append(dst, "fallback"...)
			}
			return dst, true
		}
		return dst, false
	})
	assert.Equal(t, "a=fallback b=ok c=/items", string(got))
}

func TestAppendString_EqualsGetString(t *testing.T) {
	t.Setenv("TEST_EQ_ENV", "env-value")

	populatedCtx := func() *app.RequestContext {
		c := app.NewContext(0)
		c.SetClientIPFunc(func(_ *app.RequestContext) string { return "192.0.2.1" })
		c.Request.SetMethod("POST")
		c.Request.SetRequestURI("https://api.example.com/orders?id=42&side=buy")
		c.Request.Header.SetProtocol("HTTP/1.1")
		c.Request.Header.SetHost("api.example.com")
		c.Request.Header.Set("X-Req-Header", "req-h")
		c.Request.SetCookie("sid", "cookie-val")
		c.Request.SetBody([]byte(`{"user":"alice"}`))
		c.Response.Header.Set("X-Resp-Header", "resp-h")
		c.Response.SetBody([]byte(`{"status":"filled"}`))
		c.Set(RequestOrig, &RequestOriginal{
			ServerID: "apiv1",
			Method:   "POST",
			Protocol: "HTTP/1.1",
			Scheme:   []byte("https"),
			Host:     []byte("api.example.com"),
			Path:     []byte("/orders"),
			Query:    []byte("id=42&side=buy"),
		})
		c.Set(BifrostRoute, &RequestRoute{
			RouteID:   "route-orders",
			Route:     "/orders",
			ServiceID: "svc-orders",
			Tags:      []string{"t1", "t2"},
		})
		c.Set("custom_var", "custom-val")
		c.Set(UpstreamID, "up-1")
		c.Set(UpstreamRequestHost, "10.0.0.2:8080")
		c.Set(UpstreamResponoseStatusCode, 201)
		c.Set(UpstreamDuration, 1234*time.Microsecond)
		c.Set(TraceID, "trace-1")
		c.Set(ErrorType, "ERR")
		c.Set(ErrorMessage, "boom")
		c.Set(GRPCStatusCode, "OK")
		c.Set(GRPCMessage, "done")
		c.Set(Model, "gpt-4o")
		c.Set(ModelID, "openai/gpt-4o")
		c.Set(InputTokens, 10)
		c.Set(OutputTokens, 20)
		c.Set(InputCachedTokens, 3)
		c.Set(TotalTokens, 30)
		c.Set(InputCost, 0.1)
		c.Set(OutputCost, 0.2)
		c.Set(TotalCost, 0.3)

		ti := traceinfo.NewTraceInfo()
		ti.Stats().SetLevel(stats.LevelBase)
		ti.Stats().SetRecvSize(128)
		ti.Stats().SetSendSize(256)
		ti.Stats().Record(stats.HTTPStart, stats.StatusInfo, "")
		ti.Stats().Record(stats.HTTPFinish, stats.StatusInfo, "")
		c.SetTraceInfo(ti)
		return c
	}

	emptyCtx := func() *app.RequestContext {
		return app.NewContext(0)
	}

	noQueryCtx := func() *app.RequestContext {
		c := app.NewContext(0)
		c.Request.SetMethod("GET")
		c.Request.SetRequestURI("http://api.example.com/health")
		c.Request.Header.SetProtocol("HTTP/1.1")
		c.Set(RequestOrig, &RequestOriginal{
			ServerID: "apiv1",
			Method:   "GET",
			Protocol: "HTTP/1.1",
			Scheme:   []byte("http"),
			Host:     []byte("api.example.com"),
			Path:     []byte("/health"),
		})
		return c
	}

	allKeys := make([]string, 0, len(directives)+12)
	for k := range directives {
		allKeys = append(allKeys, k)
	}
	allKeys = append(allKeys,
		"$var.custom_var",
		"$var.missing",
		"$env.TEST_EQ_ENV",
		"$env.TEST_EQ_MISSING",
		"$http.request.header.x-req-header",
		"$http.request.header.",
		"$http.response.header.x-resp-header",
		"$http.response.header.",
		"$http.request.query.id",
		"$http.request.query.",
		"$http.request.cookie.sid",
		"$http.request.cookie.",
		"$http.request.body.json.user",
		"$http.request.body.json.",
		"$http.response.body.json.status",
		"$http.response.body.json.",
		"$unknown.directive",
		" $http.request.host ",
		"not-a-directive",
		"",
	)

	contexts := []struct {
		name string
		ctx  func() *app.RequestContext
	}{
		{name: "populated", ctx: populatedCtx},
		{name: "empty", ctx: emptyCtx},
		{name: "no_query", ctx: noQueryCtx},
		{name: "wrong_type_request_orig", ctx: func() *app.RequestContext {
			c := app.NewContext(0)
			c.Request.SetRequestURI("/fallback/path?z=1")
			c.Set(RequestOrig, "not-a-struct")
			return c
		}},
		{name: "nil", ctx: func() *app.RequestContext { return nil }},
	}

	for _, tc := range contexts {
		t.Run(tc.name, func(t *testing.T) {
			c := tc.ctx()
			for _, key := range allKeys {
				if key == Time {
					// Time falls back to wall-clock timecache.Now(); strip monotonic suffix and parse.
					got := string(AppendString(nil, key, c))
					want := GetString(key, c)
					if tc.name == "nil" {
						assert.Equal(t, want, got, "key=%s", key)
						continue
					}
					gotBase, _, _ := strings.Cut(got, " m=")
					wantBase, _, _ := strings.Cut(want, " m=")
					gotT, err := time.Parse("2006-01-02 15:04:05.999999999 -0700 MST", gotBase)
					require.NoError(t, err, "key=%s got=%q", key, got)
					wantT, err := time.Parse("2006-01-02 15:04:05.999999999 -0700 MST", wantBase)
					require.NoError(t, err, "key=%s want=%q", key, want)
					assert.WithinDuration(t, wantT, gotT, time.Second, "key=%s", key)
					continue
				}
				if key == HTTPFinish {
					got := string(AppendString(nil, key, c))
					want := GetString(key, c)
					if tc.name == "populated" {
						assert.Equal(t, want, got, "key=%s", key)
					} else {
						assert.Len(t, got, len(want), "key=%s", key)
					}
					continue
				}
				got := string(AppendString(nil, key, c))
				want := GetString(key, c)
				assert.Equal(t, want, got, "key=%s", key)
			}
		})
	}
}

func TestUpstreamDuration_Literal(t *testing.T) {
	tests := []struct {
		name string
		dur  time.Duration
		want string
	}{
		{name: "zero", dur: 0, want: "0"},
		{name: "sub-millisecond", dur: 1500 * time.Microsecond, want: "0.0015"},
		{name: "microsecond precision", dur: 1234567 * time.Microsecond, want: "1.234567"},
		{name: "whole seconds", dur: 2 * time.Second, want: "2"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := app.NewContext(0)
			c.Set(UpstreamDuration, tt.dur)
			assert.Equal(t, tt.want, GetString(UpstreamDuration, c))
			assert.Equal(t, tt.want, string(AppendString(nil, UpstreamDuration, c)))
		})
	}
}

func TestRequestDirectives_NotAliasedByPool(t *testing.T) {
	makeCtx := func(path string) *app.RequestContext {
		c := app.NewContext(0)
		c.Request.SetMethod("GET")
		c.Request.SetRequestURI(path)
		c.Request.Header.SetProtocol("HTTP/1.1")
		c.Set(RequestOrig, &RequestOriginal{
			Method:   "GET",
			Protocol: "HTTP/1.1",
			Path:     []byte(path),
		})
		return c
	}

	t.Run("HTTPRequest", func(t *testing.T) {
		first := GetString(HTTPRequest, makeCtx("/aaaa"))
		for range 200 {
			_ = GetString(HTTPRequest, makeCtx("/bbbb"))
		}
		assert.Equal(t, "GET /aaaa HTTP/1.1", first)
	})

	t.Run("HTTPRequestURI", func(t *testing.T) {
		first := GetString(HTTPRequestURI, makeCtx("/aaaa?q=1"))
		for range 200 {
			_ = GetString(HTTPRequestURI, makeCtx("/bbbb?q=1"))
		}
		assert.Equal(t, "/aaaa?q=1", first)
	})
}
