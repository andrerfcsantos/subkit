package batch

import (
	"cmp"
	"math"
	"slices"
	"strings"
)

// Dispatch orders accepted by the --schedule flag.
const (
	// ScheduleLPT hands the longest jobs out first (longest processing time
	// first). Starting the long jobs early keeps short ones available to fill
	// the workers that finish first, so the batch spends less time draining
	// with idle workers at the end.
	ScheduleLPT = "lpt"
	// ScheduleInput dispatches jobs in the order the user listed them.
	ScheduleInput = "input"
)

// NormalizeScheduleMode lowercases and trims mode, defaulting empty to lpt.
func NormalizeScheduleMode(mode string) string {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		return ScheduleLPT
	}
	return mode
}

// ValidScheduleMode reports whether mode is one of the schedule constants.
func ValidScheduleMode(mode string) bool {
	switch mode {
	case ScheduleLPT, ScheduleInput:
		return true
	}
	return false
}

// OrderMatters reports whether dispatch order can change how long a batch
// takes. It cannot when there is at most one job, when a single worker has to
// run everything anyway, or when every job gets a worker of its own: the batch
// then takes the sum or the maximum of the job times regardless of the order
// they start in. Callers use this to skip the cost of measuring job sizes.
func OrderMatters(jobs int, workers int) bool {
	return jobs > 1 && workers > 1 && workers < jobs
}

// LPTOrder returns job indices sorted by descending weight. The sort is stable,
// so equal weights keep their input order and a batch of similarly sized files
// still runs in the order the user listed. Weights that are negative or not
// finite count as zero, putting inputs of unknown size at the back.
//
// Only the ranking of the weights matters, never their magnitude, so any unit
// works as long as every weight shares it.
func LPTOrder(weights []float64) []int {
	order := make([]int, len(weights))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		return cmp.Compare(sanitizeWeight(weights[b]), sanitizeWeight(weights[a]))
	})
	return order
}

func sanitizeWeight(weight float64) float64 {
	if weight < 0 || math.IsNaN(weight) || math.IsInf(weight, 0) {
		return 0
	}
	return weight
}
