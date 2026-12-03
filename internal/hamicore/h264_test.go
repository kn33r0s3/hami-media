package hamicore

import (
	"math/rand"
	"testing"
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
		if !h264FirstMBInSlice(nal) {
			t.Fatal("first macroblock was not recognized")
		}
	}); allocations != 0 {
		t.Fatalf("slice-start probe allocations = %v, want 0", allocations)
	}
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
			benchmarkH264FirstMB(b, nal, tc.wantStart, h264FirstMBInSlice)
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
	got, want := h264FirstMBInSlice(nal), h264FirstMBReference(nal)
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
