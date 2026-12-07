package grpc

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/go-sicky/sicky/server"
)

// echoService and echoServer exist only to give RegisterService a concrete
// handler type; the RPC returns its request unchanged.
type echoService interface {
	Echo()
}

type echoServer struct{}

func (echoServer) Echo() {}

func echoMethodHandler(
	srv any,
	ctx context.Context,
	dec func(any) error,
	interceptor grpc.UnaryServerInterceptor,
) (any, error) {
	in := new(emptypb.Empty)
	if err := dec(in); err != nil {
		return nil, err
	}

	if interceptor == nil {
		return in, nil
	}

	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/test.Echo/Echo"}
	handler := func(context.Context, any) (any, error) { return in, nil }

	return interceptor(ctx, in, info, handler)
}

var echoDesc = grpc.ServiceDesc{
	ServiceName: "test.Echo",
	HandlerType: (*echoService)(nil),
	Methods:     []grpc.MethodDesc{{MethodName: "Echo", Handler: echoMethodHandler}},
	Metadata:    "echo.proto",
}

func TestUseAfterStart(t *testing.T) {
	srv := New(
		&server.Options{Name: "grpc-use-after-start"},
		&Config{Network: "tcp", Address: "127.0.0.1:0"},
	)
	if srv == nil {
		t.Fatal("New returned nil")
	}

	srv.App().RegisterService(&echoDesc, echoServer{})

	if err := srv.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	defer func() { _ = srv.Stop() }()

	conn, err := grpc.NewClient(
		srv.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}

	defer func() { _ = conn.Close() }()

	invoke := func() {
		t.Helper()

		if err := conn.Invoke(
			context.Background(),
			"/test.Echo/Echo",
			&emptypb.Empty{},
			&emptypb.Empty{},
		); err != nil {
			t.Fatalf("invoke: %v", err)
		}
	}

	var calls atomic.Int32

	invoke()

	if got := calls.Load(); got != 0 {
		t.Fatalf("interceptor ran %d times before Use", got)
	}

	srv.Use(func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		calls.Add(1)

		return handler(ctx, req)
	})

	invoke()

	if got := calls.Load(); got != 1 {
		t.Fatalf("interceptor ran %d times after Use, want 1", got)
	}
}

func TestUseChainOrder(t *testing.T) {
	srv := New(
		&server.Options{Name: "grpc-use-order"},
		&Config{Network: "tcp", Address: "127.0.0.1:0"},
	)

	order := make([]string, 0, 3)

	srv.Use(func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		order = append(order, "a")

		return handler(ctx, req)
	})
	srv.Use(nil, func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		order = append(order, "b")

		return handler(ctx, req)
	})

	chain := srv.unaryChain.Load()
	handler := func(context.Context, any) (any, error) {
		order = append(order, "h")

		return nil, nil
	}

	if _, err := chain.wrap(&grpc.UnaryServerInfo{FullMethod: "/x"}, handler)(context.Background(), nil); err != nil {
		t.Fatalf("chain: %v", err)
	}

	want := []string{"a", "b", "h"}
	if len(order) != len(want) {
		t.Fatalf("order = %v, want %v", order, want)
	}

	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("order = %v, want %v", order, want)
		}
	}
}

func TestUseStreamChain(t *testing.T) {
	srv := New(
		&server.Options{Name: "grpc-use-stream"},
		&Config{Network: "tcp", Address: "127.0.0.1:0"},
	)

	order := make([]string, 0, 2)

	srv.UseStream(func(_ any, stream grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		order = append(order, "s")

		return handler(nil, stream)
	})

	chain := srv.streamChain.Load()
	handler := func(any, grpc.ServerStream) error {
		order = append(order, "h")

		return nil
	}

	if err := chain.wrap(&grpc.StreamServerInfo{FullMethod: "/x"}, handler)(nil, &stubServerStream{ctx: context.Background()}); err != nil {
		t.Fatalf("stream chain: %v", err)
	}

	if len(order) != 2 || order[0] != "s" || order[1] != "h" {
		t.Fatalf("stream order = %v, want [s h]", order)
	}
}

func TestConfigInterceptorsSeedChain(t *testing.T) {
	order := make([]string, 0, 2)

	srv, err := NewWithError(
		&server.Options{Name: "grpc-use-seed"},
		&Config{
			Network: "tcp",
			Address: "127.0.0.1:0",
			UnaryInterceptors: []grpc.UnaryServerInterceptor{
				func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
					order = append(order, "config")

					return handler(ctx, req)
				},
			},
		},
	)
	if err != nil {
		t.Fatalf("NewWithError: %v", err)
	}

	srv.Use(func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		order = append(order, "use")

		return handler(ctx, req)
	})

	chain := srv.unaryChain.Load()
	handler := func(context.Context, any) (any, error) { return nil, nil }

	if _, err := chain.wrap(&grpc.UnaryServerInfo{FullMethod: "/x"}, handler)(context.Background(), nil); err != nil {
		t.Fatalf("chain: %v", err)
	}

	if len(order) != 2 || order[0] != "config" || order[1] != "use" {
		t.Fatalf("order = %v, want [config use]", order)
	}
}

// TestUseConcurrent exercises the atomic swap under the race detector: a
// reload-style caller may append while RPCs are dispatching.
func TestUseConcurrent(t *testing.T) {
	srv := New(
		&server.Options{Name: "grpc-use-concurrent"},
		&Config{Network: "tcp", Address: "127.0.0.1:0"},
	)

	noop := func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		return handler(ctx, req)
	}

	var wg sync.WaitGroup

	for range 8 {
		wg.Go(func() {
			for range 50 {
				srv.Use(noop)
			}
		})
	}

	for range 8 {
		wg.Go(func() {
			for range 50 {
				_ = srv.unaryChain.Load()
			}
		})
	}

	wg.Wait()

	if got := len(srv.unaryChain.Load().interceptors); got != 400 {
		t.Fatalf("chain length = %d, want 400", got)
	}
}
