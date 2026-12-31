package main

import (
	"context"
	"os"

	"github.com/kdsmith18542/GoEdgeInfer/internal/app"
	"github.com/kdsmith18542/GoEdgeInfer/internal/inference"
	"github.com/kdsmith18542/GoEdgeInfer/pkg/logging"
)

// Run is the main entrypoint for the server. It is factored out for testability.
// exitFunc allows tests to override os.Exit.
func Run(exitFunc func(int)) {
	server, err := app.NewServer()
	if err != nil {
		logging.Fatal("Failed to initialize server", "error", err)
		exitFunc(1)
		return
	}
	defer server.ShutdownFunc()
	defer func() {
		if server.Tracer != nil {
			if err := server.Tracer.Shutdown(context.TODO()); err != nil {
				logging.Error("Error shutting down tracer provider", "error", err)
			}
		}
	}()
	server.Start()
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--model-worker" {
		in := os.NewFile(3, "model-worker-in")
		out := os.NewFile(4, "model-worker-out")
		if in == nil || out == nil {
			logging.Error("model worker requires protocol file descriptors 3 and 4")
			os.Exit(2)
		}
		if err := inference.RunSubprocessWorker(in, out); err != nil {
			logging.Error("model worker failed", "error", err)
			os.Exit(1)
		}
		return
	}
	Run(os.Exit)
}
