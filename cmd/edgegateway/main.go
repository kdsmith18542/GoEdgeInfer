// Command edgegateway is a small model-aware OpenAI-compatible edge proxy:
// native tool calls for native-tool models, constrained JSON for non-native
// models, with schema validation and optional repair.
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/kdsmith18542/GoEdgeInfer/internal/gateway"
)

func main() {
	listen := flag.String("listen", ":8090", "address to listen on")
	upstream := flag.String("upstream", "http://127.0.0.1:8080", "llama-server base URL")
	model := flag.String("model", "", "default model name for strategy auto-selection")
	strategy := flag.String("strategy", "auto", "auto, native, constrained_json, or adapted_text")
	repair := flag.Int("repair-attempts", 1, "retry attempts after invalid/missing tool call")
	flag.Parse()

	gw, err := gateway.NewGateway(*upstream, *model, *strategy, *repair)
	if err != nil {
		log.Fatal(err)
	}
	srv := &http.Server{
		Addr:              *listen,
		Handler:           gw.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	fmt.Printf("edgegateway listening on %s -> %s (strategy=%s, repair=%d)\n", *listen, *upstream, *strategy, *repair)
	log.Fatal(srv.ListenAndServe())
}
