package setvars

import (
	"context"
	"errors"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/valyala/bytebufferpool"

	"github.com/nite-coder/bifrost/pkg/middleware"
	"github.com/nite-coder/bifrost/pkg/variable"
)

// Init registers the setvars middleware.
func Init() error {
	return middleware.Register([]string{"setvars"}, func(options []*Options) (app.HandlerFunc, error) {
		if len(options) == 0 {
			return nil, errors.New("setvars middleware params is invalid")
		}

		for _, opt := range options {
			if opt.Key == "" {
				return nil, errors.New("key cannot be empty in setvars middleware parameters")
			}
		}

		m := NewMiddleware(options)
		return m.ServeHTTP, nil
	})
}

// Options defines the key-value pairs to be set in the request context.
type Options struct {
	Key     string
	Value   string
	Default string

	tmpl *variable.Template
}

// Middlware is a middleware that sets variables in the request context.
type Middlware struct {
	options []*Options
}

// NewMiddleware creates a new SetVarsMiddlware instance.
func NewMiddleware(options []*Options) *Middlware {
	for _, v := range options {
		if v.Key == "" {
			continue
		}

		v.tmpl = variable.ParseTemplate(v.Value)
	}

	return &Middlware{
		options: options,
	}
}

func (m *Middlware) ServeHTTP(_ context.Context, c *app.RequestContext) {
	for _, varinfo := range m.options {
		if !varinfo.tmpl.HasDirectives() {
			c.Set(varinfo.Key, varinfo.Value)
			continue
		}

		buf := bytebufferpool.Get()
		buf.B = varinfo.tmpl.AppendFunc(buf.B, c, func(dst []byte, key string, ctx *app.RequestContext) ([]byte, bool) {
			start := len(dst)
			dst = variable.AppendString(dst, key, ctx)
			if len(dst) == start {
				dst = append(dst, varinfo.Default...)
			}
			return dst, true
		})
		c.Set(varinfo.Key, string(buf.B))
		bytebufferpool.Put(buf)
	}
}
