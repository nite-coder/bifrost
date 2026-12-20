package http

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/utils"
	"github.com/cloudwego/hertz/pkg/network"
	"github.com/cloudwego/hertz/pkg/protocol"
	reqhelper "github.com/cloudwego/hertz/pkg/protocol/http1/req"
	resphelper "github.com/cloudwego/hertz/pkg/protocol/http1/resp"
	"golang.org/x/net/http/httpguts"

	"github.com/nite-coder/bifrost/internal/pkg/safety"
)

func upgradeReqType(h *protocol.RequestHeader) string {
	if !httpguts.HeaderValuesContainsToken(h.GetAll("Connection"), "Upgrade") {
		return ""
	}
	return h.Get("Upgrade")
}

func upgradeRespType(h *protocol.ResponseHeader) string {
	if !httpguts.HeaderValuesContainsToken(h.GetAll("Connection"), "Upgrade") {
		return ""
	}
	return h.Get("Upgrade")
}

func (p *Proxy) roundTrip(
	ctx context.Context,
	clientCtx *app.RequestContext,
	req *protocol.Request,
	resp *protocol.Response,
) error {
	dailer := p.client.GetOptions().Dialer

	host := string(req.Host())

	if bytes.EqualFold(req.Scheme(), https) {
		host = utils.AddMissingPort(host, true)
	} else {
		host = utils.AddMissingPort(host, false)
	}

	backendConn, err := dailer.DialConnection(
		"tcp",
		host,
		p.client.GetOptions().DialTimeout,
		p.client.GetOptions().TLSConfig,
	)
	if err != nil {
		return err
	}

	err = reqhelper.Write(req, backendConn)
	if err != nil {
		return err
	}

	err = backendConn.Flush()
	if err != nil {
		return err
	}

	backendHeader := &resp.Header
	backendHeader.SetNoDefaultContentType(true)
	err = resphelper.ReadHeader(backendHeader, backendConn)
	if err != nil {
		return err
	}

	if resp.StatusCode() != http.StatusSwitchingProtocols {
		err = fmt.Errorf("backend returned unexpected status code %d (expected 101)", resp.StatusCode())
		p.handleError(ctx, clientCtx, err)
		return err
	}

	reqUpType := upgradeReqType(&req.Header)
	resUpType := upgradeRespType(backendHeader)

	if !IsASCIIPrint(resUpType) { // We know reqUpType is ASCII, it's checked by the caller.
		err = fmt.Errorf("backend tried to switch to invalid protocol %q", resUpType)
		p.handleError(ctx, clientCtx, err)
		return err
	}
	if !strings.EqualFold(reqUpType, resUpType) {
		err = fmt.Errorf("backend tried to switch protocol %q when %q was requested", resUpType, reqUpType)
		p.handleError(ctx, clientCtx, err)
		return err
	}

	clientConn := clientCtx.GetConn()

	_, err = clientConn.Write(backendHeader.Header())
	if err != nil {
		p.handleError(ctx, clientCtx, fmt.Errorf("failed to write header to client: %w", err))
		return err
	}

	err = clientConn.Flush()
	if err != nil {
		p.handleError(ctx, clientCtx, fmt.Errorf("failed to flush header to client: %w", err))
		return err
	}

	p.handleUpgradeResponse(ctx, clientConn, backendConn)
	return nil
}

func (p *Proxy) handleUpgradeResponse(ctx context.Context, clientConn network.Conn, backendConn network.Conn) {
	backConnCloseCh := make(chan bool)
	go safety.Go(ctx, func() {
		// Ensure that the cancellation of a request closes the backend.
		// See issue https://golang.org/issue/35559.
		select {
		case <-ctx.Done():
		case <-backConnCloseCh:
		}
		_ = backendConn.Close()
	})
	defer close(backConnCloseCh)

	errc := make(chan error, 1)
	spc := switchProtocolCopier{user: clientConn, backend: backendConn}

	go safety.Go(ctx, func() { spc.copyToBackend(errc) })
	go safety.Go(ctx, func() { spc.copyFromBackend(errc) })

	erra := <-errc

	if erra != nil {
		slog.ErrorContext(ctx, "copyToBackend:", "error", erra)
		return
	}

	slog.InfoContext(ctx, "finish proxy upgrade")
}

// switchProtocolCopier exists so goroutines proxying data back and
// forth have nice names in stacks.
type switchProtocolCopier struct {
	user, backend io.ReadWriter
}

func (c switchProtocolCopier) copyFromBackend(errc chan<- error) {
	_, err := io.Copy(c.user, c.backend)
	errc <- err
}

func (c switchProtocolCopier) copyToBackend(errc chan<- error) {
	_, err := io.Copy(c.backend, c.user)
	errc <- err
}
