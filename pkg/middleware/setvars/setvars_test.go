package setvars

import (
	"context"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nite-coder/bifrost/pkg/middleware"
	"github.com/nite-coder/bifrost/pkg/variable"
)

func TestSetVarsMiddleware(t *testing.T) {
	_ = Init()
	h := middleware.Factory("setvars")

	params := []any{
		map[string]any{
			"Key":   variable.HTTPRoute,
			"Value": "/orders/{order_id}",
		},
	}

	m, err := h(params)
	require.NoError(t, err)

	ctx := context.Background()
	hzCtx := app.NewContext(0)
	hzCtx.Request.SetMethod("GET")
	hzCtx.Request.URI().SetPath("/orders/123")
	m(ctx, hzCtx)

	assert.Equal(t, "/orders/{order_id}", hzCtx.GetString(variable.HTTPRoute))
}

func TestSetVarsWithDirectivesMiddleware(t *testing.T) {
	h := middleware.Factory("setvars")

	params := []any{
		map[string]any{
			"Key":   variable.HTTPRoute,
			"Value": "/orders/{order_id}",
		},
		map[string]any{
			"Key":   "user_id",
			"Value": "$http.request.header.user_id",
		},
		map[string]any{
			"Key":     "old",
			"Value":   "$http.request.header.old",
			"Default": "default_value",
		},
	}

	m, err := h(params)
	require.NoError(t, err)

	ctx := context.Background()
	hzCtx := app.NewContext(0)
	hzCtx.Set("old", "123")
	hzCtx.Request.SetMethod("GET")
	hzCtx.Request.URI().SetPath("/orders/123")
	hzCtx.Request.Header.Set("user_id", "996")
	m(ctx, hzCtx)

	assert.Equal(t, "/orders/{order_id}", hzCtx.GetString(variable.HTTPRoute))
	assert.Equal(t, "996", variable.GetString("$var.user_id", hzCtx))
	assert.Equal(t, "default_value", variable.GetString("$var.old", hzCtx))
}

func TestSetVars_Equivalence(t *testing.T) {
	tests := []struct {
		name string
		opt  *Options
		want string
	}{
		{
			name: "literal ignores default",
			opt:  &Options{Key: "k", Value: "static", Default: "fallback"},
			want: "static",
		},
		{
			name: "empty directive uses default",
			opt:  &Options{Key: "k", Value: "u:$var.missing", Default: "anon"},
			want: "u:anon",
		},
		{
			name: "mixed empty and present directives",
			opt:  &Options{Key: "k", Value: "$var.user/$var.missing/$http.request.path", Default: "none"},
			want: "alice/none//orders",
		},
		{
			name: "repeated directives and prefix family",
			opt:  &Options{Key: "k", Value: "$http.request|$http.request.host|$http.request.host", Default: "-"},
			want: "GET /orders HTTP/1.1|api.example.com|api.example.com",
		},
		{
			name: "unknown directive gets default",
			opt:  &Options{Key: "k", Value: "x=$unknown", Default: "d"},
			want: "x=d",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := NewMiddleware([]*Options{tt.opt})
			c := app.NewContext(0)
			c.Set("user", "alice")
			c.Set(variable.RequestOrig, &variable.RequestOriginal{
				Method:   "GET",
				Protocol: "HTTP/1.1",
				Host:     []byte("api.example.com"),
				Path:     []byte("/orders"),
			})
			c.Request.URI().SetPath("/orders")

			m.ServeHTTP(context.Background(), c)
			assert.Equal(t, tt.want, c.GetString(tt.opt.Key))
		})
	}
}

func TestSetVars_ValueNotAliasedByPool(t *testing.T) {
	m := NewMiddleware([]*Options{{Key: "k", Value: "$http.request.path/suffix"}})
	c1 := app.NewContext(0)
	c1.Request.SetRequestURI("/aaaa")
	m.ServeHTTP(context.Background(), c1)
	first := c1.GetString("k")

	for range 200 {
		c2 := app.NewContext(0)
		c2.Request.SetRequestURI("/bbbb")
		m.ServeHTTP(context.Background(), c2)
	}
	assert.Equal(t, "/aaaa/suffix", first)
}
