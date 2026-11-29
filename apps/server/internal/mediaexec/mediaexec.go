// Package mediaexec builds every ffmpeg and ffprobe command Velvet runs.
//
// The packaged FFmpeg has network protocols compiled in (TLS, SSH, SRT, HTTP), and Velvet never
// needs network input: it reads local media files, the crypto protocol a local encrypted HLS
// playlist uses, and data: URIs. So every input is opened under -protocol_whitelist
// file,crypto,data, and a URL nested in a local HLS, DASH or concat file is held to the same list.
// Outputs are local paths or stdout that Velvet chooses, and are not restricted.
//
// Build every ffmpeg and ffprobe command with FFmpeg or FFprobe (or, when a wrapper such as nice
// runs the tool, with FFmpegArgs or FFprobeArgs); a contract test fails on a command built any
// other way.
package mediaexec

import (
	"context"
	"os/exec"
	"slices"
	"strconv"
	"strings"
)

const BackgroundThreadCap = 4

type threadLimitKey struct{}

// WithThreadLimit carries the admitted per-process allotment through child
// commands. Playback and interactive work keep the zero-value tool defaults.
func WithThreadLimit(ctx context.Context, threads int) context.Context {
	return context.WithValue(ctx, threadLimitKey{}, max(1, min(BackgroundThreadCap, threads)))
}

func ThreadLimit(ctx context.Context) int {
	threads, _ := ctx.Value(threadLimitKey{}).(int)
	return threads
}

// ProtocolWhitelist is every protocol an ffmpeg or ffprobe input may open.
const ProtocolWhitelist = "file,crypto,data"

// informational are the flags of a call that opens no input (it prints the build's version,
// configuration or components), which take no whitelist.
var informational = []string{"-version", "-buildconf", "-formats", "-demuxers", "-muxers", "-devices",
	"-codecs", "-decoders", "-encoders", "-bsfs", "-protocols", "-filters", "-pix_fmts", "-layouts",
	"-sample_fmts", "-colors", "-hwaccels", "-L", "-h", "-help", "--help"}

func isInformational(arguments []string) bool {
	for _, argument := range arguments {
		if slices.Contains(informational, argument) {
			return true
		}
	}
	return false
}

// FFmpegArgs returns arguments with -protocol_whitelist before every -i: an ffmpeg input option
// applies to the next input only.
func FFmpegArgs(arguments []string, limits ...int) []string {
	if len(limits) != 0 && limits[0] > 0 && slices.Contains(arguments, "-i") {
		arguments = cappedFFmpegArgs(arguments, limits[0])
	}
	result := make([]string, 0, len(arguments)+4)
	for _, argument := range arguments {
		if argument == "-i" {
			result = append(result, "-protocol_whitelist", ProtocolWhitelist)
		}
		result = append(result, argument)
	}
	return result
}

// Generated media commands have one output, supplied as the last argument.
// The decoder limit is per input. An explicit lower decoder limit (such as
// pHash's one-thread variance pass) keeps its original value.
func cappedFFmpegArgs(arguments []string, limit int) []string {
	inputs := 0
	for index := 0; index < len(arguments)-1; index++ {
		if arguments[index] == "-i" {
			inputs++
			index++
		}
	}
	decodeLimit := max(1, limit/inputs)
	encoding := false
	result := make([]string, 0, len(arguments)+10)
	result = append(result, "-filter_threads", "1", "-filter_complex_threads", "1")
	explicit := false
	for index := 0; index < len(arguments); index++ {
		argument := arguments[index]
		if (argument == "-threads" || strings.HasPrefix(argument, "-threads:")) && index+1 < len(arguments) {
			index++
			cap := decodeLimit
			if encoding {
				cap = limit
			}
			count, err := strconv.Atoi(arguments[index])
			if err != nil || count <= 0 || count > cap {
				count = cap
			}
			result = append(result, argument, strconv.Itoa(count))
			explicit = argument == "-threads"
			continue
		}
		if argument == "-i" && index+1 < len(arguments) {
			if !explicit {
				result = append(result, "-threads", strconv.Itoa(decodeLimit))
			}
			index++
			result = append(result, argument, arguments[index])
			explicit = false
			inputs--
			encoding = inputs == 0
			continue
		}
		if index == len(arguments)-1 && !explicit {
			result = append(result, "-threads", strconv.Itoa(limit))
		}
		result = append(result, argument)
	}
	return result
}

// FFprobeArgs returns arguments with -protocol_whitelist first (ffprobe's input is positional),
// unless the call is informational.
func FFprobeArgs(arguments []string, limits ...int) []string {
	if isInformational(arguments) {
		return slices.Clone(arguments)
	}
	options := []string{"-protocol_whitelist", ProtocolWhitelist}
	if len(limits) != 0 && limits[0] > 0 {
		options = append(options, "-threads", strconv.Itoa(limits[0]))
	}
	return append(options, arguments...)
}

// FFmpeg is exec.CommandContext for the ffmpeg at path, with every input whitelisted.
func FFmpeg(ctx context.Context, path string, arguments ...string) *exec.Cmd {
	return exec.CommandContext(ctx, path, FFmpegArgs(arguments, ThreadLimit(ctx))...)
}

// FFprobe is exec.CommandContext for the ffprobe at path, with its input whitelisted.
func FFprobe(ctx context.Context, path string, arguments ...string) *exec.Cmd {
	return exec.CommandContext(ctx, path, FFprobeArgs(arguments, ThreadLimit(ctx))...)
}
