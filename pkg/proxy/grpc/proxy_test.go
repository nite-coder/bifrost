package grpc

import (
	"bytes"
	"context"
	"encoding/binary"
	"log"
	"net"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/adaptor"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/nite-coder/bifrost/pkg/target"
	"github.com/nite-coder/bifrost/proto"
)

type grpcTestServer struct {
	proto.UnimplementedGreeterServer
}

// SayHello implements helloworld.GreeterServer.
func (s *grpcTestServer) SayHello(ctx context.Context, in *proto.HelloRequest) (*proto.HelloReply, error) {
	// received metadata
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return nil, status.Errorf(codes.Internal, "failed to get metadata")
	}
	userID := md.Get("user_id")
	if len(userID) == 0 || userID[0] != "5478" {
		return nil, status.Errorf(codes.Unauthenticated, "the user_id is empty or  invalid")
	}

	name := in.GetName()
	log.Printf("Received: %v", name)

	if name == "err" {
		st := status.New(codes.InvalidArgument, "oops....something wrong")

		// add error detail
		detail := &errdetails.ErrorInfo{
			Reason: "INVALID_NAME",
			Domain: "example.com",
			Metadata: map[string]string{
				"message": "Hello error",
			},
		}
		st, _ = st.WithDetails(detail)

		return nil, st.Err()
	}

	if name == "sleep" {
		time.Sleep(3 * time.Second)
	}

	// create and send header
	header := metadata.Pairs("server-name", "bifrost")
	err := grpc.SendHeader(ctx, header)
	if err != nil {
		return nil, err
	}

	return &proto.HelloReply{Message: "Hello " + name}, nil
}

func createGrpcServer(t *testing.T) {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:8500")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	s := grpc.NewServer()
	proto.RegisterGreeterServer(s, &grpcTestServer{})
	go func() {
		err := s.Serve(lis)
		if err != nil {
			t.Errorf("Server exited with error: %v", err)
		}
	}()
}

func TestGRPCProxy(t *testing.T) {
	createGrpcServer(t)

	ctx := context.Background()

	proxyOptions := Options{
		Target:           "grpc://127.0.0.1:8500",
		TLSVerify:        false,
		Timeout:          1 * time.Second,
		IsTracingEnabled: true,
		Endpoint: &target.Endpoint{
			Address: "127.0.0.1:8500",
			Weight:  1,
			State:   target.NewState(0, 0),
		},
	}
	p, err := New(proxyOptions)
	require.NoError(t, err)

	httpServer := server.New(
		server.WithH2C(true),
		server.WithHostPorts(":8001"),
		server.WithStreamBody(true),
		server.WithExitWaitTime(1*time.Second),
	)
	httpServer.Use(p.ServeHTTP)
	hsrv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c := app.NewContext(0)
			e := adaptor.CopyToHertzRequest(r, &c.Request)
			if e != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			httpServer.ServeHTTP(context.Background(), c)
			c.Response.Header.VisitAll(func(k, v []byte) {
				w.Header().Add(string(k), string(v))
			})

			// Handle Trailers
			trailers := c.Response.Header.Trailer()
			trailers.VisitAll(func(k, _ []byte) {
				w.Header().Add("Trailer", string(k))
			})

			w.WriteHeader(c.Response.StatusCode())
			_, _ = w.Write(c.Response.Body())

			// Write Trailer values
			trailers.VisitAll(func(k, v []byte) {
				if len(v) > 0 {
					w.Header().Set(string(k), string(v))
				}
			})
		}),
		ReadHeaderTimeout: 3 * time.Second,
		Protocols:         &http.Protocols{},
	}
	hsrv.Protocols.SetHTTP1(true)
	hsrv.Protocols.SetHTTP2(true)
	hsrv.Protocols.SetUnencryptedHTTP2(true)

	var ln net.Listener
	ln, err = net.Listen("tcp", "127.0.0.1:8001")
	require.NoError(t, err)

	go hsrv.Serve(ln)
	assert.Eventually(t, func() bool {
		conn, e := net.DialTimeout("tcp", "127.0.0.1:8001", 100*time.Millisecond)
		if e == nil {
			_ = conn.Close()
			return true
		}
		return false
	}, 5*time.Second, 100*time.Millisecond, "Server failed to start")

	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(closeCtx)
	}()

	conn, e := grpc.NewClient("127.0.0.1:8001",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	require.NoError(t, e)
	defer conn.Close()

	t.Run("success case", func(t *testing.T) {
		client := proto.NewGreeterClient(conn)

		md := metadata.Pairs("user_id", "5478")
		c := metadata.NewOutgoingContext(ctx, md)

		var header, trailer metadata.MD // variable to store header and trailer

		resp, e := client.SayHello(c,
			&proto.HelloRequest{Name: "Bifrost"},
			grpc.Header(&header),
			grpc.Trailer(&trailer))

		require.NoError(t, e)
		assert.Equal(t, "Hello Bifrost", resp.GetMessage())
		assert.Equal(t, "bifrost", header["server-name"][0])
	})

	t.Run("error case", func(t *testing.T) {
		client := proto.NewGreeterClient(conn)

		md := metadata.Pairs("user_id", "54781")
		c := metadata.NewOutgoingContext(ctx, md)

		_, e := client.SayHello(c, &proto.HelloRequest{Name: "Bifrost"})
		st, ok := status.FromError(e)
		assert.True(t, ok)
		assert.Equal(t, codes.Unauthenticated, st.Code())
		assert.Equal(t, "the user_id is empty or  invalid", st.Message())

		md = metadata.Pairs("user_id", "5478")
		c = metadata.NewOutgoingContext(ctx, md)
		_, e = client.SayHello(c, &proto.HelloRequest{Name: "err"})
		st, ok = status.FromError(e)
		assert.True(t, ok)
		assert.Equal(t, codes.InvalidArgument, st.Code())
		assert.Equal(t, "oops....something wrong", st.Message())
	})

	t.Run("upstream timeout", func(t *testing.T) {
		client := proto.NewGreeterClient(conn)

		md := metadata.Pairs("user_id", "5478")
		c := metadata.NewOutgoingContext(ctx, md)
		_, e := client.SayHello(c, &proto.HelloRequest{Name: "sleep"})
		st, ok := status.FromError(e)
		assert.True(t, ok)
		assert.Equal(t, codes.DeadlineExceeded, st.Code())
	})
}

func TestProxyTags(t *testing.T) {
	proxyOptions := Options{
		Target:           "grpc://127.0.0.1:8500",
		TLSVerify:        false,
		Timeout:          1 * time.Second,
		IsTracingEnabled: true,
		Endpoint: &target.Endpoint{
			Address: "127.0.0.1:8500",
			Weight:  1,
			Tags: map[string]string{
				"id": "123",
			},
			State: target.NewState(0, 0),
		},
	}
	p, err := New(proxyOptions)
	require.NoError(t, err)

	val, found := p.Endpoint().Tags["id"]
	assert.True(t, found)
	assert.Equal(t, "123", val)
}

type mockClientConn struct {
	grpc.ClientConnInterface
}

func (m *mockClientConn) Invoke(
	_ context.Context,
	_ string,
	_ any,
	_ any,
	_ ...grpc.CallOption,
) error {
	return nil
}

func TestGRPCProxy_PanicOnInvalidPayload(t *testing.T) {
	// Setup
	p := &Proxy{
		client: &mockClientConn{}, // minimal mock
		options: &Options{
			Timeout: time.Second,
		},
	}

	// Case: Payload declares length 100, but provides only 10 bytes (header 5 + body 5)
	// gRPC Header: [0 (compression), 0, 0, 0, 100 (length)]
	malformedBody := make([]byte, 10)
	frameHeader := []byte{0, 0, 0, 0, 100} // Length 100
	copy(malformedBody, frameHeader)
	// Remaining 5 bytes are zeros. Total len 10.
	// 5 + 100 = 105. Slice [5:105] will panic on capacity 10 if not checked.

	ctx := context.Background()
	c := app.NewContext(0)
	c.Request.SetRequestURI("/TestService/TestMethod")
	c.Request.SetBody(malformedBody)

	// Execute
	p.ServeHTTP(ctx, c)

	// Assert: No panic should occur.
	// Check if status code became 400 (as per our fix)
	assert.Equal(t, 400, c.Response.StatusCode(), "Should return 400 Bad Request for invalid payload length")
}

func TestGRPCProxy_ErrorStatusPlacement(t *testing.T) {
	// Setup
	mockConn := &mockClientConnError{err: status.Error(codes.Unauthenticated, "test error")}
	p := &Proxy{
		client: mockConn,
		options: &Options{
			Timeout: time.Second,
		},
	}

	ctx := context.Background()
	c := app.NewContext(0)
	// Minimal valid gRPC body (5 bytes header + 0 bytes body)
	c.Request.SetBody([]byte{0, 0, 0, 0, 0})
	c.Request.SetRequestURI("/TestService/TestMethod")

	// Execute
	p.ServeHTTP(ctx, c)

	// Assert
	// grpc-status should NOT be in the regular headers
	assert.Empty(t, string(c.Response.Header.Peek("grpc-status")), "grpc-status should not be in headers")
	assert.Empty(t, string(c.Response.Header.Peek("grpc-message")), "grpc-message should not be in headers")

	// grpc-status SHOULD be in the trailers
	trailers := c.Response.Header.Trailer()
	assert.Equal(
		t,
		strconv.Itoa(int(codes.Unauthenticated)),
		string(trailers.Peek("grpc-status")),
		"grpc-status should be in trailers",
	)
	assert.Equal(t, "test error", string(trailers.Peek("grpc-message")), "grpc-message should be in trailers")
}

type mockClientConnError struct {
	grpc.ClientConnInterface

	err error
}

func (m *mockClientConnError) Invoke(
	_ context.Context,
	_ string,
	_ any,
	_ any,
	_ ...grpc.CallOption,
) error {
	return m.err
}

// TestGRPCProxy_EarlyRejectOwnsRequestBody fails only under -race because
// loopyWriter reads the marshaled payload asynchronously without exposing it.
func TestGRPCProxy_EarlyRejectOwnsRequestBody(t *testing.T) {
	t.Parallel()

	const msgSize = 2 << 20 // 2 MiB
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = lis.Close() })

	srv := grpc.NewServer(
		grpc.UnknownServiceHandler(func(_ any, _ grpc.ServerStream) error {
			// Reply before reading the request so Invoke can return while loopyWriter
			// is still reading the marshaled payload.
			return status.Error(codes.InvalidArgument, "early reject")
		}),
	)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	p, err := New(Options{
		Target: "grpc://" + lis.Addr().String(),
		Endpoint: &target.Endpoint{
			Address: lis.Addr().String(),
			Weight:  1,
			State:   target.NewState(0, 0),
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Close() })

	payload := bytes.Repeat([]byte{'A'}, msgSize)
	rawFrame := make([]byte, grpcHeaderLen+msgSize)
	binary.BigEndian.PutUint32(rawFrame[1:grpcHeaderLen], msgSize)
	copy(rawFrame[grpcHeaderLen:], payload)

	for range 20 {
		c := app.NewContext(0)
		c.Request.SetMethod(http.MethodPost)
		c.Request.SetRequestURI("/test.Svc/EarlyReject")
		c.Request.SetBody(rawFrame)
		alias := c.Request.Body()

		p.ServeHTTP(context.Background(), c)

		// Overwrite the request body buffer as soon as the handler returns.
		for j := grpcHeaderLen; j < len(alias); j++ {
			alias[j] = 'B'
		}
		assert.Equal(
			t,
			strconv.Itoa(int(codes.InvalidArgument)),
			string(c.Response.Header.Trailer().Peek("grpc-status")),
		)
	}
}
