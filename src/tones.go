package main

import "math"

func clickPCM() []int16 {
	out := make([]int16, rate/50)
	for i := range out {
		t := float64(i) / rate
		out[i] = clip(24000 * math.Exp(-t*260) * math.Sin(2*math.Pi*1800*t))
	}
	return out
}

// countPCM is n short beeps, for telling the attempts of a sound test apart.
func countPCM(n int) []int16 {
	var out []int16
	for range n {
		for i := 0; i < rate*22/100; i++ {
			t := float64(i) / rate
			env := math.Min(1, t*200) * math.Exp(-t*9)
			out = append(out, clip(12000*env*(math.Sin(2*math.Pi*880*t)+0.3*math.Sin(2*math.Pi*1760*t))))
		}
		out = append(out, make([]int16, rate/8)...)
	}
	return append(out, make([]int16, rate/4)...)
}

func chimePCM() []int16 {
	var out []int16
	for _, f := range []float64{659.25, 987.77} {
		for i := 0; i < rate*28/100; i++ {
			t := float64(i) / rate
			env := math.Min(1, t*200) * math.Exp(-t*7)
			out = append(out, clip(9000*env*(math.Sin(2*math.Pi*f*t)+0.3*math.Sin(4*math.Pi*f*t))))
		}
	}
	return append(out, make([]int16, rate/5)...)
}

// tonePCM is the test tone of the room view: three soft notes, with enough overtones to
// hear where they come from.
func tonePCM() []int16 {
	const note, gap = rate * 38 / 100, rate * 8 / 100
	var out []int16
	for range 3 {
		for i := range note {
			t, left := float64(i)/rate, float64(note-i)/rate
			env := math.Min(1, math.Min(t*80, left*40))
			w := 2 * math.Pi * 440 * t
			out = append(out, clip(8000*env*(math.Sin(w)+0.4*math.Sin(2*w)+0.25*math.Sin(4*w))))
		}
		out = append(out, make([]int16, gap)...)
	}
	return append(out, make([]int16, rate/5)...)
}
