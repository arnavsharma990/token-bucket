// Package metrics is a minimal, dependency-free metrics registry with
// Prometheus text exposition and JSON snapshots.
package metrics

import (
	"fmt"
	"io"
	"math"
	"sort"
	"sync"
)

// DefBuckets are the default histogram bucket bounds, in seconds.
var DefBuckets = []float64{0.0001, 0.0005, 0.001, 0.005, 0.01, 0.05, 0.1, 0.5, 1}

// Registry owns a set of named metrics. It is safe for concurrent use.
type Registry struct {
	mu      sync.RWMutex
	metrics []metric
	byName  map[string]metric
}

type metric interface {
	name() string
	help() string
	kind() string
	writeProm(io.Writer)
	value() any
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{byName: make(map[string]metric)}
}

func (r *Registry) register(m metric) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing, ok := r.byName[m.name()]; ok {
		_ = existing
		return
	}
	r.byName[m.name()] = m
	r.metrics = append(r.metrics, m)
}

// Counter returns the counter called name, creating it on first use.
func (r *Registry) Counter(name, help string) *Counter {
	r.mu.RLock()
	existing := r.byName[name]
	r.mu.RUnlock()
	if c, ok := existing.(*Counter); ok {
		return c
	}
	c := &Counter{metricName: name, metricHelp: help}
	r.register(c)
	return c
}

// Gauge returns the gauge called name, creating it on first use.
func (r *Registry) Gauge(name, help string) *Gauge {
	r.mu.RLock()
	existing := r.byName[name]
	r.mu.RUnlock()
	if g, ok := existing.(*Gauge); ok {
		return g
	}
	g := &Gauge{metricName: name, metricHelp: help}
	r.register(g)
	return g
}

// Histogram returns the histogram called name, creating it on first use.
// Empty buckets means DefBuckets.
func (r *Registry) Histogram(name, help string, buckets []float64) *Histogram {
	r.mu.RLock()
	existing := r.byName[name]
	r.mu.RUnlock()
	if h, ok := existing.(*Histogram); ok {
		return h
	}
	h := newHistogram(name, help, buckets)
	r.register(h)
	return h
}

// WritePrometheus renders every metric in Prometheus text format.
func (r *Registry) WritePrometheus(w io.Writer) {
	r.mu.RLock()
	list := make([]metric, len(r.metrics))
	copy(list, r.metrics)
	r.mu.RUnlock()

	for _, m := range list {
		fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n", m.name(), m.help(), m.name(), m.kind())
		m.writeProm(w)
	}
}

// Snapshot returns a JSON-friendly view keyed by metric name.
func (r *Registry) Snapshot() map[string]any {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[string]any, len(r.metrics))
	for _, m := range r.metrics {
		out[m.name()] = m.value()
	}
	return out
}

// Names returns every metric name, sorted.
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.metrics))
	for _, m := range r.metrics {
		out = append(out, m.name())
	}
	sort.Strings(out)
	return out
}

// Counter is a monotonically increasing metric.
type Counter struct {
	metricName string
	metricHelp string
	mu         sync.Mutex
	v          float64
}

// Inc adds one.
func (c *Counter) Inc() { c.Add(1) }

// Add increases the counter by v.
func (c *Counter) Add(v float64) {
	c.mu.Lock()
	c.v += v
	c.mu.Unlock()
}

// Value returns the current count.
func (c *Counter) Value() float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.v
}

func (c *Counter) name() string { return c.metricName }
func (c *Counter) help() string { return c.metricHelp }
func (c *Counter) kind() string { return "counter" }
func (c *Counter) writeProm(w io.Writer) {
	fmt.Fprintf(w, "%s %g\n", c.metricName, c.Value())
}
func (c *Counter) value() any { return c.Value() }

// Gauge is a metric that can go up and down.
type Gauge struct {
	metricName string
	metricHelp string
	mu         sync.Mutex
	v          float64
}

// Set replaces the value.
func (g *Gauge) Set(v float64) {
	g.mu.Lock()
	g.v = v
	g.mu.Unlock()
}

// Add increases the gauge by v (which may be negative).
func (g *Gauge) Add(v float64) {
	g.mu.Lock()
	g.v += v
	g.mu.Unlock()
}

// Inc adds one.
func (g *Gauge) Inc() { g.Add(1) }

// Dec subtracts one.
func (g *Gauge) Dec() { g.Add(-1) }

// Value returns the current value.
func (g *Gauge) Value() float64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.v
}

func (g *Gauge) name() string { return g.metricName }
func (g *Gauge) help() string { return g.metricHelp }
func (g *Gauge) kind() string { return "gauge" }
func (g *Gauge) writeProm(w io.Writer) {
	fmt.Fprintf(w, "%s %g\n", g.metricName, g.Value())
}
func (g *Gauge) value() any { return g.Value() }

// HistogramBucket is one cumulative bucket.
type HistogramBucket struct {
	Le    float64 `json:"le"`
	Count uint64  `json:"count"`
}

// HistogramDetail is the JSON snapshot of a Histogram.
type HistogramDetail struct {
	Count   uint64            `json:"count"`
	Sum     float64           `json:"sum"`
	Average float64           `json:"average"`
	Buckets []HistogramBucket `json:"buckets"`
}

// Histogram summarises an observed distribution.
type Histogram struct {
	metricName string
	metricHelp string
	bounds     []float64
	mu         sync.Mutex
	counts     []uint64
	count      uint64
	sum        float64
}

func newHistogram(name, help string, buckets []float64) *Histogram {
	if len(buckets) == 0 {
		buckets = DefBuckets
	}
	sorted := make([]float64, len(buckets))
	copy(sorted, buckets)
	sort.Float64s(sorted)
	return &Histogram{metricName: name, metricHelp: help, bounds: sorted, counts: make([]uint64, len(sorted))}
}

// Observe records a value.
func (h *Histogram) Observe(v float64) {
	h.mu.Lock()
	h.count++
	h.sum += v
	for i, bound := range h.bounds {
		if v <= bound {
			h.counts[i]++
		}
	}
	h.mu.Unlock()
}

// Count returns the number of observations.
func (h *Histogram) Count() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.count
}

// Sum returns the sum of observations.
func (h *Histogram) Sum() float64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sum
}

// Detail snapshots the histogram.
func (h *Histogram) Detail() HistogramDetail {
	h.mu.Lock()
	defer h.mu.Unlock()
	d := HistogramDetail{Count: h.count, Sum: h.sum, Buckets: make([]HistogramBucket, len(h.bounds))}
	if h.count > 0 {
		d.Average = h.sum / float64(h.count)
	}
	for i, bound := range h.bounds {
		d.Buckets[i] = HistogramBucket{Le: bound, Count: h.counts[i]}
	}
	return d
}

func (h *Histogram) name() string { return h.metricName }
func (h *Histogram) help() string { return h.metricHelp }
func (h *Histogram) kind() string { return "histogram" }
func (h *Histogram) writeProm(w io.Writer) {
	d := h.Detail()
	for _, b := range d.Buckets {
		fmt.Fprintf(w, "%s_bucket{le=%q} %d\n", h.metricName, formatFloat(b.Le), b.Count)
	}
	fmt.Fprintf(w, "%s_bucket{le=\"+Inf\"} %d\n", h.metricName, d.Count)
	fmt.Fprintf(w, "%s_sum %g\n", h.metricName, d.Sum)
	fmt.Fprintf(w, "%s_count %d\n", h.metricName, d.Count)
}
func (h *Histogram) value() any { return h.Detail() }

func formatFloat(f float64) string {
	if f == math.Trunc(f) {
		return fmt.Sprintf("%g", f)
	}
	return fmt.Sprintf("%g", f)
}
