package voicebench

import (
	"math"
	"math/rand"
	"testing"

	pion "github.com/pion/opus"
)

// 5 s of voiced-like signal: 120-180 Hz glide, harmonics, 4 Hz envelope, noise.
func sig() [][]float32 {
	r := rand.New(rand.NewSource(1))
	fr := make([][]float32, 250)
	ph := 0.0
	n := 0
	for i := range fr {
		f := make([]float32, 960)
		for j := range f {
			t := float64(n) / 48000
			ph += 2 * math.Pi * (150 + 30*math.Sin(2*math.Pi*0.7*t)) / 48000
			v := 0.0
			for h := 1; h < 20; h++ {
				v += math.Sin(ph*float64(h)) / float64(h)
			}
			env := 0.5 + 0.5*math.Sin(2*math.Pi*4*t)
			f[j] = float32(0.15*env*v + 0.01*r.NormFloat64())
			n++
		}
		fr[i] = f
	}
	return fr
}

func pkts(b *testing.B) [][]byte {
	e, err := pion.NewEncoder(pion.WithBitrate(32000))
	if err != nil {
		b.Fatal(err)
	}
	var out [][]byte
	for _, f := range sig() {
		p := make([]byte, 1500)
		n, err := e.EncodeFloat32(f, p)
		if err != nil {
			b.Fatal(err)
		}
		out = append(out, p[:n])
	}
	return out
}

func BenchmarkPionEncode(b *testing.B) {
	fr := sig()
	e, _ := pion.NewEncoder(pion.WithBitrate(32000))
	p := make([]byte, 1500)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := e.EncodeFloat32(fr[i%len(fr)], p); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPionDecode(b *testing.B) {
	ps := pkts(b)
	d, err := pion.NewDecoderWithOutput(48000, 1)
	if err != nil {
		b.Fatal(err)
	}
	o := make([]float32, 5760)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := d.DecodeToFloat32(ps[i%len(ps)], o); err != nil {
			b.Fatal(err)
		}
	}
}
