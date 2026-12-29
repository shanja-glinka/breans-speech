package domain

import "encoding/binary"

// A short energy window avoids splitting on a single zero crossing. Search
// at most the last quarter or two seconds to bound repeated recognition work.
const (
	quietBlock = SampleRate / 50
	searchTail = 2 * SampleRate
)

// TailSamples bounds the quiet search to the last part of a full window.
func TailSamples(samples int) int { return min(samples/4, searchTail) }

// QuietCut finds a stable low-energy boundary in a little-endian PCM tail.
func QuietCut(tail []byte, end int) int {
	cut := end
	var lowest int64 = 1 << 62
	for i := len(tail); i >= 2*quietBlock; i -= 2 * quietBlock {
		var energy int64
		for j := i - 2*quietBlock; j < i; j += 2 {
			v := int64(int16(binary.LittleEndian.Uint16(tail[j:])))
			energy += v * v
		}
		if energy < lowest {
			lowest = energy
			cut = end - (len(tail)-i)/2 - quietBlock/2
		}
	}
	if cut == end-quietBlock/2 {
		return end
	}
	return cut
}
