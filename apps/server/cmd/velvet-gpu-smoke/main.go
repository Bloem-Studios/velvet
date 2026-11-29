// Command velvet-gpu-smoke runs every media operation's FFmpeg graph on every
// GPU this host's FFmpeg can use, and in software, and reports each one's
// time per backend. It runs the server's own graph builders, so what
// it proves is what jobs and playback run. A hardware pHash passes only if it
// equals the software value. Run it through scripts/gpu-smoke.sh.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/generatedassets"
	"github.com/Velvet-Project/velvet-server/internal/hwgraph"
)

func main() {
	ffmpeg := flag.String("ffmpeg", "", "FFmpeg path (default: ffmpeg on PATH)")
	ffprobe := flag.String("ffprobe", "", "FFprobe path (default: ffprobe on PATH)")
	input := flag.String("input", "", "source to run on (default: a synthetic side-by-side H.264 clip)")
	stereo := flag.Bool("stereo", false, "plan a stereo preview of -input as side-by-side VR180")
	size := flag.String("size", "3840x1920", "synthetic clip size")
	seconds := flag.Int("seconds", 20, "synthetic clip length in seconds")
	devices := flag.String("devices", "", "only these devices, e.g. nvidia:0,vaapi:/dev/dri/renderD128 (software always runs)")
	asJSON := flag.Bool("json", false, "print the results as JSON")
	timeout := flag.Duration("timeout", 30*time.Minute, "whole run timeout")
	flag.Parse()

	resolve := func(path, name string) string {
		if path != "" {
			return path
		}
		found, err := exec.LookPath(name)
		if err != nil {
			fail("%s not found on PATH; pass -%s", name, name)
		}
		return found
	}
	var selectors []hwgraph.DeviceSelector
	if *devices != "" {
		var err error
		if selectors, err = hwgraph.ParseDeviceSelectors(strings.Split(*devices, ",")); err != nil {
			fail("%v", err)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	source, results, choices, err := generatedassets.RunGraphSmokeWithChoices(ctx, generatedassets.SmokeConfig{
		FFmpegPath: resolve(*ffmpeg, "ffmpeg"), FFprobePath: resolve(*ffprobe, "ffprobe"), Input: *input,
		Stereo: *stereo, SyntheticSize: *size, SyntheticSeconds: *seconds, Devices: selectors})
	if err != nil {
		fail("%v", err)
	}
	if *asJSON {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		_ = encoder.Encode(map[string]any{"source": source, "results": results, "backgroundChoices": choices})
	} else {
		report(source, results)
		reportChoices(choices)
	}
	for _, result := range results {
		if result.Error != "" && !strings.HasPrefix(result.Error, "source not supported") {
			os.Exit(1)
		}
	}
}

func report(source generatedassets.SmokeSource, results []generatedassets.SmokeResult) {
	fmt.Printf("source: %s %s %s %s %dx%d %.1fs stereo=%t, software pHash %s\n\n", source.Path, source.Codec,
		source.Profile, source.PixelFormat, source.Width, source.Height, float64(source.DurationMS)/1000, source.Stereo,
		source.PHash)
	software := map[string]time.Duration{}
	for _, result := range results {
		if result.Backend == "software" && result.Error == "" {
			software[result.Operation] = result.Duration
		}
	}
	table := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
	fmt.Fprintln(table, "BACKEND\tDEVICE\tOPERATION\tDECODE\tSCALE\tCROP\tENCODE\tTIME\tVS SOFTWARE\tRESULT")
	for _, result := range results {
		device := result.Device
		if device == "" {
			device = "-"
		}
		scale := result.Scale
		if result.Scaler != "" {
			scale += " (" + result.Scaler + ")"
		}
		encode := result.Encode
		if result.EncodeMode != "" {
			encode += " (" + result.EncodeMode + ")"
		}
		speed := "-"
		if base := software[result.Operation]; base > 0 && result.Backend != "software" && result.Error == "" {
			speed = fmt.Sprintf("%.2fx", base.Seconds()/result.Duration.Seconds())
		}
		outcome := "ok"
		if result.Operation == "phash_frame" && result.Backend != "software" && result.Error == "" {
			outcome = "ok (pHash = software)"
		}
		if result.Error != "" {
			outcome = "FAIL: " + result.Error
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", result.Backend, device, result.Operation,
			result.Decode, scale, result.Crop, encode, result.Duration.Round(time.Millisecond), speed, outcome)
	}
	_ = table.Flush()
}

// reportChoices prints the background path the server chooses per device
// and operation for this source, from its own job-shaped measurement.
func reportChoices(choices []generatedassets.SmokeChoice) {
	if len(choices) == 0 {
		return
	}
	fmt.Printf("\nbackground choice (the server's measurement: GPU only when under 90%% of software's time)\n\n")
	table := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
	fmt.Fprintln(table, "BACKEND\tOPERATION\tSOURCE CLASS\tGPU\tSOFTWARE\tCHOSEN\tREASON")
	for _, choice := range choices {
		hardware := choice.Hardware.Round(time.Millisecond).String()
		if choice.HardwareFailed {
			hardware = "failed"
		}
		chosen := "cpu"
		if choice.GPU {
			chosen = "gpu"
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", choice.Backend, choice.Operation, choice.SourceClass, hardware,
			choice.Software.Round(time.Millisecond), chosen, choice.Reason)
	}
	_ = table.Flush()
}

func fail(format string, arguments ...any) {
	fmt.Fprintf(os.Stderr, "velvet-gpu-smoke: "+format+"\n", arguments...)
	os.Exit(2)
}
