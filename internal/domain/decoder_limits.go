package domain

import "time"

// Decoder budgets implement the bounded stream in architecture sections 6 and 9.
// These are built-in safety defaults, independent of the model's memory budget.
const (
	// DecoderSampleInterval protects ffmpeg, which has no private watchdog.
	DecoderSampleInterval = 50 * time.Millisecond
	// IdentifySamples is the detector budget from architecture section 6.
	IdentifySamples = 30 * SampleRate
	// DecoderTimeout allows ten minutes for the longest batch job to decode.
	DecoderTimeout = 10 * time.Minute
	// DecoderMemoryBytes caps ffmpeg RSS at half the small-server budget in section 8.
	DecoderMemoryBytes = 250 * MiB
	// DecoderAllocationBytes limits one ffmpeg allocation to a fraction of its budget.
	DecoderAllocationBytes = DecoderMemoryBytes / 4
	// DecoderProbeBytes bounds format identification before the first sample.
	DecoderProbeBytes = 4 * MiB
	// DecoderProbeTime bounds the stream analysis window for format identification.
	DecoderProbeTime = 5 * time.Second
	// DecoderBlockSamples keeps scratch space to a quarter second of protocol PCM.
	DecoderBlockSamples = SampleRate / 4
	// DecoderMinRate is the lower bound of the native WAV input contract.
	DecoderMinRate = 8000
	// DecoderMaxRate is the upper bound of the native WAV input contract.
	DecoderMaxRate = 48000
	// DecoderMaxChannels permits native mono and stereo WAV inputs.
	DecoderMaxChannels = 2
	// DecoderMaxGain limits amplification of quantisation noise to about 24 dB.
	DecoderMaxGain = 16
	// DecoderTargetRMS targets -20 dB relative to full scale for speech.
	DecoderTargetRMS = 0.1
)
