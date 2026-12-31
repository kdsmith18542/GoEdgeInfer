package metrics

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"
)

func TestRegisterSysMetrics_Idempotent(t *testing.T) {
	RegisterSysMetrics()
	RegisterSysMetrics() // should not panic
}

func TestUpdateSysMetrics(t *testing.T) {
	updateSysMetrics() // should not panic
}

func TestRegisterSysMetrics_ExposedInRegistry(t *testing.T) {
	RegisterSysMetrics()
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	got := map[string]bool{}
	for _, f := range families {
		got[f.GetName()] = true
	}
	for _, name := range []string{
		"goedgeinfer_cpu_usage_percent",
		"goedgeinfer_mem_usage_bytes",
		"goedgeinfer_disk_usage_bytes",
	} {
		if !got[name] {
			t.Errorf("metric family %s not registered", name)
		}
	}
}
