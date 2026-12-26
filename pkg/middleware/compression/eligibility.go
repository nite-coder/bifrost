package compression

import (
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/protocol"
	"github.com/nite-coder/blackbear/pkg/cast"
)

const contentTypeEventStream = "text/event-stream"

func (m *Middleware) isResponseEligible(resp *protocol.Response) bool {
	switch status := resp.StatusCode(); {
	case status < http.StatusOK,
		status == http.StatusNoContent,
		status == http.StatusPartialContent:
		return false
	default:
	}

	length := bodyLength(resp)
	return length > 0 && length >= m.minLength && length <= maxLength &&
		isCompressible(cast.B2S(resp.Header.ContentType())) &&
		allowsCompression(resp)
}

// allowsCompression makes the checks that need neither a body nor a content type.
func allowsCompression(resp *protocol.Response) bool {
	// A hijacked writer sends the response itself, possibly already.
	return resp.GetHijackWriter() == nil &&
		len(resp.Header.ContentEncoding()) == 0 &&
		!hasToken(&resp.Header, "Cache-Control", "no-transform")
}

// bodyLength returns a negative length for a stream whose end is not known.
func bodyLength(resp *protocol.Response) int {
	if resp.IsBodyStream() {
		return resp.Header.ContentLength()
	}
	return len(resp.BodyBytes())
}

func isCompressible(contentType string) bool {
	mediaType, _, _ := strings.Cut(contentType, ";")
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))

	switch mediaType {
	case contentTypeEventStream:
		return false
	case "application/json", "application/javascript", "application/xml":
		return true
	default:
		return strings.HasPrefix(mediaType, "text/") ||
			strings.HasSuffix(mediaType, "+json") ||
			strings.HasSuffix(mediaType, "+xml")
	}
}

func addVaryAcceptEncoding(header *protocol.ResponseHeader) {
	if !hasToken(header, "Vary", "Accept-Encoding") {
		header.Add("Vary", "Accept-Encoding")
	}
}

func hasToken(header *protocol.ResponseHeader, name, token string) bool {
	found := false
	visitHeader(header, name, func(_, value []byte) {
		for item := range strings.SplitSeq(cast.B2S(value), ",") {
			found = found || strings.EqualFold(strings.TrimSpace(item), token)
		}
	})
	return found
}

// visitHeader matches name in any case: the headers of a proxied response keep the case the upstream
// sent, and ResponseHeader.Peek only finds an exact match there.
func visitHeader(header *protocol.ResponseHeader, name string, visit func(key, value []byte)) {
	header.VisitAll(func(key, value []byte) {
		if strings.EqualFold(cast.B2S(key), name) {
			visit(key, value)
		}
	})
}
