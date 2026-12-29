package domain

// HasSignal excludes digital silence. The worker's mandatory detector judges
// noise and quiet speech without losing any of the original timeline.
func (r Recording) HasSignal() bool {
	for _, sample := range r.PCM {
		if sample != 0 {
			return true
		}
	}
	return false
}

// A short energy window avoids splitting on a single zero crossing. Search
// at most the last quarter or two seconds to bound repeated recognition work.
const (
	quietBlock = SampleRate / 50
	searchTail = 2 * SampleRate
)

// Window returns a quiet cut within the loaded worker's maximum input length.
func Window(pcm []int16, maxSeconds int) int {
	if maxSeconds <= 0 {
		return 0
	}
	if maxSeconds >= (len(pcm)+SampleRate-1)/SampleRate {
		return len(pcm)
	}
	end := maxSeconds * SampleRate
	cut := end
	var lowest int64 = 1 << 62
	for i := end; i >= end-min(end/4, searchTail)+quietBlock; i -= quietBlock {
		var energy int64
		for _, s := range pcm[i-quietBlock : i] {
			energy += int64(s) * int64(s)
		}
		if energy < lowest {
			lowest = energy
			cut = i - quietBlock/2
		}
	}
	if cut == end-quietBlock/2 {
		return end
	}
	return cut
}
