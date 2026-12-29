# 3. transcribe.cpp for GigaAM

Status: accepted, 29 December 2026.

## Context

GigaAM also runs on sherpa-onnx. Its accuracy is the same, and it is faster on short recordings. Without cutting the audio at silences, its memory grew with the length of the recording to several gigabytes.

## Decision

GigaAM runs on transcribe.cpp in 8-bit form.

## Consequences

Five minutes of speech need about 140 MB besides the model file. On a Mac the GPU is used. On a plain CPU it is slower than sherpa-onnx.
