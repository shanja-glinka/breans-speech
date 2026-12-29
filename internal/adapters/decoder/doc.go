// Package decoder owns conversion of local recordings to normalised worker PCM.
// The caller owns the file, the effective limit and subsequent speech detection.
// Only permitted samples enter the recording, and diagnostics never include input.
// Tests here use synthetic RIFF chunks and a stand-in ffmpeg executable.
package decoder
