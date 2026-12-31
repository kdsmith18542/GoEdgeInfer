package grpcapi

import (
	"context"
	"crypto/subtle"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// APIKeyMetadataKey is the gRPC metadata key carrying the API key, mirroring
// the HTTP X-API-Key header.
const APIKeyMetadataKey = "x-api-key"

// APIKeyUnaryInterceptor enforces x-api-key metadata on unary RPCs when
// expectedKey is non-empty. An empty expectedKey mirrors HTTP auth-disabled
// mode (no API key configured).
func APIKeyUnaryInterceptor(expectedKey string) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if err := authorizeGRPC(ctx, expectedKey); err != nil {
			return nil, err
		}
		return handler(ctx, req)
	}
}

// APIKeyStreamInterceptor enforces x-api-key metadata on streaming RPCs when
// expectedKey is non-empty.
func APIKeyStreamInterceptor(expectedKey string) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if err := authorizeGRPC(ss.Context(), expectedKey); err != nil {
			return err
		}
		return handler(srv, ss)
	}
}

func authorizeGRPC(ctx context.Context, expectedKey string) error {
	if expectedKey == "" {
		return nil
	}
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return status.Error(codes.Unauthenticated, "missing x-api-key metadata")
	}
	vals := md.Get(APIKeyMetadataKey)
	if len(vals) != 1 || strings.TrimSpace(vals[0]) == "" {
		return status.Error(codes.Unauthenticated, "missing x-api-key metadata")
	}
	got := strings.TrimSpace(vals[0])
	if subtle.ConstantTimeCompare([]byte(got), []byte(expectedKey)) != 1 {
		return status.Error(codes.Unauthenticated, "invalid api key")
	}
	return nil
}
