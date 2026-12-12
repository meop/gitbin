package parallel

import (
	"context"
	"fmt"
	"sort"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunAllComplete(t *testing.T) {
	tasks := make([]Task[any], 10)
	for i := range tasks {
		tasks[i] = Task[any]{
			Name: fmt.Sprintf("task-%d", i),
			Run:  func() (any, error) { return i, nil },
		}
	}

	results := Run(context.Background(), tasks, 3)
	if len(results) != 10 {
		t.Fatalf("expected 10 results, got %d", len(results))
	}
	for _, r := range results {
		if r.Err != nil {
			t.Errorf("unexpected error for %s: %v", r.Name, r.Err)
		}
	}
}

func TestRunErrorPropagation(t *testing.T) {
	tasks := []Task[any]{
		{Name: "ok", Run: func() (any, error) { return "yes", nil }},
		{Name: "fail", Run: func() (any, error) { return nil, fmt.Errorf("boom") }},
	}

	results := Run(context.Background(), tasks, 2)
	errs := 0
	for _, r := range results {
		if r.Err != nil {
			errs++
		}
	}
	if errs != 1 {
		t.Errorf("expected 1 error, got %d", errs)
	}
}

func TestRunBoundedConcurrency(t *testing.T) {
	var concurrent atomic.Int64
	var maxSeen atomic.Int64

	tasks := make([]Task[any], 20)
	for i := range tasks {
		tasks[i] = Task[any]{
			Name: fmt.Sprintf("t%d", i),
			Run: func() (any, error) {
				cur := concurrent.Add(1)
				for {
					old := maxSeen.Load()
					if cur <= old || maxSeen.CompareAndSwap(old, cur) {
						break
					}
				}
				concurrent.Add(-1)
				return nil, nil
			},
		}
	}

	Run(context.Background(), tasks, 4)

	if maxSeen.Load() > 4 {
		t.Errorf("concurrency exceeded workers: max observed %d", maxSeen.Load())
	}
}

func TestRunCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	tasks := make([]Task[any], 5)
	for i := range tasks {
		tasks[i] = Task[any]{
			Name: fmt.Sprintf("t%d", i),
			Run:  func() (any, error) { return i, nil },
		}
	}

	results := Run(ctx, tasks, 2)
	if len(results) != 5 {
		t.Fatalf("expected 5 results (all reported), got %d", len(results))
	}
}

func TestRunPreservesInputOrder(t *testing.T) {
	// Later tasks finish first, so ordering is shown to be by input index.
	tasks := make([]Task[any], 8)
	for i := range tasks {
		tasks[i] = Task[any]{
			Name: fmt.Sprintf("t%d", i),
			Run: func() (any, error) {
				time.Sleep(time.Duration(len(tasks)-i) * time.Millisecond)
				return i, nil
			},
		}
	}

	results := Run(context.Background(), tasks, 4)
	if len(results) != len(tasks) {
		t.Fatalf("expected %d results, got %d", len(tasks), len(results))
	}
	for i, r := range results {
		if r.Name != fmt.Sprintf("t%d", i) {
			t.Errorf("result[%d].Name = %q, want t%d", i, r.Name, i)
		}
		if v, ok := r.Value.(int); !ok || v != i {
			t.Errorf("result[%d].Value = %v, want %d", i, r.Value, i)
		}
	}
}

func TestRunResultNames(t *testing.T) {
	names := []string{"alpha", "beta", "gamma"}
	tasks := make([]Task[any], len(names))
	for i, n := range names {
		tasks[i] = Task[any]{Name: n, Run: func() (any, error) { return n, nil }}
	}

	results := Run(context.Background(), tasks, 3)
	got := make([]string, len(results))
	for i, r := range results {
		got[i] = r.Name
	}
	sort.Strings(got)
	sort.Strings(names)
	for i := range names {
		if got[i] != names[i] {
			t.Errorf("result names mismatch: got %v, want %v", got, names)
			break
		}
	}
}
