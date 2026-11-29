package hardwarestall

import (
	"bytes"
	"strings"
	"sync"
	"testing"
)

// TestClassifyDecodeErrorFindsGPUResetErrors checks the lines a GPU
// reset leaves in FFmpeg's output on a hardware decode, as FFmpeg 7.1 prints
// them, are found. Only a lost, failed or hung device is strong (hang
// evidence at once); a picture the GPU failed, VA status 23
// (VA_STATUS_ERROR_DECODING_ERROR) included, is weak, since a damaged file
// prints it on a healthy GPU too. Everything a software decode or a damaged
// bitstream prints is not found at all.
func TestClassifyDecodeErrorFindsGPUResetErrors(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		output, signature string
		tier              Tier
	}{
		{"[AVHWFramesContext @ 0x55d0c8a1e2c0] Failed to sync surface 0x12: 1 (operation failed).\n", "vaapi_sync_surface", TierStrong},
		{"[hevc_qsv @ 0x5581] Error during QSV decoding.: device failed (-17)\n", "qsv_device_failed", TierStrong},
		{"[hevc_qsv @ 0x5581] Error during QSV decoding.: device lost (-9)\n", "qsv_device_lost", TierStrong},
		{"[hevc_qsv @ 0x5581] Error during QSV decoding.: GPU Hang (-21)\n", "qsv_gpu_hang", TierStrong},
		{"[hevc @ 0x5581] Failed to end picture decode issue: 23 (internal decoding error).\n", "vaapi_end_picture", TierWeak},
		{"[hevc @ 0x5581] Failed to end picture decode issue: 1 (operation failed).\n", "vaapi_end_picture", TierWeak},
		{"[hevc @ 0x5581] Failed to begin picture decode issue: 1 (operation failed).\n", "vaapi_begin_picture", TierWeak},
		// The follow-on line FFmpeg prints when ending an abandoned picture
		// fails too, alone and after a begin failure.
		{"[hevc @ 0x5581] Failed to end picture decode after error: 23 (internal decoding error).\n", "vaapi_end_picture_after_error", TierWeak},
		{"[hevc @ 0x1] Failed to begin picture decode issue: 1 (operation failed).\n" +
			"[hevc @ 0x1] Failed to end picture decode after error: 1 (operation failed).\n", "vaapi_begin_picture", TierWeak},
		{"[hevc @ 0x5581] hardware accelerator failed to decode picture\n", "hwaccel_decode_failed", TierWeak},
		{"[h264 @ 0x5581] Hardware accelerator failed to decode picture\n", "hwaccel_decode_failed", TierWeak},
		{"[h264 @ 0x5581] hardware accelerator failed to decode first field\n", "hwaccel_decode_failed", TierWeak},
		// Among other output, and without a final newline.
		{"frame=  10 fps=0.0\n[hevc @ 0x1] Duplicate POC in a sequence: 4.\n[vist#0:0/hevc @ 0x2] Failed to sync surface 0x3: 1 (operation failed).", "vaapi_sync_surface", TierStrong},
		// A bad picture on the way to a lost device is the lost device.
		{"[hevc @ 0x1] Failed to end picture decode issue: 23 (internal decoding error).\n[hevc @ 0x1] hardware accelerator failed to decode picture\n" +
			"[AVHWFramesContext @ 0x2] Failed to sync surface 0x3: 1 (operation failed).\n", "vaapi_sync_surface", TierStrong},
		// Status 23 alone stays weak however often it repeats.
		{strings.Repeat("[hevc @ 0x1] Failed to end picture decode issue: 23 (internal decoding error).\n", 3), "vaapi_end_picture", TierWeak},
	} {
		found, ok := ClassifyDecodeError(test.output)
		if !ok || found.Signature != test.signature || found.Tier != test.tier || found.Strong() != (test.tier == TierStrong) ||
			strings.Contains(found.Line, "\n") || found.Line == "" {
			t.Errorf("ClassifyDecodeError(%q) = %+v %t; want %s (%s)", test.output, found, ok, test.signature, test.tier)
		}
	}
	for _, output := range []string{
		"",
		// Bitstream damage, which software decodes print too.
		"[hevc @ 0x1] Invalid NAL unit size (1234 > 99).\n[hevc @ 0x1] Error splitting the input into NAL units.\n",
		"[h264 @ 0x1] error while decoding MB 12 4, bytestream -5\n[h264 @ 0x1] concealing 200 DC, 200 AC, 200 MV errors in P frame\n",
		"[hevc @ 0x1] Duplicate POC in a sequence: 4.\n[hevc @ 0x1] Could not find ref with POC 12\n",
		// A source the GPU does not support is not a reset.
		"[hevc @ 0x1] No support for codec hevc profile 4.\n[hevc @ 0x1] Failed setup for format vaapi: hwaccel initialisation returned error.\n",
		// Other QSV errors, and a device loss outside a decode.
		"[hevc_qsv @ 0x1] Error during QSV decoding.: unsupported (-3)\n",
		"[h264_qsv @ 0x1] Error during encoding: device failed (-17)\n",
		// Software decode and encode failures.
		"Error while decoding stream #0:0: Invalid data found when processing input\n",
		"Conversion failed!\n",
		"[vost#0:0/libx264 @ 0x1] Error submitting video frame to the encoder\n",
	} {
		if found, ok := ClassifyDecodeError(output); ok {
			t.Errorf("ClassifyDecodeError(%q) = %+v; want no hardware decode error", output, found)
		}
	}
}

func TestClassifyDecodeErrorBoundsTheLine(t *testing.T) {
	t.Parallel()
	found, ok := ClassifyDecodeError("Failed to sync surface " + strings.Repeat("x", 1000) + "\n")
	if !ok || len(found.Line) != maxDecodeErrorLine {
		t.Fatalf("long line = %d bytes, %t", len(found.Line), ok)
	}
}

// TestDecodeErrorWatchClassifiesAsItIsWritten: the watch passes every byte on,
// finds an error split across writes, tells onError once (of the first
// error), reads on after a weak error so a later strong one makes the run's
// error strong, and is safe for concurrent writers.
func TestDecodeErrorWatchClassifiesAsItIsWritten(t *testing.T) {
	t.Parallel()
	var next bytes.Buffer
	var reported []DecodeError
	watch := NewDecodeErrorWatch(&next, func(found DecodeError) { reported = append(reported, found) })
	for _, part := range []string{"frame=1\n[hevc @ 0x1] hardware acc", "elerator failed to decode picture\n",
		"Failed to sync surface 0x2: 1\n"} {
		if _, err := watch.Write([]byte(part)); err != nil {
			t.Fatal(err)
		}
	}
	found, ok := watch.Found()
	if !ok || found.Signature != "vaapi_sync_surface" || !found.Strong() || len(reported) != 1 ||
		reported[0].Signature != "hwaccel_decode_failed" || reported[0].Tier != TierWeak {
		t.Fatalf("found %+v %t, reported %+v", found, ok, reported)
	}
	if _, err := watch.Write([]byte("[hevc @ 0x1] Failed to end picture decode issue: 23 (internal decoding error).\n")); err != nil {
		t.Fatal(err)
	}
	if again, _ := watch.Found(); again != found || len(reported) != 1 {
		t.Fatalf("a weak line after a strong one = %+v, reported %+v", again, reported)
	}

	weak := NewDecodeErrorWatch(nil, nil)
	_, _ = weak.Write([]byte("[hevc @ 0x1] Failed to end picture decode issue: 23 (internal decoding error).\n"))
	if found, ok := weak.Found(); !ok || found.Strong() || found.Signature != "vaapi_end_picture" {
		t.Fatalf("status 23 alone = %+v %t", found, ok)
	}
	if !strings.HasSuffix(next.String(), "Failed to sync surface 0x2: 1\n[hevc @ 0x1] Failed to end picture decode issue: 23 (internal decoding error).\n") {
		t.Fatalf("the output was not passed on: %q", next.String())
	}

	unfinished := NewDecodeErrorWatch(nil, nil)
	_, _ = unfinished.Write([]byte("Error during QSV decoding.: GPU Hang (-21)"))
	if found, ok := unfinished.Found(); !ok || found.Signature != "qsv_gpu_hang" {
		t.Fatalf("an unfinished last line = %+v %t", found, ok)
	}

	clean := NewDecodeErrorWatch(&bytes.Buffer{}, func(DecodeError) { t.Error("a clean run was reported") })
	var group sync.WaitGroup
	for range 4 {
		group.Go(func() {
			for range 100 {
				_, _ = clean.Write([]byte("[hevc @ 0x1] Duplicate POC in a sequence: 4.\n"))
			}
		})
	}
	group.Wait()
	if _, ok := clean.Found(); ok {
		t.Fatal("a clean run has an error")
	}
}
