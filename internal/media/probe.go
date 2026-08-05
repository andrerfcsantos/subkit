package media

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// probeTimeout bounds a single ffprobe metadata read. Reading container
	// metadata is quick even for very large files, so an input that takes
	// longer than this is one we would rather weigh by its size than keep a
	// batch waiting on.
	probeTimeout = 2 * time.Second

	// probeConcurrencyFloor is the minimum number of concurrent probes. Probing
	// only reads container headers, so it can run wider than the batch itself
	// without competing for the CPU the real work needs.
	probeConcurrencyFloor = 8
)

// ErrProbeUnavailable reports that the ffprobe executable could not be started
// at all. Every other input would fail the same way, so callers stop probing
// instead of paying for one failed process per file.
var ErrProbeUnavailable = errors.New("ffprobe is not available")

// ProbeDuration returns the running length of the media at path in seconds,
// read from the container metadata. It is deliberately the cheapest probe
// available: no stream inspection and no decoding. Containers that do not
// advertise a usable duration report an error rather than a zero length.
//
// An empty ffprobePath resolves ffprobe from PATH.
func ProbeDuration(ctx context.Context, ffprobePath string, path string) (float64, error) {
	if ffprobePath == "" {
		ffprobePath = "ffprobe"
	}

	probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	out, err := exec.CommandContext(probeCtx, ffprobePath,
		"-v", "error",
		"-show_entries", "format=duration",
		"-of", "default=noprint_wrappers=1:nokey=1",
		path,
	).Output()
	if err != nil {
		if probeStartFailed(err) {
			return 0, fmt.Errorf("%w: %s", ErrProbeUnavailable, ffprobePath)
		}
		return 0, fmt.Errorf("probing %s: %w", path, err)
	}

	duration, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil || duration <= 0 || math.IsInf(duration, 0) || math.IsNaN(duration) {
		return 0, fmt.Errorf("probing %s: container does not expose a usable duration", path)
	}
	return duration, nil
}

// probeStartFailed reports whether err means ffprobe never ran, as opposed to
// running and reporting a problem with one input. Failing to look the
// executable up yields an *exec.Error, and failing to spawn it yields an
// *fs.PathError; a process that started and exited non-zero yields an
// *exec.ExitError instead, which is a per-file result.
func probeStartFailed(err error) bool {
	var lookupErr *exec.Error
	var pathErr *fs.PathError
	return errors.As(err, &lookupErr) || errors.As(err, &pathErr)
}

// EstimateWeights approximates the relative processing cost of each input so a
// batch can schedule its longest jobs first. Running length is the best proxy
// available: audio extraction, transcription, and decoding all scale with it.
// Where a duration cannot be read, the file size stands in.
//
// The two units only have to be reconciled when one batch mixes them. Longest
// processing time scheduling compares weights and never sums them, so a batch
// where every duration was read (all seconds) and one where none were (all
// bytes) each produce a correct order under their own consistent scale. Only
// the mixed case needs a conversion, and it uses the median bytes per second of
// the inputs that did probe, which keeps the estimate anchored to this batch's
// own material rather than to a guessed bitrate.
//
// Estimation never fails: anything that cannot be measured weighs zero and is
// simply scheduled last. A nil result means there is nothing to schedule.
func EstimateWeights(ctx context.Context, ffprobePath string, paths []string, concurrency int) []float64 {
	if len(paths) == 0 {
		return nil
	}

	durations := probeDurations(ctx, ffprobePath, paths, concurrency)
	if ctx.Err() != nil {
		return nil
	}

	probed := 0
	for _, duration := range durations {
		if duration > 0 {
			probed++
		}
	}
	if probed == len(paths) {
		return durations
	}

	// Sizes are only needed once something has failed to probe.
	sizes := fileSizes(paths)
	bytesPerSecond, ok := medianBytesPerSecond(durations, sizes)
	if probed == 0 || !ok {
		// Nothing to reconcile, or nothing usable to reconcile with. Either way
		// sizes alone are a single consistent scale.
		weights := make([]float64, len(paths))
		for i, size := range sizes {
			weights[i] = float64(size)
		}
		return weights
	}

	weights := make([]float64, len(paths))
	for i, duration := range durations {
		if duration > 0 {
			weights[i] = duration
			continue
		}
		weights[i] = float64(sizes[i]) / bytesPerSecond
	}
	return weights
}

// probeDurations reads every input's duration concurrently, leaving a zero
// behind for each one that could not be probed.
func probeDurations(ctx context.Context, ffprobePath string, paths []string, concurrency int) []float64 {
	durations := make([]float64, len(paths))
	workers := min(max(concurrency, probeConcurrencyFloor), len(paths))

	var unavailable atomic.Bool
	indexes := make(chan int)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for index := range indexes {
				if unavailable.Load() || ctx.Err() != nil {
					continue
				}
				duration, err := ProbeDuration(ctx, ffprobePath, paths[index])
				if err != nil {
					if errors.Is(err, ErrProbeUnavailable) {
						unavailable.Store(true)
					}
					continue
				}
				durations[index] = duration
			}
		}()
	}
	for index := range paths {
		indexes <- index
	}
	close(indexes)

	wg.Wait()
	return durations
}

// medianBytesPerSecond derives this batch's typical bitrate from the inputs
// that reported both a duration and a size. The median rather than the mean, so
// one outlier cannot skew the size estimate for every unprobed input.
func medianBytesPerSecond(durations []float64, sizes []int64) (float64, bool) {
	var rates []float64
	for i, duration := range durations {
		if duration > 0 && sizes[i] > 0 {
			rates = append(rates, float64(sizes[i])/duration)
		}
	}
	if len(rates) == 0 {
		return 0, false
	}

	slices.Sort(rates)
	middle := len(rates) / 2
	if len(rates)%2 == 1 {
		return rates[middle], true
	}
	return (rates[middle-1] + rates[middle]) / 2, true
}

// fileSizes reports each input's size, using zero for anything that cannot be
// stat'd. A file that disappeared will fail as soon as it is dispatched, so
// weighing it zero and running it last costs nothing.
func fileSizes(paths []string) []int64 {
	sizes := make([]int64, len(paths))
	for i, path := range paths {
		if info, err := os.Stat(path); err == nil {
			sizes[i] = info.Size()
		}
	}
	return sizes
}
