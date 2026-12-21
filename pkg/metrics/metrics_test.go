package metrics

import (
	"bytes"
	"strings"
	"sync"
	"testing"
)

func TestCounterGaugeHistogram(t *testing.T) {
	reg := NewRegistry()

	c := reg.Counter("requests_total", "Requests")
	c.Inc()
	c.Add(4)
	if c.Value() != 5 {
		t.Fatalf("counter = %v", c.Value())
	}

	g := reg.Gauge("inflight", "In flight")
	g.Set(3)
	g.Inc()
	g.Dec()
	g.Dec()
	g.Add(2.5)
	if g.Value() != 4.5 {
		t.Fatalf("gauge = %v", g.Value())
	}

	h := reg.Histogram("latency_seconds", "Latency", []float64{0.1, 0.5, 1})
	h.Observe(0.05)
	h.Observe(0.2)
	h.Observe(2)
	d := h.Detail()
	if d.Count != 3 || d.Buckets[0].Count != 1 || d.Buckets[1].Count != 2 || d.Buckets[2].Count != 2 {
		t.Fatalf("histogram = %+v", d)
	}
	if d.Sum < 2.24 || d.Sum > 2.26 {
		t.Fatalf("sum = %v", d.Sum)
	}
}

func TestRegistryIdempotent(t *testing.T) {
	reg := NewRegistry()
	if reg.Counter("c", "help") != reg.Counter("c", "help") {
		t.Fatal("Counter returned different instances")
	}
	if reg.Gauge("g", "help") != reg.Gauge("g", "help") {
		t.Fatal("Gauge returned different instances")
	}
	if reg.Histogram("h", "help", nil) != reg.Histogram("h", "help", nil) {
		t.Fatal("Histogram returned different instances")
	}
}

func TestPrometheusExposition(t *testing.T) {
	reg := NewRegistry()
	reg.Counter("a_total", "A counter").Add(3)
	reg.Gauge("b_current", "A gauge").Set(1.5)
	reg.Histogram("c_seconds", "A histogram", []float64{1}).Observe(0.5)
	reg.Histogram("c_seconds", "A histogram", []float64{1}).Observe(2)

	var buf bytes.Buffer
	reg.WritePrometheus(&buf)
	out := buf.String()

	for _, want := range []string{
		"# HELP a_total A counter",
		"# TYPE a_total counter",
		"a_total 3",
		"# TYPE b_current gauge",
		"b_current 1.5",
		"c_seconds_bucket{le=\"1\"} 1",
		"c_seconds_bucket{le=\"+Inf\"} 2",
		"c_seconds_count 2",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
}

func TestSnapshotAndNames(t *testing.T) {
	reg := NewRegistry()
	reg.Counter("z_total", "Z").Inc()
	reg.Gauge("a_gauge", "A").Set(2)
	reg.Histogram("m_seconds", "M", []float64{1}).Observe(0.5)

	names := reg.Names()
	if len(names) != 3 || names[0] != "a_gauge" || names[2] != "z_total" {
		t.Fatalf("names = %v", names)
	}
	snap := reg.Snapshot()
	if snap["z_total"].(float64) != 1 || snap["a_gauge"].(float64) != 2 {
		t.Fatalf("snapshot = %v", snap)
	}
	if detail, ok := snap["m_seconds"].(HistogramDetail); !ok || detail.Count != 1 {
		t.Fatalf("histogram snapshot = %#v", snap["m_seconds"])
	}
}

func TestConcurrentUpdates(t *testing.T) {
	reg := NewRegistry()
	c := reg.Counter("c", "c")
	h := reg.Histogram("h", "h", nil)
	g := reg.Gauge("g", "g")

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				c.Inc()
				h.Observe(0.01)
				g.Inc()
				g.Dec()
				_ = reg.Snapshot()
			}
		}()
	}
	wg.Wait()

	if c.Value() != 1600 || h.Count() != 1600 {
		t.Fatalf("counter = %v, histogram = %d", c.Value(), h.Count())
	}
}
