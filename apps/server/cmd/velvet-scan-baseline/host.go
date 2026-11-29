package main

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/mediaexec"
)

func describeHost(workDir string) hostInfo {
	hostname, _ := os.Hostname()
	info := hostInfo{Hostname: hostname, OS: runtime.GOOS, Arch: runtime.GOARCH, LogicalCPUs: runtime.NumCPU(),
		GoVersion: runtime.Version(), WorkDir: workDir}
	switch runtime.GOOS {
	case "darwin":
		info.CPU = commandLine("sysctl", "-n", "machdep.cpu.brand_string")
		info.MemoryBytes, _ = strconv.ParseInt(commandLine("sysctl", "-n", "hw.memsize"), 10, 64)
		info.OSVersion = "macOS " + commandLine("sw_vers", "-productVersion") + " (" + commandLine("uname", "-r") + ")"
	case "linux":
		info.CPU = procField("/proc/cpuinfo", "model name")
		if memory := procField("/proc/meminfo", "MemTotal"); memory != "" {
			kib, _ := strconv.ParseInt(strings.Fields(memory)[0], 10, 64)
			info.MemoryBytes = kib * 1024
		}
		info.OSVersion = osRelease() + " (" + commandLine("uname", "-r") + ")"
	default:
		info.OSVersion = commandLine("uname", "-r")
	}
	return info
}

func commandLine(name string, args ...string) string {
	output, err := exec.CommandContext(context.Background(), name, args...).Output()
	if err != nil {
		return ""
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(output)), "\n")
	return strings.TrimSpace(line)
}

func procField(path, field string) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		key, value, found := strings.Cut(scanner.Text(), ":")
		if found && strings.TrimSpace(key) == field {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func osRelease() string {
	raw, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return "Linux"
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if value, found := strings.CutPrefix(line, "PRETTY_NAME="); found {
			return strings.Trim(value, `"`)
		}
	}
	return "Linux"
}

func describeVelvet() velvetInfo {
	return velvetInfo{Commit: commandLine("git", "rev-parse", "--short=12", "HEAD"),
		Dirty: commandLine("git", "status", "--porcelain", "--untracked-files=no") != ""}
}

func describeFFmpeg(ffmpeg, ffprobe string) ffmpegInfo {
	hwaccels := ""
	if output, err := mediaexec.FFmpeg(context.Background(), ffmpeg, "-hide_banner", "-hwaccels").Output(); err == nil {
		lines := strings.Split(strings.TrimSpace(string(output)), "\n")
		if len(lines) > 1 {
			hwaccels = strings.Join(strings.Fields(strings.Join(lines[1:], " ")), ",")
		}
	}
	return ffmpegInfo{FFmpegPath: ffmpeg, FFmpegVersion: commandLine(ffmpeg, "-version"),
		FFprobePath: ffprobe, FFprobeVersion: commandLine(ffprobe, "-version"), Hwaccels: hwaccels}
}

// velvetEnvironment lists VELVET_* variables that were set, by name only, so
// a result shows which settings came from the environment without
// recording secrets.
func velvetEnvironment() []string {
	var names []string
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(name, "VELVET_") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// loadedPerCPU is the one-minute load average per logical CPU above which a
// run is flagged as taken on a loaded host. It is a reporting threshold, not
// a tolerance: a flagged run still compares with the same fixed constants,
// but readers can see why its timings may be noisy.
const loadedPerCPU = 0.5

type loadSample struct {
	At      time.Time `json:"at"`
	One     float64   `json:"one"`
	Five    float64   `json:"five"`
	Fifteen float64   `json:"fifteen"`
}

// hostLoad records the host's load average around a run, so a run taken
// while other work competed for the CPU is visible in its result.
type hostLoad struct {
	Start       *loadSample `json:"start,omitempty"`
	End         *loadSample `json:"end,omitempty"`
	MaxPerCPU   float64     `json:"maxOneMinutePerCpu"`
	Loaded      bool        `json:"loaded"`
	Threshold   float64     `json:"loadedThresholdPerCpu"`
	Unavailable bool        `json:"unavailable,omitempty"`
}

// sampleLoad reads the load average: vm.loadavg on macOS, /proc/loadavg on
// Linux. It reports false where neither exists.
func sampleLoad() (*loadSample, bool) {
	raw := ""
	switch runtime.GOOS {
	case "darwin":
		raw = strings.Trim(commandLine("sysctl", "-n", "vm.loadavg"), "{} ")
	case "linux":
		content, err := os.ReadFile("/proc/loadavg")
		if err != nil {
			return nil, false
		}
		raw = string(content)
	default:
		return nil, false
	}
	fields := strings.Fields(raw)
	if len(fields) < 3 {
		return nil, false
	}
	values := make([]float64, 3)
	for index := range values {
		value, err := strconv.ParseFloat(fields[index], 64)
		if err != nil {
			return nil, false
		}
		values[index] = value
	}
	return &loadSample{At: time.Now().UTC(), One: values[0], Five: values[1], Fifteen: values[2]}, true
}

// observeLoad folds a sample into the record and updates the loaded flag.
func (load *hostLoad) observe(sample *loadSample, cpus int) {
	load.Threshold = loadedPerCPU
	if sample == nil || cpus < 1 {
		load.Unavailable = load.Start == nil
		return
	}
	if load.Start == nil {
		load.Start = sample
	}
	load.End = sample
	load.MaxPerCPU = max(load.MaxPerCPU, sample.One/float64(cpus))
	load.Loaded = load.MaxPerCPU > loadedPerCPU
}
