package hardwarestall

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

const intelNode, amdNode = "/dev/dri/renderD128", "/dev/dri/renderD129"

// testSlots resolves renderD128 as an Intel GPU and renderD129 as an AMD one.
func testSlots() *DecodeSlots {
	slots := &DecodeSlots{}
	slots.SetVendorResolver(func(device string) Vendor {
		switch device {
		case intelNode:
			return VendorIntel
		case amdNode:
			return VendorAMD
		}
		return DeviceVendor(device)
	})
	return slots
}

// TestDecodeClassIsHEVCBeyondUHDByPixels checks the class: HEVC with
// more pixels than 4096x2304, the boundary SourceClass uses, so a rotated or
// odd-sized frame counts by its pixels.
func TestDecodeClassIsHEVCBeyondUHDByPixels(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		media Media
		class string
	}{
		{Media{Codec: "hevc", Width: 7680, Height: 3840}, DecodeClassHEVCBeyondUHD},
		{Media{Codec: "hevc", Width: 7260, Height: 3630}, DecodeClassHEVCBeyondUHD},
		{Media{Codec: "HEVC", Width: 3630, Height: 7260}, DecodeClassHEVCBeyondUHD}, // rotated
		{Media{Codec: "h265", Width: 5760, Height: 2880}, DecodeClassHEVCBeyondUHD},
		{Media{Codec: "hevc", Width: 4097, Height: 2304}, DecodeClassHEVCBeyondUHD}, // one column over
		{Media{Codec: "hevc", Width: 4096, Height: 2304}, ""},                       // the boundary is UHD
		{Media{Codec: "hevc", Width: 3840, Height: 2160}, ""},
		{Media{Codec: "hevc", Width: 2304, Height: 4096}, ""}, // rotated UHD
		{Media{Codec: "hevc", Width: 5120, Height: 1440}, ""}, // wide but fewer pixels
		{Media{Codec: "h264", Width: 7680, Height: 3840}, ""},
		{Media{Codec: "av1", Width: 7680, Height: 3840}, ""},
		{Media{Codec: "hevc"}, ""}, // unknown size
		{Media{Width: 7680, Height: 3840}, ""},
	} {
		if got := DecodeClass(test.media); got != test.class {
			t.Errorf("DecodeClass(%+v) = %q; want %q", test.media, got, test.class)
		}
	}
	if SourceClass(Media{Codec: "hevc", Width: 4097, Height: 2304}) != "hevc-unknown-beyond_uhd" ||
		SourceClass(Media{Codec: "hevc", Width: 4096, Height: 2304}) != "hevc-unknown-uhd" {
		t.Fatal("the decode class and the quarantine list's source class disagree on beyond UHD")
	}
}

func TestDeviceVendorNamesEachFamily(t *testing.T) {
	previous := readPCIVendor
	t.Cleanup(func() { readPCIVendor = previous })
	readPCIVendor = func(node string) string {
		return map[string]string{intelNode: "0x8086", amdNode: "0x1002", "/dev/dri/renderD130": "0x10de"}[node]
	}
	for device, vendor := range map[string]Vendor{
		intelNode: VendorIntel, amdNode: VendorAMD, "/dev/dri/renderD130": VendorNVIDIA, "/dev/dri/renderD131": VendorUnknown,
		"cuda:0": VendorNVIDIA, "cuda": VendorNVIDIA, "d3d11va:1": VendorAMD, "videotoolbox": VendorApple,
		"v4l2m2m": VendorARM, "": VendorUnknown,
	} {
		if got := DeviceVendor(device); got != vendor {
			t.Errorf("DeviceVendor(%q) = %q; want %q", device, got, vendor)
		}
	}
}

// TestOnlyIntelBoundsHEVCBeyondUHDByDefault: the default is one such decode
// at a time on an Intel GPU, and no bound on any other vendor or class.
func TestOnlyIntelBoundsHEVCBeyondUHDByDefault(t *testing.T) {
	t.Parallel()
	slots := testSlots()
	if slots.Limit(intelNode, DecodeClassHEVCBeyondUHD) != 1 || !slots.Bounded(intelNode) {
		t.Fatal("an Intel GPU does not bound HEVC beyond UHD to one decode")
	}
	for _, device := range []string{amdNode, "cuda:0", "d3d11va:0", "videotoolbox", "v4l2m2m"} {
		if slots.Limit(device, DecodeClassHEVCBeyondUHD) != 0 || slots.Bounded(device) {
			t.Errorf("%s is bounded", device)
		}
	}
	if slots.Limit(intelNode, "") != 0 {
		t.Fatal("a decode with no class is bounded")
	}
	// Unbounded decodes never wait, however many run.
	for range 5 {
		if _, err := slots.Acquire(context.Background(), amdNode, DecodeClassHEVCBeyondUHD, 0, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := slots.AcquireInteractive(context.Background(), intelNode, "", 0); err != nil {
			t.Fatal(err)
		}
	}
	var none *DecodeSlots
	if release, err := none.Acquire(context.Background(), intelNode, DecodeClassHEVCBeyondUHD, 0, nil); err != nil {
		t.Fatal(err)
	} else {
		release()
	}
	if (*Breaker)(nil).DecodeSlots() != nil || New(0).DecodeSlots() == nil {
		t.Fatal("a breaker's slots")
	}
}

// TestGeneratedDecodesWaitForTheSlot: a second generated decode of the class
// on the same Intel GPU waits for the first, gets the slot when it is
// released, and gives up with ErrDecodeSlotBusy after its wait.
func TestGeneratedDecodesWaitForTheSlot(t *testing.T) {
	t.Parallel()
	slots := testSlots()
	ctx := context.Background()
	first, err := slots.Acquire(ctx, intelNode, DecodeClassHEVCBeyondUHD, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if _, err := slots.Acquire(ctx, intelNode, DecodeClassHEVCBeyondUHD, 50*time.Millisecond, nil); !errors.Is(err, ErrDecodeSlotBusy) ||
		time.Since(started) < 50*time.Millisecond {
		t.Fatalf("a second decode = %v after %s; want busy after its wait", err, time.Since(started))
	}
	// Another device's slot is its own.
	other, err := slots.Acquire(ctx, "/dev/dri/renderD130", DecodeClassHEVCBeyondUHD, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	other()
	go func() {
		time.Sleep(50 * time.Millisecond)
		first()
		first() // idempotent
	}()
	second, err := slots.Acquire(ctx, intelNode, DecodeClassHEVCBeyondUHD, 5*time.Second, nil)
	if err != nil {
		t.Fatalf("the waiting decode did not get the released slot: %v", err)
	}
	if limits := slots.Limits([]string{intelNode, amdNode}); len(limits) != 1 || limits[0].InUse != 1 ||
		limits[0].Interactive != 0 || limits[0].Vendor != VendorIntel || limits[0].Limit != 1 {
		t.Fatalf("limits = %+v", limits)
	}
	second()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	hold, _ := slots.Acquire(ctx, intelNode, DecodeClassHEVCBeyondUHD, 0, nil)
	if _, err := slots.Acquire(cancelled, intelNode, DecodeClassHEVCBeyondUHD, time.Minute, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled wait = %v", err)
	}
	hold()
}

// TestPlaybackTakesTheSlotFromGeneratedWork: playback never waits behind a
// generated decode; it asks the holder to yield and waits only for it to let
// go. A second playback is refused at once, and generated work waits.
func TestPlaybackTakesTheSlotFromGeneratedWork(t *testing.T) {
	t.Parallel()
	slots := testSlots()
	ctx := context.Background()
	var yields atomic.Int32
	var release func()
	release, err := slots.Acquire(ctx, intelNode, DecodeClassHEVCBeyondUHD, 0, func() {
		yields.Add(1)
		time.Sleep(20 * time.Millisecond) // the killed FFmpeg exits
		release()
	})
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	playback, err := slots.AcquireInteractive(ctx, intelNode, DecodeClassHEVCBeyondUHD, 5*time.Second)
	if err != nil || time.Since(started) > 2*time.Second || yields.Load() != 1 {
		t.Fatalf("playback = %v after %s, %d yields; want the slot once the holder yielded", err,
			time.Since(started), yields.Load())
	}
	if limits := slots.Limits([]string{intelNode}); len(limits) != 1 || limits[0].InUse != 1 || limits[0].Interactive != 1 {
		t.Fatalf("limits = %+v", limits)
	}
	started = time.Now()
	if _, err := slots.AcquireInteractive(ctx, intelNode, DecodeClassHEVCBeyondUHD, 5*time.Second); !errors.Is(err, ErrDecodeSlotBusy) ||
		time.Since(started) > time.Second {
		t.Fatalf("a second playback = %v after %s; want busy at once", err, time.Since(started))
	}
	if _, err := slots.Acquire(ctx, intelNode, DecodeClassHEVCBeyondUHD, 30*time.Millisecond, nil); !errors.Is(err, ErrDecodeSlotBusy) {
		t.Fatalf("generated work beside playback = %v; want it to wait, then busy", err)
	}
	playback()

	// A holder that never lets go fails playback after the yield wait, not
	// later.
	stuck, err := slots.Acquire(ctx, intelNode, DecodeClassHEVCBeyondUHD, 0, func() {})
	if err != nil {
		t.Fatal(err)
	}
	started = time.Now()
	if _, err := slots.AcquireInteractive(ctx, intelNode, DecodeClassHEVCBeyondUHD, 50*time.Millisecond); !errors.Is(err, ErrDecodeSlotBusy) ||
		time.Since(started) > time.Second {
		t.Fatalf("playback beside a holder that never yields = %v after %s", err, time.Since(started))
	}
	stuck()
}

// TestAGeneratedDecodeNeverTakesTheSlotPlaybackWaitsFor: while playback waits
// for a yielding holder, a generated decode waiting too does not take the
// freed slot.
func TestAGeneratedDecodeNeverTakesTheSlotPlaybackWaitsFor(t *testing.T) {
	t.Parallel()
	slots := testSlots()
	ctx := context.Background()
	var holder func()
	holder, _ = slots.Acquire(ctx, intelNode, DecodeClassHEVCBeyondUHD, 0, func() {
		time.Sleep(100 * time.Millisecond)
		holder()
	})
	generated := make(chan error, 1)
	go func() {
		time.Sleep(20 * time.Millisecond) // after playback asks
		release, err := slots.Acquire(ctx, intelNode, DecodeClassHEVCBeyondUHD, 300*time.Millisecond, nil)
		if err == nil {
			release()
		}
		generated <- err
	}()
	playback, err := slots.AcquireInteractive(ctx, intelNode, DecodeClassHEVCBeyondUHD, 5*time.Second)
	if err != nil {
		t.Fatalf("playback = %v", err)
	}
	if err := <-generated; !errors.Is(err, ErrDecodeSlotBusy) {
		t.Fatalf("the generated decode = %v; want it kept waiting behind playback", err)
	}
	playback()
}

// TestTwoPlaybacksWaitingTogetherDoNotRefuseEachOther: with two slots, two
// playbacks waiting on yielding holders both get one.
func TestTwoPlaybacksWaitingTogetherDoNotRefuseEachOther(t *testing.T) {
	t.Parallel()
	slots := testSlots()
	slots.SetLimits(map[Vendor]map[string]int{VendorIntel: {DecodeClassHEVCBeyondUHD: 2}})
	ctx := context.Background()
	for range 2 {
		var release func()
		release, _ = slots.Acquire(ctx, intelNode, DecodeClassHEVCBeyondUHD, 0, func() {
			time.Sleep(50 * time.Millisecond)
			release()
		})
	}
	results := make(chan error, 2)
	for range 2 {
		go func() {
			release, err := slots.AcquireInteractive(ctx, intelNode, DecodeClassHEVCBeyondUHD, 5*time.Second)
			if err == nil {
				defer release()
				time.Sleep(50 * time.Millisecond)
			}
			results <- err
		}()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatalf("a playback = %v", err)
		}
	}
}
