//go:build linux

package generatedassets

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func init() { priorityReportChild = reportThreadPriorities }

// threadPriority is one thread's nice value and I/O priority class.
type threadPriority struct {
	tid, nice, ioClass int
}

// ioprio_get(2) arguments and the idle class.
const (
	ioprioWhoProcess = 1
	ioprioClassShift = 13
	ioprioClassIdle  = 3
)

// readThreadPriority reads a thread's nice value from /proc (field 19 of
// stat) and its I/O class with ioprio_get.
func readThreadPriority(pid, tid int) (threadPriority, error) {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/stat", pid, tid))
	if err != nil {
		return threadPriority{}, err
	}
	// Fields after the parenthesized command start at field 3.
	fields := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))
	nice, err := strconv.Atoi(fields[19-3])
	if err != nil {
		return threadPriority{}, err
	}
	ioprio, _, errno := syscall.RawSyscall(syscall.SYS_IOPRIO_GET, ioprioWhoProcess, uintptr(tid), 0)
	if errno != 0 {
		return threadPriority{}, errno
	}
	return threadPriority{tid: tid, nice: nice, ioClass: int(ioprio) >> ioprioClassShift}, nil
}

// reportThreadPriorities is the "FFmpeg" of the priority tests, run as this
// test binary (see TestMain). It starts four more OS threads, as FFmpeg
// starts its decoder threads, writes every thread's priority to a report of
// its own beside path and exits without writing a frame.
//
// A pHash runs several grabs at once and kills the later ones when one fails,
// so stand-ins run concurrently and can be killed mid-write: each writes its
// own report (path.<pid>), to a temporary file renamed into place, so a reader
// never sees another process's report or a half-written one.
func reportThreadPriorities(path string) {
	var started sync.WaitGroup
	for range 4 {
		started.Add(1)
		go func() {
			runtime.LockOSThread()
			started.Done()
			select {}
		}()
	}
	started.Wait()
	entries, err := os.ReadDir("/proc/self/task")
	if err != nil {
		os.Exit(3)
	}
	var lines []string
	for _, entry := range entries {
		tid, _ := strconv.Atoi(entry.Name())
		priority, err := readThreadPriority(os.Getpid(), tid)
		if err != nil {
			os.Exit(3)
		}
		lines = append(lines, fmt.Sprintf("%d %d %d", priority.tid, priority.nice, priority.ioClass))
	}
	own := fmt.Sprintf("%s.%d", path, os.Getpid())
	if err := os.WriteFile(own+".tmp", []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		os.Exit(3)
	}
	if err := os.Rename(own+".tmp", own); err != nil {
		os.Exit(3)
	}
	os.Exit(1)
}

// priorityReportingFFmpeg is an FFmpeg stand-in that runs reportThreadPriorities
// and returns the report's path.
func priorityReportingFFmpeg(t *testing.T) (string, string) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	report := filepath.Join(directory, "priorities")
	script := "#!/bin/sh\n" + priorityReportEnv + "=" + report + " exec " + executable + " -test.run='^$'\n"
	path := filepath.Join(directory, "ffmpeg")
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path, report
}

// priorityReports lists the complete reports the stand-ins wrote beside report.
func priorityReports(t *testing.T, report string) []string {
	t.Helper()
	reports, err := filepath.Glob(report + ".*")
	if err != nil {
		t.Fatal(err)
	}
	complete := reports[:0]
	for _, path := range reports {
		if !strings.HasSuffix(path, ".tmp") {
			complete = append(complete, path)
		}
	}
	return complete
}

// readPriorityReport reads the threads every stand-in reported, at least five
// in each report.
func readPriorityReport(t *testing.T, report string) []threadPriority {
	t.Helper()
	reports := priorityReports(t, report)
	if len(reports) == 0 {
		t.Fatal("the FFmpeg stand-in wrote no priority report")
	}
	var all []threadPriority
	for _, path := range reports {
		payload, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var threads []threadPriority
		for _, line := range strings.Split(strings.TrimSpace(string(payload)), "\n") {
			var thread threadPriority
			if _, err := fmt.Sscanf(line, "%d %d %d", &thread.tid, &thread.nice, &thread.ioClass); err != nil {
				t.Fatalf("report %s line %q: %v", filepath.Base(path), line, err)
			}
			threads = append(threads, thread)
		}
		if len(threads) < 5 {
			t.Fatalf("report %s lists %d threads, want the main thread and the four it started: %v",
				filepath.Base(path), len(threads), threads)
		}
		all = append(all, threads...)
	}
	return all
}

// requireReportedPriority checks every reported thread: at nice 19 when
// low, and in the idle I/O class too where the host has ionice, else at the
// test process's own priority.
func requireReportedPriority(t *testing.T, what, report string, low bool) {
	t.Helper()
	own, err := readThreadPriority(os.Getpid(), syscall.Gettid())
	if err != nil {
		t.Fatal(err)
	}
	for _, thread := range readPriorityReport(t, report) {
		if low && thread.nice != lowestNice {
			t.Fatalf("%s: thread %d runs at nice %d; want nice %d", what, thread.tid, thread.nice, lowestNice)
		}
		if low && ioniceTool() != "" && thread.ioClass != ioprioClassIdle {
			t.Fatalf("%s: thread %d is in I/O class %d; want the idle class %d", what, thread.tid, thread.ioClass,
				ioprioClassIdle)
		}
		if !low && (thread.nice != own.nice || thread.ioClass != own.ioClass) {
			t.Fatalf("%s: thread %d runs at nice %d, I/O class %d; want this process's nice %d, class %d", what,
				thread.tid, thread.nice, thread.ioClass, own.nice, own.ioClass)
		}
	}
	// Every report goes, a killed stand-in's unfinished one included, so the next check reads
	// only the grabs that follow.
	leftovers, err := filepath.Glob(report + ".*")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range leftovers {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}

func requireNormalTestPriority(t *testing.T) {
	t.Helper()
	own, err := readThreadPriority(os.Getpid(), syscall.Gettid())
	if err != nil {
		t.Fatal(err)
	}
	if own.nice == lowestNice {
		t.Skipf("this test process already runs at nice %d, so lowering cannot be observed", own.nice)
	}
	if niceTool() == "" {
		t.Fatal("this test needs nice(1) on PATH, as the server image has it")
	}
}

// TestSoftwarePHashGrabsRunAtLowPriority grabs frames with an FFmpeg
// stand-in that reports the priority of every one of its threads, including
// threads started after it began, as FFmpeg's decoder threads are. A
// software grab runs at nice 19 unless the generator asks for normal
// priority; a hardware grab keeps the normal priority. This process's own
// priority is never changed.
func TestSoftwarePHashGrabsRunAtLowPriority(t *testing.T) {
	requireNormalTestPriority(t)
	ffmpeg, report := priorityReportingFFmpeg(t)
	for _, item := range []struct {
		name      string
		generator ffmpegGenerator
		low       bool
	}{
		{"software", ffmpegGenerator{path: ffmpeg}, true},
		{"software at normal priority", ffmpegGenerator{path: ffmpeg, normalPriority: true}, false},
		{"hardware", ffmpegGenerator{path: ffmpeg, hwaccel: "vaapi"}, false},
	} {
		for _, slowSeek := range []bool{false, true} {
			// The stand-in writes no frame, so the grab itself fails.
			if _, err := item.generator.grabStashPHashFrame(context.Background(), "scene.mp4", 1, slowSeek, 0); err == nil {
				t.Fatalf("%s: the stand-in's grab succeeded", item.name)
			}
			requireReportedPriority(t, fmt.Sprintf("%s grab (accurate seek %t)", item.name, slowSeek), report, item.low)
		}
	}
	// The one-thread grabs of the thread-variance check too.
	if _, err := (ffmpegGenerator{path: ffmpeg}).grabStashPHashFrame(context.Background(), "scene.mp4", 1, true, 1); err == nil {
		t.Fatal("the stand-in's grab succeeded")
	}
	requireReportedPriority(t, "one-thread grab", report, true)
	requireNormalTestPriority(t)
}

// TestServiceRunsSoftwarePHashAtConfiguredPriority runs a pHash job through
// Service.Run: with a zero Config (VELVET_FINGERPRINT_LOW_PRIORITY's
// default) its software grabs run at the lowest priority, and with
// FingerprintNormalPriority at normal priority.
func TestServiceRunsSoftwarePHashAtConfiguredPriority(t *testing.T) {
	requireNormalTestPriority(t)
	ffmpeg, report := priorityReportingFFmpeg(t)
	probe := fakeProbe(t, `{"format":{"duration":"10"},"streams":[{"codec_type":"video","codec_name":"h264",`+
		`"width":1920,"height":1080,"disposition":{"default":1}}]}`)
	for _, normal := range []bool{false, true} {
		mediaRoot := t.TempDir()
		if err := os.WriteFile(filepath.Join(mediaRoot, "scene.mp4"), []byte("media"), 0o600); err != nil {
			t.Fatal(err)
		}
		repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
			Asset: storage.GeneratedAsset{ID: "fingerprint-asset", Type: "perceptual_fingerprint",
				GeneratorVersion: perceptualFingerprintVersion, Parameters: []byte(`{"durationMS":10000,"intervalMs":10000}`)},
			Locations:  []storage.InspectionLocation{{SourceRoot: mediaRoot, RelativePath: "scene.mp4"}},
			StorageKey: "fingerprint-asset.json", SourceSHA256: mediaSHA256,
		}}
		service := NewWithGenerator(repository, Config{PersistentRoot: t.TempDir(), RuntimeRoot: t.TempDir(),
			FFprobePath: probe, FingerprintNormalPriority: normal}, ffmpegGenerator{path: ffmpeg})
		if _, err := service.Run(context.Background(), "fingerprint-asset", "job-1"); err == nil {
			t.Fatal("the stand-in's pHash succeeded")
		}
		requireReportedPriority(t, fmt.Sprintf("Service.Run with FingerprintNormalPriority %t", normal), report, !normal)
	}
}
