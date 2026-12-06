package livestate

import (
	"testing"
)

func benchmarkFrame() Frame {
	return Frame{
		Epoch:    1,
		Sequence: 1,
		Kind:     KindReplace,
		Payload:  make([]byte, 1024),
	}
}

func BenchmarkMarshalBinary1KiB(b *testing.B) {
	frame := benchmarkFrame()
	b.ReportAllocs()
	b.SetBytes(int64(len(frame.Payload)))
	for i := 0; i < b.N; i++ {
		if _, err := frame.MarshalBinary(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkUnmarshalBinary1KiB(b *testing.B) {
	wire, err := benchmarkFrame().MarshalBinary()
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.SetBytes(int64(len(wire) - HeaderSize))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := UnmarshalBinary(wire); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkReceiverApply1KiB(b *testing.B) {
	frame := benchmarkFrame()
	frame.Kind = KindSnapshot
	receiver := &Receiver{}
	if _, err := receiver.Apply(frame); err != nil {
		b.Fatal(err)
	}
	frame.Kind = KindReplace
	b.ReportAllocs()
	b.SetBytes(int64(len(frame.Payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		frame.Sequence++
		if _, err := receiver.Apply(frame); err != nil {
			b.Fatal(err)
		}
	}
}
