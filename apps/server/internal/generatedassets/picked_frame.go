package generatedassets

import (
	"context"
	"errors"
	"fmt"
	"image/jpeg"
	"os"
	"path/filepath"

	"github.com/Velvet-Project/velvet-server/internal/coverpick"
)

// A last-resort scene cover is picked, not taken at a fixed
// 20%: once the frame-cover gate opens, the walk asks for the cover with
// candidates spread across the video (coverpick.CandidateTimestamps). Each is
// grabbed as an ordinary cover frame at the recipe's size, and the picker
// that chooses the backup still keeps the best one. When every candidate is
// dropped (a video of black frames, say), the recipe's own frame is used, so
// the scene still gets a cover.

// candidateGrab writes the cover frame at timestampMS to path. It returns
// false, with no error, for a candidate to skip (one past the last keyframe,
// say); an error ends the pick.
type candidateGrab func(ctx context.Context, timestampMS int64, path string) (bool, error)

// pickFrame grabs each candidate into directory, keeps the best one at
// output, and reports whether one was picked. Ties go to the earliest
// candidate, so the pick is deterministic; only the best decoded frame is
// held at a time.
func pickFrame(ctx context.Context, directory, output string, timestamps []int64, durationMS int64,
	grab candidateGrab) (bool, error) {
	if durationMS < 1 {
		return false, nil
	}
	best, bestScore := "", 0.0
	for index, timestamp := range timestamps {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		path := filepath.Join(directory, fmt.Sprintf("candidate-%02d.jpg", index))
		grabbed, err := grab(ctx, timestamp, path)
		if err != nil {
			return false, err
		}
		if !grabbed {
			continue
		}
		file, err := os.Open(path)
		if err != nil {
			continue
		}
		frame, err := jpeg.Decode(file)
		_ = file.Close()
		if err != nil {
			continue
		}
		assessment := coverpick.Assess(frame, float64(timestamp)/float64(durationMS))
		if assessment.Dropped != "" {
			continue
		}
		if best == "" || assessment.Score > bestScore {
			best, bestScore = path, assessment.Score
		}
	}
	if best == "" {
		return false, nil
	}
	if err := os.Rename(best, output); err != nil {
		return false, fmt.Errorf("keep picked cover frame: %w", err)
	}
	return true, nil
}

// generatePickedFrame writes the best of params.PickFromMS's frames to
// output, or the frame at params.TimestampMS when every one is dropped. On a
// GPU, a candidate that fails fails the attempt, so software redoes the
// cover, as a sprite tile does; in software a candidate it cannot grab is
// skipped.
func (generator ffmpegGenerator) generatePickedFrame(ctx context.Context, input, output string,
	params GenerateThumbnailParams) error {
	single := params
	single.PickFromMS, single.PickDurationMS = nil, 0
	// Read once for every candidate.
	generator = generator.withBoundedSourceLayout(ctx, input)
	directory, err := os.MkdirTemp(filepath.Dir(output), "cover-candidates-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(directory)
	picked, err := pickFrame(ctx, directory, output, params.PickFromMS, params.PickDurationMS,
		func(ctx context.Context, timestampMS int64, path string) (bool, error) {
			candidate := single
			candidate.TimestampMS = timestampMS
			err := generator.Generate(ctx, input, path, candidate)
			if err == nil {
				return spriteFrameWritten(path), nil
			}
			if ctx.Err() != nil || errors.Is(err, errHardwareDecodeStalled) || generator.hwaccel != "" {
				return false, err
			}
			return false, nil
		})
	if err != nil || picked {
		return err
	}
	return generator.Generate(ctx, input, output, single)
}
