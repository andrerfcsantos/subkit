package batch

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sync"
	"testing"
)

func TestLPTOrderSortsDescendingAndStably(t *testing.T) {
	tests := []struct {
		name    string
		weights []float64
		want    []int
	}{
		{
			name:    "empty",
			weights: nil,
			want:    []int{},
		},
		{
			name:    "descending",
			weights: []float64{3, 100, 40, 7},
			want:    []int{1, 2, 3, 0},
		},
		{
			name:    "ties keep input order",
			weights: []float64{5, 5, 9, 5},
			want:    []int{2, 0, 1, 3},
		},
		{
			name:    "unknown sizes go last",
			weights: []float64{0, 12, 0, 30},
			want:    []int{3, 1, 0, 2},
		},
		{
			name:    "non-finite and negative count as zero",
			weights: []float64{math.NaN(), 4, math.Inf(1), -8},
			want:    []int{1, 0, 2, 3},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := LPTOrder(tt.weights)
			if !slices.Equal(got, tt.want) {
				t.Fatalf("LPTOrder(%v) = %v, want %v", tt.weights, got, tt.want)
			}
		})
	}
}

func TestOrderMatters(t *testing.T) {
	tests := []struct {
		jobs    int
		workers int
		want    bool
	}{
		{jobs: 8, workers: 4, want: true},
		{jobs: 1, workers: 4, want: false},  // nothing to order
		{jobs: 8, workers: 1, want: false},  // one worker runs the sum either way
		{jobs: 4, workers: 4, want: false},  // every job gets its own worker
		{jobs: 4, workers: 16, want: false}, // more workers than jobs
	}

	for _, tt := range tests {
		t.Run(fmt.Sprintf("%dx%d", tt.jobs, tt.workers), func(t *testing.T) {
			if got := OrderMatters(tt.jobs, tt.workers); got != tt.want {
				t.Fatalf("OrderMatters(%d, %d) = %v, want %v", tt.jobs, tt.workers, got, tt.want)
			}
		})
	}
}

func TestRunWithOrderDispatchesInOrderAndKeepsResultsInInputOrder(t *testing.T) {
	jobs := []string{"a", "b", "c", "d"}
	order := []int{2, 0, 3, 1}

	var mu sync.Mutex
	var dispatched []string
	// A single worker makes the dispatch sequence deterministic.
	results, completed := Run(context.Background(), jobs, 1, func(_ context.Context, job string) string {
		mu.Lock()
		dispatched = append(dispatched, job)
		mu.Unlock()
		return job + "!"
	}, WithOrder(order))

	if want := []string{"c", "a", "d", "b"}; !slices.Equal(dispatched, want) {
		t.Fatalf("dispatch order = %v, want %v", dispatched, want)
	}
	if want := []string{"a!", "b!", "c!", "d!"}; !slices.Equal(results, want) {
		t.Fatalf("results = %v, want input order %v", results, want)
	}
	for i, done := range completed {
		if !done {
			t.Fatalf("job %d did not complete", i)
		}
	}
}

func TestRunIgnoresInvalidOrder(t *testing.T) {
	tests := []struct {
		name  string
		order []int
	}{
		{name: "too short", order: []int{1, 0}},
		{name: "too long", order: []int{0, 1, 2, 0}},
		{name: "duplicate index", order: []int{0, 1, 1}},
		{name: "out of range", order: []int{0, 1, 3}},
		{name: "negative index", order: []int{0, 1, -1}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			jobs := []string{"a", "b", "c"}
			var dispatched []string
			results, _ := Run(context.Background(), jobs, 1, func(_ context.Context, job string) string {
				dispatched = append(dispatched, job)
				return job
			}, WithOrder(tt.order))

			if !slices.Equal(dispatched, jobs) {
				t.Fatalf("dispatch order = %v, want fallback to input order %v", dispatched, jobs)
			}
			if !slices.Equal(results, jobs) {
				t.Fatalf("results = %v, want %v", results, jobs)
			}
		})
	}
}

func TestNormalizeAndValidateScheduleMode(t *testing.T) {
	if got := NormalizeScheduleMode("  "); got != ScheduleLPT {
		t.Fatalf("NormalizeScheduleMode(blank) = %q, want %q", got, ScheduleLPT)
	}
	if got := NormalizeScheduleMode(" INPUT "); got != ScheduleInput {
		t.Fatalf("NormalizeScheduleMode(INPUT) = %q, want %q", got, ScheduleInput)
	}
	if !ValidScheduleMode(ScheduleLPT) || !ValidScheduleMode(ScheduleInput) {
		t.Fatal("schedule constants must validate")
	}
	if ValidScheduleMode("longest") {
		t.Fatal("unknown schedule mode must not validate")
	}
}
