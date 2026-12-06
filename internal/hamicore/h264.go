package hamicore

import (
	"errors"
	"fmt"
	"io"
	"math"
	"time"

	"github.com/pion/webrtc/v4/pkg/media"
	"github.com/pion/webrtc/v4/pkg/media/h264reader"
)

// H264FrameInterval validates the frame-rate contract shared by both Hami executables.
func H264FrameInterval(fps float64) (time.Duration, error) {
	if math.IsNaN(fps) || math.IsInf(fps, 0) || fps < 1 || fps > 120 {
		return 0, fmt.Errorf("frame rate %v fps is outside 1..120 fps", fps)
	}
	interval := time.Duration(math.Round(float64(time.Second) / fps))
	if interval <= 0 {
		return 0, fmt.Errorf("frame rate %v fps gives a non-positive send interval", fps)
	}
	return interval, nil
}

// ReadH264FramesWithFrameRate uses the shared Annex-B access-unit parser.
func ReadH264FramesWithFrameRate(source io.Reader, fps float64) ([]media.Sample, error) {
	interval, err := H264FrameInterval(fps)
	if err != nil {
		return nil, err
	}
	return ReadH264FramesWithDuration(source, interval)
}

// ReadH264FramesWithDuration emits one Pion sample per decoded picture.
func ReadH264FramesWithDuration(source io.Reader, frameDuration time.Duration) ([]media.Sample, error) {
	if frameDuration <= 0 {
		return nil, errors.New("H.264 frame duration must be positive")
	}
	reader, err := h264reader.NewReader(source)
	if err != nil {
		return nil, fmt.Errorf("create H.264 reader: %w", err)
	}

	var sps, pps []byte
	var frames []media.Sample
	var pending []byte
	pendingIsIDR := false
	pendingHasSlice := false
	flush := func() error {
		if !pendingHasSlice {
			pending = pending[:0]
			return nil
		}
		if pendingIsIDR {
			if len(sps) == 0 || len(pps) == 0 {
				return errors.New("H.264 source must provide SPS and PPS before an IDR")
			}
			frame := make([]byte, 0, len(sps)+len(pps)+len(pending)+12)
			frame = appendAnnexBNAL(frame, sps)
			frame = appendAnnexBNAL(frame, pps)
			frame = append(frame, pending...)
			frames = append(frames, media.Sample{Data: frame, Duration: frameDuration})
		} else {
			if len(frames) == 0 {
				return errors.New("H.264 source contains a non-IDR slice before its first SPS/PPS-backed IDR")
			}
			frames = append(frames, media.Sample{Data: append([]byte(nil), pending...), Duration: frameDuration})
		}
		pending = pending[:0]
		pendingHasSlice = false
		pendingIsIDR = false
		return nil
	}
	for {
		nal, err := reader.NextNAL()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read H.264 NAL: %w", err)
		}
		switch nal.UnitType {
		case h264reader.NalUnitTypeSPS:
			if err := flush(); err != nil {
				return nil, err
			}
			sps = append(sps[:0], nal.Data...)
		case h264reader.NalUnitTypePPS:
			if err := flush(); err != nil {
				return nil, err
			}
			pps = append(pps[:0], nal.Data...)
		case h264reader.NalUnitTypeAUD:
			if err := flush(); err != nil {
				return nil, err
			}
		case h264reader.NalUnitTypeCodedSliceIdr,
			h264reader.NalUnitTypeCodedSliceNonIdr,
			h264reader.NalUnitTypeCodedSliceDataPartitionA:
			isIDR := nal.UnitType == h264reader.NalUnitTypeCodedSliceIdr
			startsPicture, validSliceHeader := H264SliceStartsPictureChecked(nal.Data)
			if !validSliceHeader {
				return nil, errors.New("H.264 source contains a malformed first_mb_in_slice prefix")
			}
			if pendingHasSlice && startsPicture {
				if err := flush(); err != nil {
					return nil, err
				}
			}
			if !pendingHasSlice {
				pendingIsIDR = isIDR
			}
			pending = appendAnnexBNAL(pending, nal.Data)
			pendingHasSlice = true
		case h264reader.NalUnitTypeCodedSliceDataPartitionB,
			h264reader.NalUnitTypeCodedSliceDataPartitionC:
			if !pendingHasSlice {
				return nil, errors.New("H.264 source contains a slice data partition before any slice")
			}
			pending = appendAnnexBNAL(pending, nal.Data)
		}
	}
	if err := flush(); err != nil {
		return nil, err
	}
	if len(frames) == 0 {
		return nil, errors.New("H.264 source contains no SPS/PPS-backed IDR frames")
	}
	return frames, nil
}

// H264SliceStartsPicture reports whether a slice starts a new picture.
// Malformed slice headers fail closed as a new picture.
func H264SliceStartsPicture(nal []byte) bool {
	startsPicture, valid := H264SliceStartsPictureChecked(nal)
	return !valid || startsPicture
}

// H264SliceStartsPictureChecked also reports whether first_mb_in_slice was
// completely present and bounded in the NAL payload.
func H264SliceStartsPictureChecked(nal []byte) (startsPicture, valid bool) {
	if len(nal) < 2 {
		return false, false
	}
	leadingZeros, consecutiveZeros := 0, 0
	for i := 1; i < len(nal); i++ {
		value := nal[i]
		if consecutiveZeros == 2 && value == 3 {
			consecutiveZeros = 0
			continue
		}
		for mask := byte(0x80); mask != 0; mask >>= 1 {
			if value&mask != 0 {
				return leadingZeros == 0, true
			}
			leadingZeros++
			if leadingZeros > 31 {
				return false, false
			}
		}
		if value == 0 {
			if consecutiveZeros < 2 {
				consecutiveZeros++
			}
		} else {
			consecutiveZeros = 0
		}
	}
	return false, false
}

func appendAnnexBNAL(dst, nal []byte) []byte {
	dst = append(dst, 0, 0, 0, 1)
	return append(dst, nal...)
}
