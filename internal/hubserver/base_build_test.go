package hubserver

import (
	"strings"
	"testing"
	"time"
)

func TestBaseBuildLogKeepsRawLocalTailAcrossJobs(t *testing.T) {
	var b baseBuild
	b.set("install", "正在安装 Linux 基础软件包")
	b.observeJob(baseJob{ID: "start-1", Kind: "start", Log: "Get:1 packages\npassword=local-visible\n"})
	b.observeJob(baseJob{ID: "start-1", Kind: "start", Log: "Get:1 packages\npassword=local-visible\nSetting up python3\n"})
	b.observeJob(baseJob{ID: "check-2", Kind: "check", Log: "network check passed\n"})

	if !strings.Contains(b.log, "password=local-visible") ||
		!strings.Contains(b.log, "Setting up python3") ||
		!strings.Contains(b.log, "network check passed") ||
		strings.Count(b.log, "Get:1 packages") != 1 {
		t.Fatalf("local build timeline lost output or repeated a polled tail:\n%s", b.log)
	}
}

func TestBaseBuildLogIsBounded(t *testing.T) {
	b := &baseBuild{}
	b.appendLog(strings.Repeat("a", baseBuildLogLimit+100))
	if len(b.log) != baseBuildLogLimit {
		t.Fatalf("log length = %d, want %d", len(b.log), baseBuildLogLimit)
	}
}

func TestBaseElapsedTimeStopsWhenBuildFinishes(t *testing.T) {
	started := time.Date(2026, 12, 4, 8, 0, 0, 0, time.UTC)
	built := started.Add(16 * time.Minute)
	now := built.Add(2 * time.Hour)
	if got := baseElapsedSeconds(started, built, false, now); got != (16 * time.Minute).Seconds() {
		t.Fatalf("finished build elapsed = %v, want %v", got, (16 * time.Minute).Seconds())
	}
	if got := baseElapsedSeconds(started, time.Time{}, true, now); got != (2*time.Hour + 16*time.Minute).Seconds() {
		t.Fatalf("running build elapsed = %v", got)
	}
}
