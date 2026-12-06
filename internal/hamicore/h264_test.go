package hamicore

import (
	"bytes"
	"io"
	"math/rand"
	"testing"
	"time"
)

func TestH264FirstMBInSliceMatchesRBSPReference(t *testing.T) {
	cases := [][]byte{
		nil,
		{0x41},
		{0x41, 0x80},
		{0x41, 0x40},
		{0x41, 0x00, 0x00, 0x03, 0x80},
		{0x41, 0x00, 0x00, 0x03, 0x40},
		{0x41, 0x00, 0x00, 0x03},
		{0x41, 0x00, 0x00, 0x03, 0x00, 0x00, 0x03, 0x80},
		{0x41, 0x00, 0x00, 0x02, 0x80},
	}
	tooManyLeadingZeros := make([]byte, 40)
	tooManyLeadingZeros[0] = 0x41
	cases = append(cases, tooManyLeadingZeros)
	for index, nal := range cases {
		assertH264FirstMBMatchesReference(t, index, nal)
	}

	random := rand.New(rand.NewSource(0x48414d49))
	for index := 0; index < 2048; index++ {
		nal := make([]byte, 1+random.Intn(2048))
		nal[0] = 0x41
		_, _ = random.Read(nal[1:])
		assertH264FirstMBMatchesReference(t, index+len(cases), nal)
	}
}

func TestH264FirstMBInSliceAllocatesNothingForCommonSliceStart(t *testing.T) {
	nal := make([]byte, 1200)
	nal[0] = 0x41
	nal[1] = 0x80
	if allocations := testing.AllocsPerRun(100, func() {
		if !H264SliceStartsPicture(nal) {
			t.Fatal("first macroblock was not recognized")
		}
	}); allocations != 0 {
		t.Fatalf("slice-start probe allocations = %v, want 0", allocations)
	}
}

func TestH264SliceStartsPictureCheckedRejectsMalformedFirstMBPrefixes(t *testing.T) {
	for _, nal := range [][]byte{
		nil,
		{0x41},
		{0x41, 0x00},
		{0x41, 0x00, 0x00, 0x00, 0x00, 0x00},
	} {
		if starts, valid := H264SliceStartsPictureChecked(nal); valid {
			t.Errorf("malformed slice %x returned starts=%t, valid=true", nal, starts)
		}
	}
	for _, tc := range []struct {
		nal        []byte
		wantStarts bool
	}{
		{nal: []byte{0x41, 0x80}, wantStarts: true},
		{nal: []byte{0x41, 0x40}, wantStarts: false},
	} {
		if starts, valid := H264SliceStartsPictureChecked(tc.nal); !valid || starts != tc.wantStarts {
			t.Errorf("slice %x = starts:%t valid:%t, want starts:%t valid:true",
				tc.nal, starts, valid, tc.wantStarts)
		}
	}
}

func TestReadH264FramesCountsPicturesAcrossReaderBoundaries(t *testing.T) {
	sps := []byte{0x67, 0x42, 0x00, 0x1e, 0x80}
	pps := []byte{0x68, 0xc0}
	idrFirst := []byte{0x65, 0x80, 0x11}
	idrContinuation := []byte{0x65, 0x40, 0x22}
	pFirst := []byte{0x41, 0x80, 0x33}
	pContinuation := []byte{0x41, 0x40, 0x44}
	stream := annexBTestStream(sps, pps, idrFirst, idrContinuation, pFirst, pContinuation)

	frames, err := ReadH264FramesWithDuration(&oneByteReader{data: stream}, 33*time.Millisecond)
	if err != nil {
		t.Fatalf("read chunked multi-slice stream: %v", err)
	}
	if len(frames) != 2 {
		t.Fatalf("parsed %d frames from two pictures, want 2", len(frames))
	}
	if frames[0].Duration != 33*time.Millisecond || frames[1].Duration != 33*time.Millisecond {
		t.Fatalf("frame durations = %s, %s; want 33ms each", frames[0].Duration, frames[1].Duration)
	}
	for _, nal := range [][]byte{sps, pps, idrFirst, idrContinuation} {
		if !bytes.Contains(frames[0].Data, annexBNALTest(nal)) {
			t.Errorf("first picture is missing NAL %x", nal)
		}
	}
	for _, nal := range [][]byte{pFirst, pContinuation} {
		if !bytes.Contains(frames[1].Data, annexBNALTest(nal)) {
			t.Errorf("second picture is missing NAL %x", nal)
		}
	}
	if bytes.Contains(frames[0].Data, annexBNALTest(pFirst)) ||
		bytes.Contains(frames[1].Data, annexBNALTest(idrFirst)) {
		t.Fatal("NAL slices crossed picture boundaries")
	}
}

func TestReadH264FramesRejectsMalformedFirstMBPrefix(t *testing.T) {
	stream := annexBTestStream(
		[]byte{0x67, 0x42, 0x00, 0x1e, 0x80},
		[]byte{0x68, 0xc0},
		[]byte{0x65},
	)
	if _, err := ReadH264FramesWithDuration(bytes.NewReader(stream), 20*time.Millisecond); err == nil {
		t.Fatal("truncated slice header was accepted")
	}
}

func TestReadH264FramesCountsSingleSlicePicturesOnce(t *testing.T) {
	stream := annexBTestStream(
		[]byte{0x67, 0x42, 0x00, 0x1e, 0x80},
		[]byte{0x68, 0xc0},
		[]byte{0x65, 0x80, 0x11},
		[]byte{0x41, 0x80, 0x22},
	)
	frames, err := ReadH264FramesWithDuration(bytes.NewReader(stream), 20*time.Millisecond)
	if err != nil {
		t.Fatalf("read single-slice stream: %v", err)
	}
	if len(frames) != 2 {
		t.Fatalf("parsed %d single-slice frames, want 2", len(frames))
	}
}

type oneByteReader struct {
	data []byte
	next int
}

func (r *oneByteReader) Read(buffer []byte) (int, error) {
	if r.next == len(r.data) {
		return 0, io.EOF
	}
	if len(buffer) == 0 {
		return 0, nil
	}
	buffer[0] = r.data[r.next]
	r.next++
	return 1, nil
}

func annexBTestStream(nals ...[]byte) []byte {
	var stream []byte
	for _, nal := range nals {
		stream = append(stream, annexBNALTest(nal)...)
	}
	return stream
}

func annexBNALTest(nal []byte) []byte {
	out := []byte{0, 0, 0, 1}
	return append(out, nal...)
}

func BenchmarkH264FirstMBInSlice(b *testing.B) {
	for _, tc := range []struct {
		name      string
		first     byte
		wantStart bool
	}{
		{name: "first_mb_zero", first: 0x80, wantStart: true},
		{name: "first_mb_nonzero", first: 0x40},
	} {
		nal := make([]byte, 1200)
		nal[0], nal[1] = 0x41, tc.first
		for index := 2; index < len(nal); index++ {
			nal[index] = byte(index*31 + 7)
		}
		b.Run(tc.name+"/reference", func(b *testing.B) {
			benchmarkH264FirstMB(b, nal, tc.wantStart, h264FirstMBReference)
		})
		b.Run(tc.name+"/optimized", func(b *testing.B) {
			benchmarkH264FirstMB(b, nal, tc.wantStart, H264SliceStartsPicture)
		})
	}
}

func benchmarkH264FirstMB(
	b *testing.B,
	nal []byte,
	wantStart bool,
	probe func([]byte) bool,
) {
	b.ReportAllocs()
	b.ResetTimer()
	starts := 0
	for index := 0; index < b.N; index++ {
		if probe(nal) {
			starts++
		}
	}
	b.StopTimer()
	want := 0
	if wantStart {
		want = b.N
	}
	if starts != want {
		b.Fatalf("probe recognized %d first macroblocks, want %d", starts, want)
	}
}

func assertH264FirstMBMatchesReference(t *testing.T, index int, nal []byte) {
	t.Helper()
	got, want := H264SliceStartsPicture(nal), h264FirstMBReference(nal)
	if got != want {
		t.Fatalf("NAL case %d: optimized result=%v, reference=%v, bytes=%x", index, got, want, nal)
	}
}

func h264FirstMBReference(nal []byte) bool {
	if len(nal) < 2 {
		return true
	}
	rbsp := make([]byte, 0, len(nal)-1)
	for index := 1; index < len(nal); index++ {
		if index+2 < len(nal) && nal[index] == 0 && nal[index+1] == 0 && nal[index+2] == 3 {
			rbsp = append(rbsp, 0, 0)
			index += 2
			continue
		}
		rbsp = append(rbsp, nal[index])
	}
	bitPosition, leadingZeros := 0, 0
	for {
		if bitPosition/8 >= len(rbsp) {
			return true
		}
		bit := (rbsp[bitPosition/8] >> (7 - bitPosition%8)) & 1
		bitPosition++
		if bit == 1 {
			return leadingZeros == 0
		}
		leadingZeros++
		if leadingZeros > 31 {
			return true
		}
	}
}
