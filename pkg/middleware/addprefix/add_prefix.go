package addprefix

import (
	"context"
	"errors"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/valyala/bytebufferpool"

	"github.com/nite-coder/bifrost/pkg/middleware"
	"github.com/nite-coder/bifrost/pkg/variable"
)

// Config defines the configuration for the add_prefix middleware.
type Config struct {
	Prefix string `mapstructure:"prefix"`
}

// Init registers the add_prefix middleware.
func Init() error {
	return middleware.Register([]string{"add_prefix"}, func(cfg Config) (app.HandlerFunc, error) {
		if cfg.Prefix == "" {
			return nil, errors.New("prefix is required and must be a string")
		}

		m := NewMiddleware(cfg.Prefix)
		return m.ServeHTTP, nil
	})
}

// Middleware is a middleware that adds a prefix to the request path.
type Middleware struct {
	tmpl   *variable.Template
	prefix []byte
}

// NewMiddleware creates a new AddPrefixMiddleware instance.
func NewMiddleware(prefix string) *Middleware {
	return &Middleware{
		prefix: []byte(prefix),
		tmpl:   variable.ParseTemplate(prefix),
	}
}

func (m *Middleware) ServeHTTP(ctx context.Context, c *app.RequestContext) {
	buf := bytebufferpool.Get()
	if m.tmpl.HasDirectives() {
		buf.B = m.tmpl.Append(buf.B, c)
	} else {
		buf.B = append(buf.B, m.prefix...)
	}
	buf.B = append(buf.B, c.Request.Path()...)
	c.Request.URI().SetPathBytes(buf.B)
	bytebufferpool.Put(buf)
	c.Next(ctx)
}
