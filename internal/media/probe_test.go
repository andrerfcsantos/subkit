package media

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestProbeDurationReadsContainerDuration(t *testing.T) {
	dir := t.TempDir()
	ffprobe := installFakeFFprobe(t, dir)
	input := writeProbeInput(t, dir, "clip.mp4", 64, "12.5")

	duration, err := ProbeDuration(context.Background(), ffprobe, input)
	if err != nil {
		t.Fatal(err)
	}
	if duration != 12.5 {
		t.Fatalf("duration = %v, want 12.5", duration)
	}
}

func TestProbeDurationRejectsContainerWithoutDuration(t *testing.T) {
	dir := t.TempDir()
	ffprobe := installFakeFFprobe(t, dir)
	input := writeProbeInput(t, dir, "clip.mp4", 64, "")

	if _, err := ProbeDuration(context.Background(), ffprobe, input); err == nil {
		t.Fatal("expected an error for a container without a usable duration")
	} else if errors.Is(err, ErrProbeUnavailable) {
		t.Fatalf("per-file failure must not report the probe as unavailable: %v", err)
	}
}

func TestProbeDurationReportsMissingFFprobe(t *testing.T) {
	dir := t.TempDir()
	input := writeProbeInput(t, dir, "clip.mp4", 64, "10")

	// A path that does not exist fails at spawn on Unix and at extension lookup
	// on Windows; a bare name fails the PATH lookup everywhere. Both mean no
	// input can ever be probed, so both have to report the same way.
	for _, ffprobe := range []string{filepath.Join(dir, "no-such-ffprobe"), "subkit-no-such-ffprobe"} {
		_, err := ProbeDuration(context.Background(), ffprobe, input)
		if !errors.Is(err, ErrProbeUnavailable) {
			t.Fatalf("ProbeDuration(%q) error = %v, want ErrProbeUnavailable", ffprobe, err)
		}
	}
}

func TestEstimateWeightsUsesDurationsWhenEveryInputProbes(t *testing.T) {
	dir := t.TempDir()
	ffprobe := installFakeFFprobe(t, dir)
	// Sizes deliberately rank the opposite way from the durations, so a result
	// that matches the durations proves sizes were not consulted.
	inputs := []string{
		writeProbeInput(t, dir, "short-but-huge.mp4", 4096, "5"),
		writeProbeInput(t, dir, "long-but-tiny.mp4", 16, "90"),
	}

	weights := EstimateWeights(context.Background(), ffprobe, inputs, 4)
	if want := []float64{5, 90}; !slices.Equal(weights, want) {
		t.Fatalf("weights = %v, want durations %v", weights, want)
	}
	if order := lptOrder(weights); !slices.Equal(order, []int{1, 0}) {
		t.Fatalf("order = %v, want the longer file first", order)
	}
}

func TestEstimateWeightsFallsBackToSizesWhenNothingProbes(t *testing.T) {
	dir := t.TempDir()
	inputs := []string{
		writeProbeInput(t, dir, "small.mp4", 100, "10"),
		writeProbeInput(t, dir, "large.mp4", 900, "20"),
	}

	// No ffprobe at all: every input fails the same way, so the weights stay in
	// the single consistent unit of bytes.
	weights := EstimateWeights(context.Background(), filepath.Join(dir, "no-such-ffprobe"), inputs, 4)
	if want := []float64{100, 900}; !slices.Equal(weights, want) {
		t.Fatalf("weights = %v, want sizes %v", weights, want)
	}
}

func TestEstimateWeightsReconcilesMixedUnitsWithMedianBitrate(t *testing.T) {
	dir := t.TempDir()
	ffprobe := installFakeFFprobe(t, dir)
	inputs := []string{
		writeProbeInput(t, dir, "a.mp4", 100, "10"), // 10 bytes/second
		writeProbeInput(t, dir, "b.mp4", 300, "30"), // 10 bytes/second
		writeProbeInput(t, dir, "unreadable.mp4", 500, ""),
		writeProbeInput(t, dir, "outlier.mp4", 10000, "10"), // 1000 bytes/second
	}

	weights := EstimateWeights(context.Background(), ffprobe, inputs, 4)

	// The median bitrate is 10 bytes/second, so the unreadable 500 byte file is
	// worth roughly 50 seconds. Taking the mean instead would have let the
	// outlier drag that estimate down to about 1.5 seconds.
	want := []float64{10, 30, 50, 10}
	if !slices.Equal(weights, want) {
		t.Fatalf("weights = %v, want %v", weights, want)
	}
	if order := lptOrder(weights); !slices.Equal(order, []int{2, 1, 0, 3}) {
		t.Fatalf("order = %v, want the size-estimated file scheduled first", order)
	}
}

func TestEstimateWeightsReturnsNilForNoInputs(t *testing.T) {
	if weights := EstimateWeights(context.Background(), "", nil, 4); weights != nil {
		t.Fatalf("weights = %v, want nil", weights)
	}
}

func TestEstimateWeightsReturnsNilWhenCancelled(t *testing.T) {
	dir := t.TempDir()
	ffprobe := installFakeFFprobe(t, dir)
	input := writeProbeInput(t, dir, "clip.mp4", 64, "10")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if weights := EstimateWeights(ctx, ffprobe, []string{input, input}, 4); weights != nil {
		t.Fatalf("weights = %v, want nil for a cancelled context", weights)
	}
}

// lptOrder mirrors batch.LPTOrder so this package can assert on the schedule a
// set of weights produces without importing the batch package.
func lptOrder(weights []float64) []int {
	order := make([]int, len(weights))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		switch {
		case weights[a] > weights[b]:
			return -1
		case weights[a] < weights[b]:
			return 1
		default:
			return 0
		}
	})
	return order
}

// writeProbeInput creates an input of an exact size alongside the sidecar file
// the fake ffprobe reads its duration from. An empty duration stands for a
// container that does not advertise one.
func writeProbeInput(t *testing.T, dir string, name string, size int, duration string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
	if duration != "" {
		if err := os.WriteFile(path+".duration", []byte(duration), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func installFakeFFprobe(t *testing.T, dir string) string {
	t.Helper()
	t.Setenv(probeHelperEnv, "1")
	t.Setenv(probeBinaryEnv, os.Args[0])
	if runtime.GOOS == "windows" {
		path := filepath.Join(dir, "ffprobe.bat")
		script := fmt.Sprintf("@echo off\r\n\"%%%s%%\" -test.run=TestProbeHelperProcess -- %%*\r\n", probeBinaryEnv)
		if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	path := filepath.Join(dir, "ffprobe")
	script := fmt.Sprintf("#!/bin/sh\nexec \"$%s\" -test.run=TestProbeHelperProcess -- \"$@\"\n", probeBinaryEnv)
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

const (
	probeHelperEnv = "SUBKIT_PROBE_TEST_HELPER"
	probeBinaryEnv = "SUBKIT_PROBE_TEST_BINARY"
)

// TestProbeHelperProcess stands in for ffprobe. It prints the duration recorded
// in the input's sidecar file, mimicking ffprobe's bare-value output format, and
// reports N/A for inputs that have none.
func TestProbeHelperProcess(t *testing.T) {
	if os.Getenv(probeHelperEnv) != "1" {
		return
	}

	input := os.Args[len(os.Args)-1]
	duration, err := os.ReadFile(input + ".duration")
	if err != nil {
		// ffprobe prints N/A and still exits zero for a container that parses
		// but has no duration recorded.
		fmt.Println("N/A")
		os.Exit(0)
	}
	fmt.Println(strings.TrimSpace(string(duration)))
	os.Exit(0)
}
