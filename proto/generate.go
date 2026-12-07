// Package proto holds the gRPC API generated from infer.proto.
//
// The generated *.pb.go files are not committed. Regenerate them with
// `go generate ./proto/` (needs protoc, protoc-gen-go and protoc-gen-go-grpc).
package proto

//go:generate protoc --go_out=. --go_opt=paths=source_relative --go-grpc_out=. --go-grpc_opt=paths=source_relative infer.proto
