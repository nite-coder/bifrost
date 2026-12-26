package compression

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol"
	"github.com/cloudwego/hertz/pkg/protocol/http1/resp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLeavesResponseUnchanged(t *testing.T) {
	respond := func(status int, contentType string, size int) app.HandlerFunc {
		return respondWith(func(c *app.RequestContext) {
			c.SetStatusCode(status)
			c.SetContentType(contentType)
			c.Response.SetBody(jsonBody(size))
		})
	}
	withHeader := func(key, value string) app.HandlerFunc {
		return respondWith(func(c *app.RequestContext) {
			c.Data(200, "application/json", jsonBody(4096))
			c.Response.Header.Set(key, value)
		})
	}

	tests := []struct {
		name    string
		params  map[string]any
		request func(c *app.RequestContext)
		handler app.HandlerFunc
	}{
		{name: "101", handler: respond(101, "application/json", 4096)},
		{name: "204", handler: respond(204, "application/json", 4096)},
		{name: "206", handler: respond(206, "application/json", 4096)},
		{name: "empty body", handler: respond(200, "application/json", 0)},
		{
			name:    "empty body with min_length 0",
			params:  map[string]any{"min_length": 0},
			handler: respond(200, "application/json", 0),
		},
		{
			name:    "HEAD",
			request: func(c *app.RequestContext) { c.Request.SetMethod("HEAD") },
			handler: respond(200, "application/json", 4096),
		},
		{name: "Content-Encoding", handler: withHeader("Content-Encoding", "zstd")},
		{name: "Cache-Control no-transform", handler: withHeader("Cache-Control", "max-age=60, No-Transform")},
		{name: "event stream", handler: respond(200, "text/event-stream; charset=utf-8", 4096)},
		{name: "image", handler: respond(200, "image/png", 4096)},
		{name: "binary", handler: respond(200, "application/octet-stream", 4096)},
		{name: "type that only starts like JSON", handler: respond(200, "application/jsonp", 4096)},
		{name: "no content type", handler: respondWith(func(c *app.RequestContext) {
			c.Response.Header.SetNoDefaultContentType(true)
			c.Response.SetBody(jsonBody(4096))
		})},
		{name: "below the default min_length", handler: respond(200, "application/json", 1023)},
		{
			name:    "below min_length",
			params:  map[string]any{"min_length": 5000},
			handler: respond(200, "application/json", 4999),
		},
		{name: "above 8 MiB", handler: respond(200, "application/json", 8<<20+1)},
		{
			name:    "excluded path",
			params:  map[string]any{"excluded_paths": []string{"/data"}},
			handler: respond(200, "application/json", 4096),
		},
		{
			name:    "excluded path in another case",
			params:  map[string]any{"excluded_paths": []string{"/Data"}},
			handler: respond(200, "application/json", 4096),
		},
		{
			name:    "excluded path with a query",
			params:  map[string]any{"excluded_paths": []string{"/data"}},
			request: func(c *app.RequestContext) { c.Request.SetRequestURI("/data?x=1") },
			handler: respond(200, "application/json", 4096),
		},
		{
			name:   "excluded path rewritten by a later handler",
			params: map[string]any{"excluded_paths": []string{"/data"}},
			handler: respondWith(func(c *app.RequestContext) {
				c.Request.SetRequestURI("/upstream/data")
				c.Data(200, "application/json", jsonBody(4096))
			}),
		},
		{
			name:    "Accept event stream",
			request: func(c *app.RequestContext) { c.Request.Header.Set("Accept", "text/event-stream") },
			handler: respond(200, "application/json", 4096),
		},
		{
			name:    "connection upgrade",
			request: func(c *app.RequestContext) { c.Request.Header.Set("Connection", "keep-alive, upgrade") },
			handler: respond(200, "application/json", 4096),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var header string
			var body []byte
			c := serve(t, tt.params, func(c *app.RequestContext) {
				c.Request.Header.Set("Accept-Encoding", "br, gzip")
				if tt.request != nil {
					tt.request(c)
				}
			}, func(c *app.RequestContext) {
				tt.handler(t.Context(), c)
				header = string(c.Response.Header.Header())
				body = bytes.Clone(c.Response.Body())
			})

			assert.Equal(t, header, string(c.Response.Header.Header()))
			assert.True(t, bytes.Equal(body, c.Response.Body()), "body changed")
		})
	}
}

func TestLeavesStreamUnread(t *testing.T) {
	tests := []struct {
		name        string
		length      int
		contentType string
	}{
		{name: "unknown length", length: -1, contentType: "application/json"},
		{name: "image of known length", length: 4096, contentType: "image/png"},
		{name: "above 8 MiB", length: 8<<20 + 1, contentType: "application/json"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stream := &trackedStream{Reader: bytes.NewReader(jsonBody(4096))}
			c := serve(t, nil, acceptEncoding("br, gzip"), func(c *app.RequestContext) {
				c.SetContentType(tt.contentType)
				c.Response.SetBodyStream(stream, tt.length)
			})

			require.True(t, c.Response.IsBodyStream())
			assert.Same(t, stream, c.Response.BodyStream())
			assert.Zero(t, stream.reads)
			assert.False(t, stream.closed)
			assert.Equal(t, tt.length, c.Response.Header.ContentLength())
			assert.Empty(t, c.Response.Header.Get("Content-Encoding"))
			assert.Empty(t, c.Response.Header.Get("Vary"))
		})
	}
}

func TestLeavesHijackedWriterAlone(t *testing.T) {
	var out bytes.Buffer
	c := serve(t, nil, acceptEncoding("br, gzip"), func(c *app.RequestContext) {
		c.SetContentType("application/json")
		c.Response.SetBody(jsonBody(4096))
		c.Response.HijackWriter(resp.NewChunkedBodyWriter(&c.Response, newWriter(&out)))
	})

	assert.Empty(t, c.Response.Header.Get("Content-Encoding"))
	assert.Empty(t, out.Bytes())
}

func TestCompressesEligibleResponse(t *testing.T) {
	tests := []struct {
		name        string
		params      map[string]any
		status      int
		contentType string
		size        int
	}{
		{name: "JSON with a charset", contentType: "application/json; charset=utf-8", size: 4096},
		{name: "upper case type", contentType: "Application/JSON", size: 4096},
		{name: "text", contentType: "text/html", size: 4096},
		{name: "JavaScript", contentType: "application/javascript", size: 4096},
		{name: "XML", contentType: "application/xml", size: 4096},
		{name: "SVG", contentType: "image/svg+xml", size: 4096},
		{name: "JSON suffix", contentType: "application/problem+json", size: 4096},
		{name: "XML suffix", contentType: "application/atom+xml", size: 4096},
		{name: "error status", status: 503, contentType: "application/json", size: 4096},
		{name: "exactly the default min_length", contentType: "application/json", size: 1024},
		{
			name:        "exactly min_length",
			params:      map[string]any{"min_length": 100},
			contentType: "application/json",
			size:        100,
		},
		{name: "exactly 8 MiB", contentType: "application/json", size: 8 << 20},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := serve(t, tt.params, acceptEncoding("br, gzip"), func(c *app.RequestContext) {
				status := tt.status
				if status == 0 {
					status = 200
				}
				c.Data(status, tt.contentType, jsonBody(tt.size))
			})

			assert.Equal(t, "br", c.Response.Header.Get("Content-Encoding"))
			assert.True(t, bytes.Equal(jsonBody(tt.size), decode(t, "br", c.Response.Body())), "body changed")
		})
	}
}

func TestUpstreamHeaderNamesInAnyCase(t *testing.T) {
	t.Run("no-transform", func(t *testing.T) {
		c := serve(t, nil, acceptEncoding("br, gzip"), func(c *app.RequestContext) {
			c.Response.Header.DisableNormalizing()
			c.Data(200, "application/json", jsonBody(4096))
			c.Response.Header.Set("cache-control", "no-transform")
		})

		assert.Empty(t, c.Response.Header.Get("Content-Encoding"))
	})

	t.Run("validators and Vary", func(t *testing.T) {
		c := serve(t, nil, acceptEncoding("br, gzip"), func(c *app.RequestContext) {
			c.Response.Header.DisableNormalizing()
			c.Data(200, "application/json", jsonBody(4096))
			c.Response.Header.Set("ETag", `"v1"`)
			c.Response.Header.Set("accept-ranges", "bytes")
			c.Response.Header.Set("vary", "accept-encoding, origin")
		})

		assert.Equal(t, "br", c.Response.Header.Get("Content-Encoding"))
		assert.Equal(t, []string{`W/"v1"`}, headerValues(&c.Response, "ETag"))
		assert.Empty(t, headerValues(&c.Response, "Accept-Ranges"))
		assert.Equal(t, []string{"accept-encoding, origin"}, headerValues(&c.Response, "Vary"))
	})
}

func TestVary(t *testing.T) {
	tests := []struct {
		name           string
		acceptEncoding string
		vary           []string
		want           []string
	}{
		{name: "added when compressed", acceptEncoding: "br", want: []string{"Accept-Encoding"}},
		{name: "added when the client accepts nothing", acceptEncoding: "identity", want: []string{"Accept-Encoding"}},
		{
			name:           "keeps other values",
			acceptEncoding: "br",
			vary:           []string{"Origin"},
			want:           []string{"Origin", "Accept-Encoding"},
		},
		{
			name:           "not repeated",
			acceptEncoding: "br",
			vary:           []string{"Origin, accept-encoding"},
			want:           []string{"Origin, accept-encoding"},
		},
		{
			name:           "not repeated from a second line",
			acceptEncoding: "br",
			vary:           []string{"Origin", "Accept-Encoding"},
			want:           []string{"Origin", "Accept-Encoding"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := serve(t, nil, acceptEncoding(tt.acceptEncoding), func(c *app.RequestContext) {
				c.Data(200, "application/json", jsonBody(4096))
				for _, value := range tt.vary {
					c.Response.Header.Add("Vary", value)
				}
			})

			assert.Equal(t, tt.want, headerValues(&c.Response, "Vary"))
		})
	}
}

func TestNotModified(t *testing.T) {
	tests := []struct {
		name           string
		params         map[string]any
		acceptEncoding string
		header         map[string]string
		body           []byte
		want           []string
	}{
		{name: "client accepts", acceptEncoding: "br", want: []string{"Accept-Encoding"}},
		{name: "client does not accept", acceptEncoding: "identity", want: []string{"Accept-Encoding"}},
		{
			name:           "keeps other values",
			acceptEncoding: "br",
			header:         map[string]string{"Vary": "Origin"},
			want:           []string{"Origin", "Accept-Encoding"},
		},
		{
			name:           "not repeated",
			acceptEncoding: "br",
			header:         map[string]string{"Vary": "accept-encoding"},
			want:           []string{"accept-encoding"},
		},
		{name: "body set by a handler", acceptEncoding: "br", body: jsonBody(4096), want: []string{"Accept-Encoding"}},
		{name: "no-transform", acceptEncoding: "br", header: map[string]string{"Cache-Control": "no-transform"}},
		{name: "Content-Encoding", acceptEncoding: "br", header: map[string]string{"Content-Encoding": "zstd"}},
		{name: "excluded path", params: map[string]any{"excluded_paths": []string{"/data"}}, acceptEncoding: "br"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var header string
			c := serve(t, tt.params, acceptEncoding(tt.acceptEncoding), func(c *app.RequestContext) {
				c.Response.Header.SetNoDefaultContentType(true)
				c.SetStatusCode(304)
				c.Response.Header.Set("ETag", `"v1"`)
				c.Response.Header.Set("Accept-Ranges", "bytes")
				for key, value := range tt.header {
					c.Response.Header.Set(key, value)
				}
				c.Response.SetBody(tt.body)
				header = headerWithoutVary(&c.Response)
			})

			assert.Equal(t, tt.want, headerValues(&c.Response, "Vary"))
			assert.Equal(t, header, headerWithoutVary(&c.Response))
			assert.True(t, bytes.Equal(tt.body, c.Response.Body()), "body changed")
		})
	}
}

func headerWithoutVary(response *protocol.Response) string {
	var lines []string
	for line := range strings.Lines(string(response.Header.Header())) {
		if !strings.HasPrefix(line, "Vary:") {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "")
}

func headerValues(response *protocol.Response, name string) []string {
	var values []string
	response.Header.VisitAll(func(key, value []byte) {
		if strings.EqualFold(string(key), name) {
			values = append(values, string(value))
		}
	})
	return values
}

type trackedStream struct {
	io.Reader

	reads  int
	closed bool
}

func (s *trackedStream) Read(p []byte) (int, error) {
	s.reads++
	return s.Reader.Read(p)
}

func (s *trackedStream) Close() error {
	s.closed = true
	return nil
}
