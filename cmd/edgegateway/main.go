// Command edgegateway is a small model-aware OpenAI-compatible edge proxy:
// native tool calls for native-tool models, constrained JSON for non-native
// models, with schema validation, optional repair, and an optional allowlisted
// server-side tool loop.
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/kdsmith18542/GoEdgeInfer/internal/gateway"
)

func main() {
	listen := flag.String("listen", ":8090", "address to listen on")
	upstream := flag.String("upstream", "http://127.0.0.1:8080", "llama-server base URL")
	model := flag.String("model", "", "default model name for strategy auto-selection")
	strategy := flag.String("strategy", "auto", "auto, native, constrained_json, or adapted_text")
	repair := flag.Int("repair-attempts", 1, "retry attempts after invalid/missing tool call")
	executeTools := flag.Bool("execute-tools", false, "enable allowlisted server-side tool execution loop")
	builtinTools := flag.String("builtin-tools", "echo,get_time", "comma-separated built-in tools to allow when --execute-tools is set")
	approvalTools := flag.String("approval-tools", "", "comma-separated tool names requiring human approval (not auto-executed)")
	maxToolRounds := flag.Int("max-tool-rounds", 3, "maximum server-side tool execution rounds")
	maxTools := flag.Int("max-tools", 0, "select at most N lexically relevant tools for the last user message (0 = off)")
	recoverMissedCalls := flag.Bool("recover-missed-calls", false, "when tool_choice is auto and a native reply has no tool call, check whether one was needed and retry (adds 1-2 upstream requests per checked reply)")
	verifyGrounding := flag.Bool("verify-grounding", false, "verify final answers include salient facts from executed tool results")
	groundingRetries := flag.Int("grounding-retries", 1, "correction attempts when --verify-grounding detects missing facts")
	flag.Parse()

	gw, err := gateway.NewGateway(*upstream, *model, *strategy, *repair)
	if err != nil {
		log.Fatal(err)
	}
	gw.ExecuteTools = *executeTools
	gw.MaxToolRounds = *maxToolRounds
	gw.MaxTools = *maxTools
	gw.RecoverMissedCalls = *recoverMissedCalls
	gw.VerifyGrounding = *verifyGrounding
	gw.GroundingRetries = *groundingRetries
	if *executeTools && strings.TrimSpace(*builtinTools) != "" {
		var names []string
		for _, n := range strings.Split(*builtinTools, ",") {
			if n = strings.TrimSpace(n); n != "" {
				names = append(names, n)
			}
		}
		if err := gw.RegisterBuiltinTools(names...); err != nil {
			log.Fatal(err)
		}
	}
	if *approvalTools != "" {
		var names []string
		for _, n := range strings.Split(*approvalTools, ",") {
			if n = strings.TrimSpace(n); n != "" {
				names = append(names, n)
			}
		}
		gw.RequireApproval(names...)
	}
	srv := &http.Server{
		Addr:              *listen,
		Handler:           gw.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	fmt.Printf("edgegateway listening on %s -> %s (strategy=%s, repair=%d, execute-tools=%v, builtins=%s, approval-tools=%s, max-rounds=%d, max-tools=%d, recover-missed-calls=%v, verify-grounding=%v, grounding-retries=%d)\n",
		*listen, *upstream, *strategy, *repair, *executeTools, *builtinTools, *approvalTools, *maxToolRounds, *maxTools, *recoverMissedCalls, *verifyGrounding, *groundingRetries)
	log.Fatal(srv.ListenAndServe())
}
