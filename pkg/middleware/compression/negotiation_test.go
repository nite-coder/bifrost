package compression

import (
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/stretchr/testify/assert"
)

func TestNegotiation(t *testing.T) {
	tests := []struct {
		name           string
		acceptEncoding []string
		want           string
	}{
		{name: "brotli first", acceptEncoding: []string{"br, gzip"}, want: "br"},
		{name: "brotli wins a tie in any order", acceptEncoding: []string{"gzip, deflate, br"}, want: "br"},
		{name: "gzip only", acceptEncoding: []string{"gzip"}, want: "gzip"},
		{name: "higher q wins", acceptEncoding: []string{"gzip;q=1.0, br;q=0.5"}, want: "gzip"},
		{name: "q=0 refuses gzip", acceptEncoding: []string{"gzip;q=0, br"}, want: "br"},
		{name: "q=0 refuses the only encoding", acceptEncoding: []string{"gzip;q=0"}},
		{name: "wildcard", acceptEncoding: []string{"*"}, want: "br"},
		{name: "wildcard refused", acceptEncoding: []string{"*;q=0"}},
		{name: "wildcard covers only unlisted encodings", acceptEncoding: []string{"br;q=0, *"}, want: "gzip"},
		{name: "wildcard refused but gzip listed", acceptEncoding: []string{"gzip, *;q=0"}, want: "gzip"},
		{name: "identity only", acceptEncoding: []string{"identity"}},
		{name: "identity preferred", acceptEncoding: []string{"identity, br;q=0.5"}},
		{name: "identity tied", acceptEncoding: []string{"identity, gzip"}, want: "gzip"},
		{name: "no header"},
		{name: "empty header", acceptEncoding: []string{""}},
		{name: "unknown encoding", acceptEncoding: []string{"deflate, zstd"}},
		{name: "name that only contains gzip", acceptEncoding: []string{"notgzip"}},
		{name: "mixed case", acceptEncoding: []string{"GZip;Q=0.5, BR ; q=0.8"}, want: "br"},
		{name: "invalid q is not an acceptance", acceptEncoding: []string{"br;q=high, gzip;q=NaN"}},
		{name: "q above 1 is not an acceptance", acceptEncoding: []string{"br;q=2, gzip;q=0.5"}, want: "gzip"},
		{name: "several header lines", acceptEncoding: []string{"gzip;q=0.5", "br"}, want: "br"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := serve(t, nil, func(c *app.RequestContext) {
				for _, value := range tt.acceptEncoding {
					c.Request.Header.Add("Accept-Encoding", value)
				}
			}, func(c *app.RequestContext) {
				c.Data(200, "application/json", jsonBody(4096))
			})

			assert.Equal(t, tt.want, c.Response.Header.Get("Content-Encoding"))
			assert.JSONEq(t, string(jsonBody(4096)), string(decode(t, tt.want, c.Response.Body())))
			assert.Equal(t, []string{"Accept-Encoding"}, c.Response.Header.GetAll("Vary"))
		})
	}
}

func TestNegotiationIgnoresLaterChangesToTheRequest(t *testing.T) {
	c := serve(t, nil, acceptEncoding("gzip"), func(c *app.RequestContext) {
		c.Request.Header.Del("Accept-Encoding")
		c.Data(200, "application/json", jsonBody(4096))
	})

	assert.Equal(t, "gzip", c.Response.Header.Get("Content-Encoding"))
}
