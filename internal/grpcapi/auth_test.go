package grpcapi

import (
	"context"
	"net"
	"testing"

	"github.com/kdsmith18542/GoEdgeInfer/internal/worker"
	"github.com/kdsmith18542/GoEdgeInfer/proto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	reflectionv1 "google.golang.org/grpc/reflection/grpc_reflection_v1"
	reflectionv1alpha "google.golang.org/grpc/reflection/grpc_reflection_v1alpha"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

func newBufconnClient(t *testing.T, apiKey string) (proto.GoEdgeInferServiceClient, *grpc.ClientConn) {
	t.Helper()
	engine := &dummyEngine{}
	pool := worker.NewWorkerPool(engine, 1, nil, nil, nil)
	lis := bufconn.Listen(1024 * 1024)
	srv := grpc.NewServer(
		grpc.UnaryInterceptor(APIKeyUnaryInterceptor(apiKey)),
		grpc.StreamInterceptor(APIKeyStreamInterceptor(apiKey)),
	)
	proto.RegisterGoEdgeInferServiceServer(srv, NewServer(engine, pool))
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(func() {
		srv.Stop()
		_ = lis.Close()
	})
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return lis.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return proto.NewGoEdgeInferServiceClient(conn), conn
}

func withAPIKey(ctx context.Context, key string) context.Context {
	return metadata.AppendToOutgoingContext(ctx, APIKeyMetadataKey, key)
}

func TestGRPCAuthRequired(t *testing.T) {
	client, _ := newBufconnClient(t, "secret-key")
	req := &proto.InferRequest{ModelId: "test_model", InputFloats: []float32{1, 2, 3}, RequestId: "r1"}

	if _, err := client.Infer(context.Background(), req); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("missing key: code=%v err=%v, want Unauthenticated", status.Code(err), err)
	}
	if _, err := client.Infer(withAPIKey(context.Background(), "wrong"), req); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("wrong key: code=%v err=%v, want Unauthenticated", status.Code(err), err)
	}
	resp, err := client.Infer(withAPIKey(context.Background(), "secret-key"), req)
	if err != nil {
		t.Fatalf("valid key rejected: %v", err)
	}
	if resp.GetModelId() != "test_model" || resp.GetError() != "" {
		t.Fatalf("unexpected response: %+v", resp)
	}
}

func TestGRPCStreamAuthRequired(t *testing.T) {
	client, _ := newBufconnClient(t, "secret-key")
	req := &proto.InferRequest{ModelId: "test_model", InputFloats: []float32{1, 2, 3}, RequestId: "r2"}

	stream, err := client.StreamInfer(context.Background())
	if err != nil {
		t.Fatalf("stream create: %v", err)
	}
	if err := stream.Send(req); err != nil {
		t.Fatalf("stream send: %v", err)
	}
	if _, err := stream.Recv(); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("missing stream key: code=%v err=%v, want Unauthenticated", status.Code(err), err)
	}

	authStream, err := client.StreamInfer(withAPIKey(context.Background(), "secret-key"))
	if err != nil {
		t.Fatalf("authorized stream create: %v", err)
	}
	if err := authStream.Send(req); err != nil {
		t.Fatalf("authorized stream send: %v", err)
	}
	resp, err := authStream.Recv()
	if err != nil {
		t.Fatalf("authorized stream recv: %v", err)
	}
	if resp.GetModelId() != "test_model" || resp.GetError() != "" {
		t.Fatalf("unexpected stream response: %+v", resp)
	}
}

func TestGRPCAuthDisabledWhenKeyEmpty(t *testing.T) {
	client, _ := newBufconnClient(t, "")
	resp, err := client.Infer(context.Background(), &proto.InferRequest{ModelId: "test_model", InputFloats: []float32{1}})
	if err != nil {
		t.Fatalf("auth-disabled call failed: %v", err)
	}
	if resp.GetModelId() != "test_model" {
		t.Fatalf("unexpected response: %+v", resp)
	}
}

func TestGRPCReflectionNotRegistered(t *testing.T) {
	_, conn := newBufconnClient(t, "")
	ctx := context.Background()

	v1, err := reflectionv1.NewServerReflectionClient(conn).ServerReflectionInfo(ctx)
	if err != nil {
		t.Fatalf("reflection v1 stream: %v", err)
	}
	if _, err := v1.Recv(); status.Code(err) != codes.Unimplemented {
		t.Fatalf("reflection v1: code=%v err=%v, want Unimplemented", status.Code(err), err)
	}

	v1alpha, err := reflectionv1alpha.NewServerReflectionClient(conn).ServerReflectionInfo(ctx)
	if err != nil {
		t.Fatalf("reflection v1alpha stream: %v", err)
	}
	if _, err := v1alpha.Recv(); status.Code(err) != codes.Unimplemented {
		t.Fatalf("reflection v1alpha: code=%v err=%v, want Unimplemented", status.Code(err), err)
	}
}
