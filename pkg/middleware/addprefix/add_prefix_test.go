package addprefix

import (
	"context"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nite-coder/bifrost/pkg/middleware"
	"github.com/nite-coder/bifrost/pkg/variable"
)

func TestAddPrefixMiddleware(t *testing.T) {
	_ = Init()
	h := middleware.Factory("add_prefix")

	params := map[string]any{
		"prefix": "/api/v1",
	}

	m, err := h(params)
	require.NoError(t, err)

	ctx := context.Background()

	hzCtx := app.NewContext(0)
	hzCtx.Request.SetMethod("GET")
	hzCtx.Request.URI().SetPath("/foo")
	m(ctx, hzCtx)

	assert.Equal(t, "/api/v1/foo", string(hzCtx.Request.Path()))
}

func TestAddPrefixMoreSlash(t *testing.T) {
	h := middleware.Factory("add_prefix")

	params := map[string]any{
		"prefix": "/api/v1/",
	}

	m, err := h(params)
	require.NoError(t, err)

	ctx := context.Background()

	hzCtx := app.NewContext(0)
	hzCtx.Request.SetMethod("GET")
	hzCtx.Request.URI().SetPath("/foo")
	m(ctx, hzCtx)

	assert.Equal(t, "/api/v1/foo", string(hzCtx.Request.Path()))
}

func TestAddPrefixWithDirective(t *testing.T) {
	h := middleware.Factory("add_prefix")

	params := map[string]any{
		"prefix": "/api/v1/$var.name",
	}

	m, err := h(params)
	require.NoError(t, err)

	ctx := context.Background()

	hzCtx := app.NewContext(0)
	hzCtx.Set("name", "bifrost")
	hzCtx.Request.SetMethod("GET")
	hzCtx.Request.URI().SetPath("/foo")
	m(ctx, hzCtx)

	assert.Equal(t, "/api/v1/bifrost/foo", string(hzCtx.Request.Path()))
}

func TestAddPrefix_NoPrefixAliasing(t *testing.T) {
	// Force spare capacity in prefix as Go's runtime size-class rounding can do.
	buf := make([]byte, len("/api/v1"), 32)
	copy(buf, "/api/v1")
	m := &Middleware{
		prefix: buf,
	}

	c1 := app.NewContext(0)
	c1.Request.SetMethod("GET")
	c1.Request.URI().SetPath("/aaaa")
	m.ServeHTTP(context.Background(), c1)
	assert.Equal(t, "/api/v1/aaaa", string(c1.Request.Path()))

	// Spare capacity beyond len(m.prefix) must remain untouched (no aliasing write).
	full := m.prefix[:cap(m.prefix)]
	for i := len(m.prefix); i < len(full); i++ {
		assert.Equal(t, byte(0), full[i], "m.prefix spare capacity mutated at index %d", i)
	}
}

func TestAddPrefix_Equivalence(t *testing.T) {
	tests := []struct {
		name   string
		prefix string
		path   string
		vars   map[string]any
		want   string
	}{
		{
			name:   "literal prefix",
			prefix: "/api/v1",
			path:   "/orders",
			want:   "/api/v1/orders",
		},
		{
			name:   "missing directive renders empty",
			prefix: "/api/$var.missing",
			path:   "/orders",
			want:   "/api/orders",
		},
		{
			name:   "repeated directives",
			prefix: "/$var.env/$var.env",
			path:   "/orders",
			vars:   map[string]any{"env": "prod"},
			want:   "/prod/prod/orders",
		},
		{
			name:   "prefix directives",
			prefix: "/$http.request.host$http.request.path",
			path:   "/orders",
			want:   "/api.example.com/orders/orders",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := NewMiddleware(tt.prefix)
			c := app.NewContext(0)
			c.Request.SetMethod("GET")
			c.Request.SetHost("api.example.com")
			c.Request.URI().SetPath(tt.path)
			c.Set(variable.RequestOrig, &variable.RequestOriginal{
				Host: []byte("api.example.com"),
				Path: []byte(tt.path),
			})
			for k, v := range tt.vars {
				c.Set(k, v)
			}
			m.ServeHTTP(context.Background(), c)
			assert.Equal(t, tt.want, string(c.Request.Path()))
		})
	}
}
