package main

import (
	"strings"
	"testing"
)

func TestClassifyRecognisesServerLaunches(t *testing.T) {
	cases := []struct {
		tool, args, want string
	}{
		{"ffmpeg", "-version", "capability"},
		{"ffmpeg", "-hide_banner -hwaccels", "capability"},
		{"ffprobe", "-version", "capability"},
		{"ffprobe", "-v error -print_format json -show_format -show_streams /m/a.mp4", "probe"},
		// generatedassets.stashPHashFrameArgs, software decode.
		{"ffmpeg", "-nostdin -v error -threads 1 -ss 0.6 -i /m/a.mp4 -frames:v 1 -vf scale=160:-1 -c:v bmp -f rawvideo pipe:1", "phash_frame"},
		// The same frame as Stash requests it, written to "-", fast and
		// slow seek.
		{"ffmpeg", "-v error -y -threads 1 -ss 0.6 -i /m/a.mp4 -frames:v 1 -vf scale=160:-2 -c:v bmp -f rawvideo -", "phash_frame"},
		{"ffmpeg", "-v error -y -i /m/a.mp4 -ss 0.6 -frames:v 1 -vf scale=160:-2 -c:v bmp -f rawvideo -", "phash_frame"},
		{"ffmpeg", "-nostdin -v error -i /m/a.mp4 -vf setpts=PTS-STARTPTS,fps=1/5.000,scale=9:8,format=gray -f rawvideo -pix_fmt gray -y /t/raw", "dhash"},
		{"ffmpeg", "-nostdin -v error -ss 1 -i /m/a.mp4 -frames:v 1 -vf scale=640:360 -q:v 3 -y /t/thumb.jpg", "frame_grab"},
		{"ffmpeg", "-nostdin -v error -i /m/a.mp4 -vf tile=9x9 -frames:v 1 -q:v 3 -y /t/sprite.jpg", "sprite"},
		{"ffmpeg", "-nostdin -v error -i /m/a.mp4 -filter_complex [0:v]trim[v0];[v0]concat=n=1:v=1:a=0[v] -y /t/p.mp4", "preview"},
		{"ffmpeg", "-nostdin -v error -i /m/a.mp4 -c:v libx264 -y /t/out.mp4", "other"},
	}
	for _, c := range cases {
		if got := classify(c.tool, strings.Fields(c.args)); got != c.want {
			t.Errorf("classify(%s %s) = %q, want %q", c.tool, c.args, got, c.want)
		}
	}
}
