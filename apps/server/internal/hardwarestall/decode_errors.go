package hardwarestall

import (
	"io"
	"strings"
	"sync"
)

// A GPU reset does not always stall the FFmpeg decoding on it.
// After an i915 engine reset decodes often fail,
// or limp on, printing errors such as "Failed to sync surface". Such lines
// come in two tiers.
//
// A strong signature (TierStrong) only a lost, failed or hung device prints:
// it is hang evidence, the same as a stall. The operation moves to the CPU,
// the run's file is recorded on the GPU quarantine list (as
// TriggerHardwareDecodeError, so an administrator can tell it from a stall),
// and the device breaker counts it under the stall policy.
//
// A weak signature (TierWeak) is a picture the GPU refused or failed to
// decode. A healthy GPU prints it too, for a damaged or unsupported picture:
// libva's VA_STATUS_ERROR_DECODING_ERROR (23, "internal decoding error") is
// what Intel's driver returns for one, and FFmpeg's hwaccel then prints
// "hardware accelerator failed to decode picture" on every vendor. The
// operation moves to the CPU as for any failed hardware decode, and that is
// all: a weak error never quarantines the file and the device breaker never
// counts it, however the software redo ends. A software redo that succeeds
// proves nothing (it can skip or blank the picture the GPU failed, and
// HEVC's software decoder can exit 0 past a missing reference). libva has no
// status that means a hung or lost device (VA_STATUS_ERROR_TIMEDOUT and
// _HW_BUSY are about one operation), so no VA status is strong.
//
// Each signature is an FFmpeg message that only a GPU decode can print, so a
// software decode never matches; bitstream damage (streamDamageMarkers in
// generatedassets) is not one of them.

// Tier is how much a hardware decode error says about the GPU.
type Tier string

const (
	// TierStrong is a lost, failed or hung device: hang evidence at once.
	TierStrong Tier = "strong"
	// TierWeak is a picture the GPU failed to decode, which damage explains as
	// well as a reset: software redoes the operation and nothing is blamed.
	TierWeak Tier = "weak"
)

// decodeErrorSignature is one hardware decode error FFmpeg prints: every one of
// all must be in a line (compared case-insensitively), and it is named for the
// log.
type decodeErrorSignature struct {
	name string
	tier Tier
	all  []string
}

// decodeErrorSignatures are the hardware decode errors, from FFmpeg 7.1's
// sources, strong ones first so a line that matches both is strong.
var decodeErrorSignatures = []decodeErrorSignature{
	// libavutil/hwcontext_vaapi.c: vaSyncSurface failed while a decoded
	// surface was mapped or copied off the GPU.
	{name: "vaapi_sync_surface", tier: TierStrong, all: []string{"failed to sync surface"}},
	// libavcodec/qsvdec.c through ff_qsv_print_error (qsv.c): the Intel media
	// SDK lost or failed its device, or reported a GPU hang, mid-decode
	// (MFX_ERR_DEVICE_LOST, MFX_ERR_DEVICE_FAILED, MFX_ERR_GPU_HANG).
	{name: "qsv_device_lost", tier: TierStrong, all: []string{"error during qsv decoding", "device lost"}},
	{name: "qsv_device_failed", tier: TierStrong, all: []string{"error during qsv decoding", "device failed"}},
	{name: "qsv_gpu_hang", tier: TierStrong, all: []string{"error during qsv decoding", "gpu hang"}},
	// libavcodec/vaapi_decode.c: the driver refused to start or finish a
	// picture's decode, with any VA status (23, VA_STATUS_ERROR_DECODING_ERROR,
	// included).
	{name: "vaapi_begin_picture", tier: TierWeak, all: []string{"failed to begin picture decode issue"}},
	{name: "vaapi_end_picture", tier: TierWeak, all: []string{"failed to end picture decode issue"}},
	// libavcodec/vaapi_decode.c, as it abandons a picture whose begin or
	// render failed (and in ff_vaapi_decode_cancel): it ends the picture to
	// free it, and that failed too.
	{name: "vaapi_end_picture_after_error", tier: TierWeak, all: []string{"failed to end picture decode after error"}},
	// libavcodec (h264dec.c, hevc/hevcdec.c, and the other codecs with a
	// hwaccel): the hwaccel's end_frame failed, on any vendor's GPU. FFmpeg
	// spells it "Hardware accelerator ..." in some decoders and "hardware
	// accelerator ..." in others, for a picture or a first field.
	{name: "hwaccel_decode_failed", tier: TierWeak, all: []string{"hardware accelerator failed to decode"}},
}

// DecodeError is a hardware decode error found in FFmpeg's output: the
// signature it matched, that signature's tier and the line, trimmed.
type DecodeError struct {
	Signature string
	Tier      Tier
	Line      string
}

// Strong reports whether the error is hang evidence by itself.
func (found DecodeError) Strong() bool { return found.Tier == TierStrong }

// maxDecodeErrorLine bounds the line a DecodeError keeps.
const maxDecodeErrorLine = 256

// ClassifyDecodeError returns the first strong hardware decode error in
// FFmpeg's output, else the first weak one, and whether there was one.
// Callers only ask it of a hardware decode's output.
func ClassifyDecodeError(output string) (DecodeError, bool) {
	var first DecodeError
	found := false
	for line := range strings.Lines(output) {
		if match, ok := classifyLine(line); ok {
			if match.Strong() {
				return match, true
			}
			if !found {
				first, found = match, true
			}
		}
	}
	return first, found
}

func classifyLine(line string) (DecodeError, bool) {
	lower := strings.ToLower(line)
	for _, signature := range decodeErrorSignatures {
		matched := true
		for _, part := range signature.all {
			if !strings.Contains(lower, part) {
				matched = false
				break
			}
		}
		if matched {
			trimmed := strings.TrimSpace(line)
			if len(trimmed) > maxDecodeErrorLine {
				trimmed = trimmed[:maxDecodeErrorLine]
			}
			return DecodeError{Signature: signature.name, Tier: signature.tier, Line: trimmed}, true
		}
	}
	return DecodeError{}, false
}

// maxPendingLine bounds the unfinished line a DecodeErrorWatch holds: a
// longer one is classified as it stands and dropped.
const maxPendingLine = 4 << 10

// DecodeErrorWatch is FFmpeg's stderr on the way to next: it classifies each
// line as it is written, so a decode that limps on after a GPU reset is
// caught without waiting for it to end. onError, when set, is told of the
// first error once, from the writing goroutine; it must not block. After a
// weak error the watch reads on, so a strong one printed later (a picture
// failure on the way to a lost device) still makes the run's error strong.
// Its methods are safe for concurrent use, but give it one stream only: two
// pipes' partial lines would interleave in its unfinished line.
type DecodeErrorWatch struct {
	next    io.Writer
	onError func(DecodeError)

	mu       sync.Mutex
	pending  []byte
	found    *DecodeError
	reported bool
}

// NewDecodeErrorWatch returns a watch that writes through to next (which may
// be nil).
func NewDecodeErrorWatch(next io.Writer, onError func(DecodeError)) *DecodeErrorWatch {
	return &DecodeErrorWatch{next: next, onError: onError}
}

// doneLocked reports whether nothing later can change the verdict.
func (watch *DecodeErrorWatch) doneLocked() bool {
	return watch.found != nil && watch.found.Strong()
}

// Write classifies payload's complete lines and passes payload to next. A
// write to next that fails is reported as next reports it.
func (watch *DecodeErrorWatch) Write(payload []byte) (int, error) {
	watch.mu.Lock()
	var report *DecodeError
	if !watch.doneLocked() {
		watch.pending = append(watch.pending, payload...)
		for !watch.doneLocked() {
			end := strings.IndexByte(string(watch.pending), '\n')
			if end < 0 {
				if len(watch.pending) > maxPendingLine {
					watch.classifyLocked(watch.pending)
					watch.pending = watch.pending[:0]
				}
				break
			}
			watch.classifyLocked(watch.pending[:end])
			watch.pending = watch.pending[end+1:]
		}
		if watch.doneLocked() {
			watch.pending = nil
		}
		if watch.found != nil && !watch.reported {
			watch.reported = true
			found := *watch.found
			report = &found
		}
	}
	next := watch.next
	var written int
	var err error
	if next != nil {
		written, err = next.Write(payload)
	} else {
		written = len(payload)
	}
	watch.mu.Unlock()
	if report != nil && watch.onError != nil {
		watch.onError(*report)
	}
	return written, err
}

// classifyLocked keeps line's error when it is the first, or the first
// strong one.
func (watch *DecodeErrorWatch) classifyLocked(line []byte) {
	found, ok := classifyLine(string(line))
	if ok && (watch.found == nil || (found.Strong() && !watch.found.Strong())) {
		watch.found = &found
	}
}

// Found is the run's hardware decode error so far, an unfinished last line
// included: its first strong one, else its first weak one; and whether there
// was one.
func (watch *DecodeErrorWatch) Found() (DecodeError, bool) {
	watch.mu.Lock()
	defer watch.mu.Unlock()
	if !watch.doneLocked() && len(watch.pending) > 0 {
		watch.classifyLocked(watch.pending)
	}
	if watch.found == nil {
		return DecodeError{}, false
	}
	return *watch.found, true
}
