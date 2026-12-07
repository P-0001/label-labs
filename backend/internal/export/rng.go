// Package export builds YOLO datasets. This file holds the pure logic: the
// Mulberry32 PRNG, the shuffle it drives, and the train/val split sizing.
// They must stay bit-identical to the original JavaScript so a given seed
// keeps producing the same split.
package export

import "math"

// DefaultSeed is the shuffle seed used when Options.Seed is nil.
const DefaultSeed = 42

// RNG is Mulberry32: same seed, same sequence as the JavaScript original.
// uint32 wraparound arithmetic stands in for JS's `>>> 0` and Math.imul.
type RNG struct {
	s uint32
}

// NewRNG returns a Mulberry32 generator seeded with seed.
func NewRNG(seed uint32) *RNG {
	return &RNG{s: seed}
}

// Next returns the next value in [0, 1).
func (r *RNG) Next() float64 {
	r.s += 0x6D2B79F5
	t := r.s
	t = mulU32(t^(t>>15), t|1)
	t ^= t + mulU32(t^(t>>7), t|61)
	return float64(t^(t>>14)) / 4294967296
}

// mulU32 mirrors Math.imul: 32-bit integer multiplication with wraparound,
// interpreted as unsigned here since the algorithm only ever uses the result via
// `>>> 0` (unsigned) afterward.
func mulU32(a, b uint32) uint32 {
	return uint32(uint64(a) * uint64(b))
}

// ShuffleInPlace is a Fisher-Yates shuffle driven by rng.
func ShuffleInPlace[T any](arr []T, rng *RNG) {
	for i := len(arr) - 1; i > 0; i-- {
		j := int(math.Floor(rng.Next() * float64(i+1)))
		arr[i], arr[j] = arr[j], arr[i]
	}
}

// ValCountFor is how many of total images go to the validation split.
func ValCountFor(total int, valRatio float64) int {
	if total <= 0 || valRatio <= 0 {
		return 0
	}
	n := int(math.Floor(float64(total) * valRatio))
	if n < 1 {
		n = 1
	}
	return n
}
