package compression

import (
	"strconv"
	"strings"

	"github.com/cloudwego/hertz/pkg/protocol"
	"github.com/nite-coder/blackbear/pkg/cast"
)

const (
	codingIdentity = "identity"
	codingAny      = "*"
)

// negotiate returns the encoding that the client's Accept-Encoding header rates highest,
// or nil when the response must be sent as it is.
func negotiate(header *protocol.RequestHeader, encodings []encoding) *encoding {
	values := header.PeekAll("Accept-Encoding")

	var best *encoding
	bestQuality, _ := quality(values, codingIdentity)
	anyQuality, _ := quality(values, codingAny)
	for i := range encodings {
		q, listed := quality(values, encodings[i].name)
		if !listed {
			q = anyQuality
		}
		if q > bestQuality || (best == nil && q > 0 && q == bestQuality) {
			best, bestQuality = &encodings[i], q
		}
	}
	return best
}

func quality(values [][]byte, coding string) (q float64, listed bool) {
	for _, value := range values {
		for item := range strings.SplitSeq(cast.B2S(value), ",") {
			name, params, _ := strings.Cut(item, ";")
			if strings.EqualFold(strings.TrimSpace(name), coding) {
				return parseQuality(params), true
			}
		}
	}
	return 0, false
}

func parseQuality(params string) float64 {
	for param := range strings.SplitSeq(params, ";") {
		key, value, _ := strings.Cut(param, "=")
		if !strings.EqualFold(strings.TrimSpace(key), "q") {
			continue
		}
		q, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if err == nil && q >= 0 && q <= 1 {
			return q
		}
		return 0
	}
	return 1
}
