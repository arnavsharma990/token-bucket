// Command tbctl is the offline toolbox for the token bucket library:
// visualise a limiter's decisions, run one check, simulate request patterns,
// benchmark throughput and list algorithms.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	tokenbucket "github.com/arnavsharma990/token-bucket"
)

// Injected at build time with -ldflags "-X main.version=...".
var version = "dev"

const usage = `tbctl - token bucket toolbox

Usage:
  tbctl <command> [flags]

Commands:
  demo        Print an ASCII timeline of decisions for a request pattern
  check       Run one check against a limiter
  simulate    Summarise a simulation (allowed/denied/retry)
  bench       Benchmark memory-backed limiter throughput
  algorithms  List the built-in algorithms
  version     Print the version
  help        Show this help

Run "tbctl <command> -h" for command flags.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Print(usage)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]

	var err error
	switch cmd {
	case "demo":
		err = runDemo(args)
	case "check":
		err = runCheck(args)
	case "simulate":
		err = runSimulate(args)
	case "bench":
		err = runBench(args)
	case "algorithms":
		runAlgorithms()
	case "version", "-version", "--version":
		fmt.Printf("tbctl %s\n", version)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

/* -------------------------------------------------------------------------- */
/* Helpers                                                                     */
/* -------------------------------------------------------------------------- */

func parseAlgorithm(name string) (tokenbucket.Algorithm, error) {
	algo, ok := tokenbucket.AlgorithmByName(name)
	if !ok {
		return nil, fmt.Errorf("unknown algorithm %q (see tbctl algorithms)", name)
	}
	return algo, nil
}

func config(capacity, refill float64, windowMS int) tokenbucket.Config {
	return tokenbucket.Config{
		Capacity:   capacity,
		RefillRate: refill,
		Window:     time.Duration(windowMS) * time.Millisecond,
	}
}

/* -------------------------------------------------------------------------- */
/* tbctl demo                                                                 */
/* -------------------------------------------------------------------------- */

func runDemo(args []string) error {
	fs := flag.NewFlagSet("demo", flag.ExitOnError)
	algorithmName := fs.String("algorithm", "token-bucket", "algorithm name")
	capacity := fs.Float64("capacity", 10, "capacity")
	refill := fs.Float64("refill", 1, "refill per second")
	windowMS := fs.Int("window", 1000, "window in ms for windowed algorithms")
	requests := fs.Int("requests", 40, "number of requests")
	intervalMS := fs.Int("interval", 100, "ms between requests")
	cost := fs.Float64("cost", 1, "cost per request")
	if err := fs.Parse(args); err != nil {
		return err
	}
	algo, err := parseAlgorithm(*algorithmName)
	if err != nil {
		return err
	}
	cfg := config(*capacity, *refill, *windowMS)
	if err := cfg.Validate(); err != nil {
		return err
	}

	steps := tokenbucket.Simulate(cfg, algo, *requests, time.Duration(*intervalMS)*time.Millisecond, *cost, time.Unix(1_700_000_000, 0))
	if len(steps) == 0 {
		return fmt.Errorf("no steps")
	}

	allowed, denied := 0, 0
	var lines strings.Builder
	for _, step := range steps {
		mark := "✓"
		if !step.Allowed {
			mark = "✗"
			denied++
		} else {
			allowed++
		}
		barWidth := 24
		filled := int(float64(barWidth) * step.Remaining / cfg.Capacity)
		if filled < 0 {
			filled = 0
		}
		if filled > barWidth {
			filled = barWidth
		}
		bar := strings.Repeat("█", filled) + strings.Repeat("·", barWidth-filled)
		retry := ""
		if !step.Allowed && step.RetryAfterMs >= 0 {
			retry = fmt.Sprintf(" retry %dms", step.RetryAfterMs)
		}
		fmt.Fprintf(&lines, "%4dms %s [%s] %6.2f%s\n", step.AtMs, mark, bar, step.Remaining, retry)
	}

	fmt.Printf("algorithm %s · capacity %g · refill %g/s · cost %g\n", algo.Name(), cfg.Capacity, cfg.RefillRate, *cost)
	fmt.Printf("request every %dms · %d requests\n\n", *intervalMS, *requests)
	fmt.Print(lines.String())
	fmt.Printf("\nallowed %d · denied %d\n", allowed, denied)
	return nil
}

/* -------------------------------------------------------------------------- */
/* tbctl check                                                                */
/* -------------------------------------------------------------------------- */

func runCheck(args []string) error {
	fs := flag.NewFlagSet("check", flag.ExitOnError)
	algorithmName := fs.String("algorithm", "token-bucket", "algorithm name")
	capacity := fs.Float64("capacity", 10, "capacity")
	refill := fs.Float64("refill", 1, "refill per second")
	windowMS := fs.Int("window", 1000, "window in ms")
	cost := fs.Float64("cost", 1, "cost of the request")
	used := fs.Int("used", 0, "requests already made (to simulate an existing bucket)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	algo, err := parseAlgorithm(*algorithmName)
	if err != nil {
		return err
	}
	cfg := config(*capacity, *refill, *windowMS)
	if err := cfg.Validate(); err != nil {
		return err
	}

	state := algo.InitialState(cfg, time.Now())
	for i := 0; i < *used; i++ {
		state, _ = algo.Consume(cfg, state, time.Now(), 1)
	}
	_, res := algo.Consume(cfg, state, time.Now(), *cost)

	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintf(w, "algorithm\t%s\n", algo.Name())
	fmt.Fprintf(w, "allowed\t%v\n", res.Allowed)
	fmt.Fprintf(w, "remaining\t%.2f of %.2f\n", res.Remaining, res.Limit)
	fmt.Fprintf(w, "retry after\t%v\n", res.RetryAfter)
	fmt.Fprintf(w, "reset after\t%v\n", res.ResetAfter)
	_ = w.Flush()
	return nil
}

/* -------------------------------------------------------------------------- */
/* tbctl simulate                                                             */
/* -------------------------------------------------------------------------- */

func runSimulate(args []string) error {
	fs := flag.NewFlagSet("simulate", flag.ExitOnError)
	algorithmName := fs.String("algorithm", "token-bucket", "algorithm name")
	capacity := fs.Float64("capacity", 10, "capacity")
	refill := fs.Float64("refill", 1, "refill per second")
	windowMS := fs.Int("window", 1000, "window in ms")
	requests := fs.Int("requests", 100, "number of requests")
	intervalMS := fs.Int("interval", 50, "ms between requests")
	cost := fs.Float64("cost", 1, "cost per request")
	if err := fs.Parse(args); err != nil {
		return err
	}
	algo, err := parseAlgorithm(*algorithmName)
	if err != nil {
		return err
	}
	cfg := config(*capacity, *refill, *windowMS)
	if err := cfg.Validate(); err != nil {
		return err
	}

	steps := tokenbucket.Simulate(cfg, algo, *requests, time.Duration(*intervalMS)*time.Millisecond, *cost, time.Now())
	allowed := 0
	var peakRetry int64
	for _, step := range steps {
		if step.Allowed {
			allowed++
		}
		if step.RetryAfterMs > peakRetry {
			peakRetry = step.RetryAfterMs
		}
	}
	totalMs := int64(*requests-1) * int64(*intervalMS)
	effectiveRPS := 0.0
	if totalMs > 0 {
		effectiveRPS = float64(allowed) / (float64(totalMs) / 1000)
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintf(w, "algorithm\t%s\n", algo.Name())
	fmt.Fprintf(w, "requests\t%d over %dms\n", *requests, totalMs)
	fmt.Fprintf(w, "allowed\t%d\n", allowed)
	fmt.Fprintf(w, "denied\t%d\n", *requests-allowed)
	fmt.Fprintf(w, "effective rate\t%.2f req/s\n", effectiveRPS)
	fmt.Fprintf(w, "peak retry after\t%dms\n", peakRetry)
	_ = w.Flush()
	return nil
}

/* -------------------------------------------------------------------------- */
/* tbctl bench                                                                */
/* -------------------------------------------------------------------------- */

func runBench(args []string) error {
	fs := flag.NewFlagSet("bench", flag.ExitOnError)
	iterations := fs.Int("iters", 200000, "iterations")
	keys := fs.Int("keys", 256, "distinct keys")
	if err := fs.Parse(args); err != nil {
		return err
	}

	store := tokenbucket.NewMemoryStore(tokenbucket.WithMemoryJanitorInterval(0))
	defer store.Close()
	limiter, err := tokenbucket.New(store, tokenbucket.Config{Capacity: 1e9, RefillRate: 1e9})
	if err != nil {
		return err
	}
	ctx := context.Background()
	keyList := make([]string, *keys)
	for i := range keyList {
		keyList[i] = fmt.Sprintf("key:%d", i)
	}

	start := time.Now()
	for i := 0; i < *iterations; i++ {
		if _, err := limiter.Allow(ctx, keyList[i%len(keyList)]); err != nil {
			return err
		}
	}
	elapsed := time.Since(start)

	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintf(w, "iterations\t%d\n", *iterations)
	fmt.Fprintf(w, "distinct keys\t%d\n", *keys)
	fmt.Fprintf(w, "elapsed\t%v\n", elapsed.Round(time.Millisecond))
	fmt.Fprintf(w, "time per op\t%.0f ns\n", float64(elapsed.Nanoseconds())/float64(*iterations))
	fmt.Fprintf(w, "throughput\t%.0f ops/sec\n", float64(*iterations)/elapsed.Seconds())
	_ = w.Flush()
	return nil
}

/* -------------------------------------------------------------------------- */
/* tbctl algorithms                                                           */
/* -------------------------------------------------------------------------- */

func runAlgorithms() {
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tPARAMETERS")
	for _, algo := range tokenbucket.Algorithms() {
		params := "capacity, refill rate"
		switch algo.Name() {
		case "fixed-window", "sliding-window":
			params = "capacity (per window), window"
		case "leaky-bucket":
			params = "queue capacity, drain rate"
		case "gcra":
			params = "burst, requests per second"
		}
		fmt.Fprintf(w, "%s\t%s\n", algo.Name(), params)
	}
	_ = w.Flush()
}
