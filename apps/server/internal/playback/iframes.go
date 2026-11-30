package playback

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// An I-frame playlist lets system players (AVPlayer) show scrub thumbnails.
// It points byte ranges at the first keyframe of each existing segment: no
// extra encode. Any parse failure omits it; playback never depends on it.

const (
	iframeInitMaxBytes = 4 << 20
	iframeMoofMaxBytes = 1 << 20
	sampleNonSync      = 0x00010000
)

var errIFrameUnsupported = errors.New("segment has no usable leading keyframe")

// iframeTrack is the video track of an init segment.
type iframeTrack struct {
	trackID                   uint32
	codecs                    string
	width, height             int
	defaultSize, defaultFlags uint32
	hasDefaultFlags           bool
	err                       error
}

// iframeSpan is the byte range of a segment's leading keyframe.
type iframeSpan struct {
	offset, length int64
	err            error
}

// iframeIndex caches parsed inits and segments by stage name, so a growing
// playlist reads each file once. A nil index caches nothing.
type iframeIndex struct {
	inits    map[string]iframeTrack
	segments map[string]iframeSpan
}

func newIFrameIndex() *iframeIndex {
	return &iframeIndex{inits: map[string]iframeTrack{}, segments: map[string]iframeSpan{}}
}

func (index *iframeIndex) init(path, name string) iframeTrack {
	if index != nil {
		if track, ok := index.inits[name]; ok {
			return track
		}
	}
	track, err := parseIFrameInit(path)
	track.err = err
	if index != nil {
		index.inits[name] = track
	}
	return track
}

func (index *iframeIndex) segment(path, name string, track iframeTrack) iframeSpan {
	if index != nil {
		if span, ok := index.segments[name]; ok {
			return span
		}
	}
	span, err := parseIFrameSegment(path, track)
	span.err = err
	if index != nil {
		index.segments[name] = span
	}
	return span
}

// iframeVariant is a built I-frame playlist and its master attributes.
type iframeVariant struct {
	body          string
	peak, average int64
	codecs        string
	width, height int
}

// buildIFramePlaylist derives the I-frame playlist from a rewritten media
// playlist. inits and segments map line indexes to stage file names.
func buildIFramePlaylist(root string, lines []string, inits, segments map[int]string,
	index *iframeIndex) (iframeVariant, error) {
	var variant iframeVariant
	var track iframeTrack
	haveTrack := false
	out := make([]string, 0, len(lines)+len(segments))
	duration, totalDuration, totalBytes := 0.0, 0.0, int64(0)
	for i, line := range lines {
		switch {
		case line == "#EXTM3U":
			// Version 7 covers fMP4, byte ranges and I-frames only.
			out = append(out, line, "#EXT-X-VERSION:7", "#EXT-X-I-FRAMES-ONLY")
		case strings.HasPrefix(line, "#EXT-X-TARGETDURATION:"), strings.HasPrefix(line, "#EXT-X-MEDIA-SEQUENCE:"),
			strings.HasPrefix(line, "#EXT-X-PLAYLIST-TYPE:"), line == "#EXT-X-DISCONTINUITY",
			line == "#EXT-X-GAP", line == "#EXT-X-ENDLIST":
			out = append(out, line)
		case strings.HasPrefix(line, "#EXT-X-MAP:"):
			next := index.init(filepath.Join(root, inits[i]), inits[i])
			if next.err != nil {
				return variant, next.err
			}
			if haveTrack && next.codecs != track.codecs {
				return variant, errors.New("inits disagree on the video codec")
			}
			track, haveTrack = next, true
			variant.width, variant.height = max(variant.width, next.width), max(variant.height, next.height)
			out = append(out, line)
		case strings.HasPrefix(line, "#EXTINF:"):
			value, err := hlsSegmentDuration(line)
			if err != nil {
				return variant, err
			}
			duration = value
			out = append(out, line)
		case line != "" && !strings.HasPrefix(line, "#"):
			name, real := segments[i]
			if !real {
				// An offset session's gap placeholder.
				out = append(out, line)
				continue
			}
			if !haveTrack || duration <= 0 {
				return variant, errors.New("segment precedes its init or duration")
			}
			span := index.segment(filepath.Join(root, name), name, track)
			if span.err != nil {
				return variant, span.err
			}
			out = append(out, fmt.Sprintf("#EXT-X-BYTERANGE:%d@%d", span.length, span.offset), line)
			totalDuration += duration
			totalBytes += span.length
			variant.peak = max(variant.peak, int64(math.Ceil(float64(span.length*8)/duration)))
			duration = 0
		}
	}
	if !haveTrack || totalDuration <= 0 || len(out) == 0 || out[0] != "#EXTM3U" {
		return variant, errors.New("media playlist has no I-frames")
	}
	variant.average = int64(math.Ceil(float64(totalBytes*8) / totalDuration))
	variant.codecs = track.codecs
	variant.body = strings.Join(out, "\n") + "\n"
	return variant, nil
}

// iframeStreamInf is the master's line for the I-frame playlist at uri.
func iframeStreamInf(variant iframeVariant, uri string) string {
	line := fmt.Sprintf("#EXT-X-I-FRAME-STREAM-INF:BANDWIDTH=%d,AVERAGE-BANDWIDTH=%d,CODECS=\"%s\"",
		variant.peak, variant.average, variant.codecs)
	if variant.width > 0 && variant.height > 0 {
		line += fmt.Sprintf(",RESOLUTION=%dx%d", variant.width, variant.height)
	}
	return line + ",URI=\"" + uri + "\"\n"
}

// mp4Box is one box inside a parsed buffer.
type mp4Box struct {
	kind    string
	start   int // offset of the box header in the buffer
	payload []byte
}

// mp4Children lists the boxes in data.
func mp4Children(data []byte) ([]mp4Box, error) {
	var boxes []mp4Box
	for offset := 0; offset < len(data); {
		if len(data)-offset < 8 {
			return nil, errors.New("truncated box header")
		}
		size := uint64(binary.BigEndian.Uint32(data[offset:]))
		kind := string(data[offset+4 : offset+8])
		header := uint64(8)
		switch size {
		case 0:
			size = uint64(len(data) - offset)
		case 1:
			if len(data)-offset < 16 {
				return nil, errors.New("truncated large box header")
			}
			size, header = binary.BigEndian.Uint64(data[offset+8:]), 16
		}
		if size < header || size > uint64(len(data)-offset) {
			return nil, errors.New("box overruns its parent")
		}
		boxes = append(boxes, mp4Box{kind: kind, start: offset, payload: data[offset+int(header) : offset+int(size)]})
		offset += int(size)
	}
	return boxes, nil
}

func mp4Child(data []byte, kind string) ([]byte, bool) {
	boxes, err := mp4Children(data)
	if err != nil {
		return nil, false
	}
	for _, box := range boxes {
		if box.kind == kind {
			return box.payload, true
		}
	}
	return nil, false
}

func mp4Path(data []byte, kinds ...string) ([]byte, bool) {
	for _, kind := range kinds {
		var ok bool
		if data, ok = mp4Child(data, kind); !ok {
			return nil, false
		}
	}
	return data, true
}

// parseIFrameInit finds the video track, its codec string and its defaults.
func parseIFrameInit(path string) (iframeTrack, error) {
	var track iframeTrack
	file, err := os.Open(path)
	if err != nil {
		return track, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, iframeInitMaxBytes+1))
	if err != nil {
		return track, err
	}
	if len(data) > iframeInitMaxBytes {
		return track, errors.New("init segment is too large")
	}
	moov, ok := mp4Child(data, "moov")
	if !ok {
		return track, errors.New("init segment has no moov")
	}
	traks, err := mp4Children(moov)
	if err != nil {
		return track, err
	}
	for _, trak := range traks {
		if trak.kind != "trak" {
			continue
		}
		hdlr, ok := mp4Path(trak.payload, "mdia", "hdlr")
		if !ok || len(hdlr) < 12 || string(hdlr[8:12]) != "vide" {
			continue
		}
		tkhd, ok := mp4Child(trak.payload, "tkhd")
		if !ok || len(tkhd) < 24 {
			return track, errors.New("video track has no tkhd")
		}
		idOffset := 12
		if tkhd[0] == 1 {
			idOffset = 20
		}
		track.trackID = binary.BigEndian.Uint32(tkhd[idOffset:])
		stsd, ok := mp4Path(trak.payload, "mdia", "minf", "stbl", "stsd")
		if !ok || len(stsd) < 8 {
			return track, errors.New("video track has no sample description")
		}
		entries, err := mp4Children(stsd[8:])
		if err != nil || len(entries) == 0 {
			return track, errors.New("video sample description is invalid")
		}
		entry := entries[0]
		if len(entry.payload) < 78 {
			return track, errors.New("video sample entry is truncated")
		}
		track.width = int(binary.BigEndian.Uint16(entry.payload[24:]))
		track.height = int(binary.BigEndian.Uint16(entry.payload[26:]))
		if track.codecs, err = sampleEntryCodecs(entry.kind, entry.payload[78:]); err != nil {
			return track, err
		}
		break
	}
	if track.trackID == 0 {
		return track, errors.New("init segment has no video track")
	}
	if mvex, ok := mp4Child(moov, "mvex"); ok {
		boxes, _ := mp4Children(mvex)
		for _, box := range boxes {
			if box.kind == "trex" && len(box.payload) >= 24 && binary.BigEndian.Uint32(box.payload[4:]) == track.trackID {
				track.defaultSize = binary.BigEndian.Uint32(box.payload[16:])
				track.defaultFlags, track.hasDefaultFlags = binary.BigEndian.Uint32(box.payload[20:]), true
			}
		}
	}
	return track, nil
}

// sampleEntryCodecs is the RFC 6381 codec string of an AVC or HEVC entry.
// Other entries (Dolby Vision, AV1, encrypted) get no I-frame playlist.
func sampleEntryCodecs(kind string, children []byte) (string, error) {
	switch kind {
	case "avc1", "avc3":
		avcC, ok := mp4Child(children, "avcC")
		if !ok || len(avcC) < 4 {
			return "", errors.New("AVC entry has no avcC")
		}
		return fmt.Sprintf("%s.%02x%02x%02x", kind, avcC[1], avcC[2], avcC[3]), nil
	case "hvc1", "hev1":
		hvcC, ok := mp4Child(children, "hvcC")
		if !ok || len(hvcC) < 13 {
			return "", errors.New("HEVC entry has no hvcC")
		}
		var codecs strings.Builder
		codecs.WriteString(kind + ".")
		if space := hvcC[1] >> 6; space > 0 {
			codecs.WriteByte('A' + space - 1)
		}
		codecs.WriteString(strconv.Itoa(int(hvcC[1]&0x1f)) + ".")
		compatibility := binary.BigEndian.Uint32(hvcC[2:])
		var reversed uint32
		for bit := range 32 {
			reversed |= (compatibility >> bit & 1) << (31 - bit)
		}
		codecs.WriteString(strconv.FormatUint(uint64(reversed), 16) + ".")
		if hvcC[1]&0x20 != 0 {
			codecs.WriteByte('H')
		} else {
			codecs.WriteByte('L')
		}
		codecs.WriteString(strconv.Itoa(int(hvcC[12])))
		constraints := hvcC[6:12]
		last := -1
		for i, value := range constraints {
			if value != 0 {
				last = i
			}
		}
		for _, value := range constraints[:last+1] {
			codecs.WriteString(fmt.Sprintf(".%X", value))
		}
		return codecs.String(), nil
	}
	return "", fmt.Errorf("no I-frame playlist for %q video", kind)
}

// parseIFrameSegment finds the byte range from a segment's first moof to the
// end of its first video sample, which must be a keyframe.
func parseIFrameSegment(path string, track iframeTrack) (iframeSpan, error) {
	var span iframeSpan
	file, err := os.Open(path)
	if err != nil {
		return span, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return span, err
	}
	size := info.Size()
	header := make([]byte, 16)
	for offset := int64(0); offset+8 <= size; {
		if _, err := file.ReadAt(header[:8], offset); err != nil {
			return span, err
		}
		boxSize, headerSize := int64(binary.BigEndian.Uint32(header)), int64(8)
		kind := string(header[4:8])
		switch boxSize {
		case 0:
			boxSize = size - offset
		case 1:
			if _, err := file.ReadAt(header[8:16], offset+8); err != nil {
				return span, err
			}
			large := binary.BigEndian.Uint64(header[8:16])
			if large > math.MaxInt64 {
				return span, errors.New("segment box is too large")
			}
			boxSize, headerSize = int64(large), 16
		}
		if boxSize < headerSize || boxSize > size-offset {
			return span, errors.New("segment box overruns the file")
		}
		if kind != "moof" {
			offset += boxSize
			continue
		}
		if boxSize > iframeMoofMaxBytes {
			return span, errors.New("segment moof is too large")
		}
		moof := make([]byte, boxSize-headerSize)
		if _, err := file.ReadAt(moof, offset+headerSize); err != nil {
			return span, err
		}
		start, length, err := leadingKeyframe(moof, offset, track)
		if err != nil {
			return span, err
		}
		end := start + length
		if start < offset+boxSize || end > size {
			return span, errors.New("keyframe lies outside the segment")
		}
		return iframeSpan{offset: offset, length: end - offset}, nil
	}
	return span, errors.New("segment has no moof")
}

// leadingKeyframe is the file offset and size of the first video sample in
// the moof at moofStart.
func leadingKeyframe(moof []byte, moofStart int64, track iframeTrack) (int64, int64, error) {
	trafs, err := mp4Children(moof)
	if err != nil {
		return 0, 0, err
	}
	firstTraf := true
	for _, traf := range trafs {
		if traf.kind != "traf" {
			continue
		}
		isFirst := firstTraf
		firstTraf = false
		tfhd, ok := mp4Child(traf.payload, "tfhd")
		if !ok || len(tfhd) < 8 || binary.BigEndian.Uint32(tfhd[4:]) != track.trackID {
			continue
		}
		flags := binary.BigEndian.Uint32(tfhd) & 0xffffff
		cursor := 8
		read32 := func(data []byte) (uint32, bool) {
			if len(data) < cursor+4 {
				return 0, false
			}
			value := binary.BigEndian.Uint32(data[cursor:])
			cursor += 4
			return value, true
		}
		base := moofStart
		switch {
		case flags&0x1 != 0:
			if len(tfhd) < cursor+8 {
				return 0, 0, errIFrameUnsupported
			}
			value := binary.BigEndian.Uint64(tfhd[cursor:])
			if value > math.MaxInt64 {
				return 0, 0, errIFrameUnsupported
			}
			base, cursor = int64(value), cursor+8
		case flags&0x020000 == 0 && !isFirst:
			return 0, 0, errIFrameUnsupported
		}
		sampleSize, sampleFlags, hasFlags := track.defaultSize, track.defaultFlags, track.hasDefaultFlags
		for _, field := range []uint32{0x2, 0x8, 0x10, 0x20} {
			if flags&field == 0 {
				continue
			}
			value, ok := read32(tfhd)
			if !ok {
				return 0, 0, errIFrameUnsupported
			}
			switch field {
			case 0x10:
				sampleSize = value
			case 0x20:
				sampleFlags, hasFlags = value, true
			}
		}
		trun, ok := mp4Child(traf.payload, "trun")
		if !ok || len(trun) < 8 || binary.BigEndian.Uint32(trun[4:]) == 0 {
			return 0, 0, errIFrameUnsupported
		}
		flags = binary.BigEndian.Uint32(trun) & 0xffffff
		cursor = 8
		if flags&0x1 == 0 {
			return 0, 0, errIFrameUnsupported
		}
		value, ok := read32(trun)
		if !ok {
			return 0, 0, errIFrameUnsupported
		}
		dataOffset := int64(int32(value))
		if flags&0x4 != 0 {
			if sampleFlags, ok = read32(trun); !ok {
				return 0, 0, errIFrameUnsupported
			}
			hasFlags = true
		}
		if flags&0x100 != 0 {
			if _, ok = read32(trun); !ok {
				return 0, 0, errIFrameUnsupported
			}
		}
		if flags&0x200 != 0 {
			if sampleSize, ok = read32(trun); !ok {
				return 0, 0, errIFrameUnsupported
			}
		}
		if flags&0x400 != 0 && flags&0x4 == 0 {
			if sampleFlags, ok = read32(trun); !ok {
				return 0, 0, errIFrameUnsupported
			}
			hasFlags = true
		}
		if !hasFlags || sampleFlags&sampleNonSync != 0 || sampleSize == 0 {
			return 0, 0, errIFrameUnsupported
		}
		return base + dataOffset, int64(sampleSize), nil
	}
	return 0, 0, errIFrameUnsupported
}
