package compression

import (
	"bytes"
	"compress/gzip"
	"io"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/andybalholm/brotli"
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRoundTrip(t *testing.T) {
	for _, encoding := range []string{"br", "gzip"} {
		for _, streamed := range []bool{false, true} {
			t.Run(encoding+" streamed="+strconv.FormatBool(streamed), func(t *testing.T) {
				want := jsonBody(100_000)
				stream := &trackedStream{Reader: bytes.NewReader(want)}
				c := serve(t, nil, acceptEncoding(encoding), func(c *app.RequestContext) {
					c.Data(200, "application/json", want)
					c.Response.Header.Set("ETag", `"v1"`)
					c.Response.Header.Set("Accept-Ranges", "bytes")
					if streamed {
						c.Response.SetBodyStream(stream, len(want))
					}
				})

				body := c.Response.Body()
				assert.Equal(t, encoding, c.Response.Header.Get("Content-Encoding"))
				assert.Equal(t, strconv.Itoa(len(body)), c.Response.Header.Get("Content-Length"))
				assert.Less(t, len(body), len(want))
				assert.True(t, bytes.Equal(want, decode(t, encoding, body)), "body changed")
				assert.Equal(t, `W/"v1"`, c.Response.Header.Get("ETag"))
				assert.Empty(t, c.Response.Header.Get("Accept-Ranges"))
				assert.Equal(t, streamed, stream.closed)
			})
		}
	}
}

func TestWeakETagIsKept(t *testing.T) {
	c := serve(t, nil, acceptEncoding("br, gzip"), func(c *app.RequestContext) {
		c.Data(200, "application/json", jsonBody(4096))
		c.Response.Header.Set("ETag", `W/"v1"`)
	})

	assert.Equal(t, "br", c.Response.Header.Get("Content-Encoding"))
	assert.Equal(t, `W/"v1"`, c.Response.Header.Get("ETag"))
}

func TestEveryStrongETagIsWeakened(t *testing.T) {
	c := serve(t, nil, acceptEncoding("br"), func(c *app.RequestContext) {
		c.Response.Header.DisableNormalizing()
		c.Data(200, "application/json", jsonBody(4096))
		c.Response.Header.Add("ETag", `"v1"`)
		c.Response.Header.Add("etag", `"v2"`)
		c.Response.Header.Add("ETag", `"v3"`)
		c.Response.Header.Add("ETAG", `W/"v4"`)
	})

	assert.Equal(t, []string{`W/"v1"`, `W/"v2"`, `W/"v3"`, `W/"v4"`}, headerValues(&c.Response, "ETag"))
}

func TestBrotliWindowIs256KiB(t *testing.T) {
	c := serve(t, nil, acceptEncoding("br"), func(c *app.RequestContext) {
		c.Data(200, "application/json", jsonBody(100_000))
	})

	const windowBits18 = 0b0011
	assert.Equal(t, byte(windowBits18), c.Response.Body()[0]&0b1111)
}

func TestTruncatedStreamStaysTruncated(t *testing.T) {
	partial := jsonBody(4096)
	c := serve(t, nil, acceptEncoding("br, gzip"), func(c *app.RequestContext) {
		c.SetContentType("application/json")
		c.Response.SetBodyStream(bytes.NewReader(partial), 8192)
	})

	require.True(t, c.Response.IsBodyStream())
	assert.Equal(t, 8192, c.Response.Header.ContentLength())
	assert.Empty(t, c.Response.Header.Get("Content-Encoding"))
	got, err := io.ReadAll(c.Response.BodyStream())
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	assert.Equal(t, partial, got)
}

func TestHeldResponsesDoNotShareBuffers(t *testing.T) {
	const responses = 32
	handler := newHandler(t, nil)

	for _, encoding := range []string{"br", "gzip"} {
		t.Run(encoding, func(t *testing.T) {
			contexts := make([]*app.RequestContext, responses)
			for i := range contexts {
				contexts[i] = run(t, handler, acceptEncoding(encoding), func(c *app.RequestContext) {
					c.Data(200, "text/plain", ownBody(i))
				})
			}

			for i, c := range contexts {
				assert.True(
					t,
					bytes.Equal(ownBody(i), decode(t, encoding, c.Response.Body())),
					"response %d changed",
					i,
				)
			}
		})
	}
}

func TestConcurrentResponses(t *testing.T) {
	handler := newHandler(t, nil)

	var wg sync.WaitGroup
	for worker := range 8 {
		wg.Go(func() {
			encoding := []string{"br", "gzip"}[worker%2]
			for i := range 50 {
				want := ownBody(worker*1000 + i)
				c := run(t, handler, acceptEncoding(encoding), func(c *app.RequestContext) {
					c.SetContentType("text/plain")
					c.Response.SetBodyStream(bytes.NewReader(want), len(want))
				})
				assert.True(t, bytes.Equal(want, decode(t, encoding, c.Response.Body())), "response changed")
			}
		})
	}
	wg.Wait()
}

func ownBody(i int) []byte {
	return []byte(strings.Repeat("response "+strconv.Itoa(i)+";", 500))
}

func jsonBody(size int) []byte {
	if size == 0 {
		return nil
	}
	return []byte(`"` + strings.Repeat("a", size-2) + `"`)
}

func decode(t *testing.T, encoding string, body []byte) []byte {
	t.Helper()
	var reader io.Reader = bytes.NewReader(body)
	switch encoding {
	case "br":
		reader = brotli.NewReader(reader)
	case "gzip":
		var err error
		reader, err = gzip.NewReader(reader)
		if err != nil {
			t.Errorf("not a gzip body: %v", err)
			return nil
		}
	default:
	}
	decoded, err := io.ReadAll(reader)
	if err != nil {
		t.Errorf("body cannot be decoded: %v", err)
	}
	return decoded
}
