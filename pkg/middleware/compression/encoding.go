package compression

import (
	"bytes"
	"compress/gzip"
	"io"
	"strings"
	"sync"

	"github.com/andybalholm/brotli"
	"github.com/cloudwego/hertz/pkg/protocol"
	"github.com/valyala/bytebufferpool"
)

// brotliWindowBits gives a 256 KiB window. The default of 4 MiB makes every writer hold several
// times more memory and hardly shrinks bodies of the size this middleware compresses.
const brotliWindowBits = 18

// brotliLevelOffset makes the default level mean Brotli 4, a usual choice for responses that are
// compressed while they are served.
const brotliLevelOffset = 2

type compressor interface {
	io.WriteCloser
	Reset(dst io.Writer)
}

type encoding struct {
	writers *writerPool
	name    string
}

type writerPool struct {
	newWriter func() compressor
	pool      sync.Pool
}

func (p *writerPool) get() compressor {
	if w, ok := p.pool.Get().(compressor); ok {
		return w
	}
	return p.newWriter()
}

var (
	brotliWriters = newWriterPools(func(level int) compressor {
		return brotli.NewWriterOptions(io.Discard, brotli.WriterOptions{
			Quality: max(level-brotliLevelOffset, brotli.BestSpeed),
			LGWin:   brotliWindowBits,
		})
	})
	gzipWriters = newWriterPools(func(level int) compressor {
		w, _ := gzip.NewWriterLevel(io.Discard, level)
		return w
	})
)

func encodingsAt(level int) []encoding {
	return []encoding{
		{name: "br", writers: brotliWriters[level]},
		{name: "gzip", writers: gzipWriters[level]},
	}
}

// newWriterPools returns one pool for each value of the level param, indexed by it. newWriter
// translates that value to the scale of its encoding.
func newWriterPools(newWriter func(level int) compressor) []*writerPool {
	pools := make([]*writerPool, maxLevel+1)
	for level := range pools {
		pools[level] = &writerPool{newWriter: func() compressor { return newWriter(level) }}
	}
	return pools
}

// compress replaces the body of resp, whose length must be known, and reports whether it did.
// A body that cannot be read to its end is left to fail in the same place when it is sent.
func (e *encoding) compress(resp *protocol.Response) bool {
	body := resp.BodyBytes()
	if resp.IsBodyStream() {
		length := resp.Header.ContentLength()
		received := bytebufferpool.Get()
		defer bytebufferpool.Put(received)

		_, err := received.ReadFrom(io.LimitReader(resp.BodyStream(), int64(length)))
		if err == nil && received.Len() < length {
			err = io.ErrUnexpectedEOF
		}
		if err != nil {
			resp.SetBodyStream(
				io.MultiReader(bytes.NewReader(bytes.Clone(received.B)), failedReader{err: err}),
				length,
			)
			return false
		}
		body = received.B
	}

	compressed := bytebufferpool.Get()
	defer bytebufferpool.Put(compressed)
	e.encode(compressed, body)

	// SetBody copies, so the response keeps no reference to the pooled buffers.
	resp.SetBody(compressed.B)
	resp.Header.SetContentLength(compressed.Len())
	resp.Header.SetContentEncoding(e.name)
	weakenETags(&resp.Header)
	deleteHeader(&resp.Header, "Accept-Ranges")
	return true
}

func (e *encoding) encode(dst *bytebufferpool.ByteBuffer, body []byte) {
	w := e.writers.get()
	defer e.writers.pool.Put(w)

	// Writing to a memory buffer does not fail.
	w.Reset(dst)
	_, _ = w.Write(body)
	_ = w.Close()
}

func weakenETags(header *protocol.ResponseHeader) {
	type field struct{ name, value string }
	var etags []field
	visitHeader(header, "ETag", func(key, value []byte) {
		etag := field{name: string(key), value: string(value)}
		if strings.HasPrefix(etag.value, `"`) {
			etag.value = "W/" + etag.value
		}
		etags = append(etags, etag)
	})

	deleteHeader(header, "ETag")
	for _, etag := range etags {
		header.Add(etag.name, etag.value)
	}
}

func deleteHeader(header *protocol.ResponseHeader, name string) {
	var found []string
	visitHeader(header, name, func(key, _ []byte) {
		found = append(found, string(key))
	})
	for _, key := range found {
		header.Del(key)
	}
}

type failedReader struct {
	err error
}

func (r failedReader) Read([]byte) (int, error) {
	return 0, r.err
}
