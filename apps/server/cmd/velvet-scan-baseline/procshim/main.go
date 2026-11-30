// Command procshim stands in for ffmpeg and ffprobe while the scan timing
// baseline runs. It records one line per launch (tool, start, end, exit code
// and a coarse class derived from the arguments) and otherwise behaves like
// the real binary: arguments, standard streams and the exit status pass
// through unchanged, so the server sees identical output.
//
// The shim is deliberately tiny and imports only the standard library, so
// the cost it adds to each launch stays a few milliseconds. It is never part
// of a server deployment.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// configFile sits beside the shim and names the real tools and the log.
const configFile = "procshim.json"

type shimConfig struct {
	Tools map[string]string `json:"tools"`
	Log   string            `json:"log"`
}

func main() {
	os.Exit(run())
}

func run() int {
	tool := filepath.Base(os.Args[0])
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(os.Args[0]), configFile))
	if err != nil {
		fmt.Fprintf(os.Stderr, "procshim: read config: %v\n", err)
		return 127
	}
	var config shimConfig
	if err := json.Unmarshal(raw, &config); err != nil {
		fmt.Fprintf(os.Stderr, "procshim: decode config: %v\n", err)
		return 127
	}
	real := config.Tools[tool]
	if real == "" {
		fmt.Fprintf(os.Stderr, "procshim: no real binary configured for %q\n", tool)
		return 127
	}
	args := os.Args[1:]
	command := exec.Command(real, args...)
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	start := time.Now()
	if err := command.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "procshim: start %s: %v\n", real, err)
		return 127
	}
	go func() {
		for received := range signals {
			_ = command.Process.Signal(received)
		}
	}()
	waitErr := command.Wait()
	end := time.Now()
	code := 0
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			code = 127
		}
	}
	appendLog(config.Log, fmt.Sprintf("%s\t%d\t%d\t%d\t%s\n", tool, start.UnixNano(), end.UnixNano(), code, classify(tool, args)))
	if code < 0 {
		// Killed by a signal; report it the way a shell would.
		return 128 + int(syscall.SIGKILL)
	}
	return code
}

// appendLog writes one short line with O_APPEND, which is atomic for lines
// this small, so concurrent launches never interleave.
func appendLog(path, line string) {
	if path == "" {
		return
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return
	}
	_, _ = file.WriteString(line)
	_ = file.Close()
}

// classify names what a launch was for, from its arguments alone. The
// patterns follow internal/generatedassets and internal/inspector; anything
// unrecognized is reported as "other" rather than guessed.
func classify(tool string, args []string) string {
	joined := strings.Join(args, " ")
	switch {
	case tool == "ffprobe":
		if len(args) <= 2 {
			return "capability"
		}
		return "probe"
	case len(args) <= 2:
		// -version, -hwaccels, -encoders and similar capability probes.
		return "capability"
	case strings.Contains(joined, "-c:v bmp") && (strings.Contains(joined, "pipe:1") || args[len(args)-1] == "-"):
		// A pHash frame is one BMP written to stdout: "pipe:1" in older builds,
		// "-" as Stash requests it now.
		return "phash_frame"
	case strings.Contains(joined, "scale=9:8,format=gray"):
		return "dhash"
	case strings.Contains(joined, "concat=n="):
		return "preview"
	case strings.Contains(joined, "tile="):
		return "sprite"
	case strings.Contains(joined, "-frames:v 1"):
		// Thumbnails and sprite frames both grab single frames.
		return "frame_grab"
	default:
		return "other"
	}
}
