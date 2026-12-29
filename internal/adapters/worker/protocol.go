package worker

import (
	"encoding/json"
	"io"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/shanja-glinka/breans-speech/internal/domain"
)

type message struct {
	Type                              string
	ID                                json.RawMessage
	Protocol                          int
	Engine                            struct{ Name, Version string }
	MaxSeconds                        int `json:"max_seconds"`
	Languages, Capabilities, Settings []string
	Language                          *string
	Confidence, Start, End            *float64
	Text, Message                     *string
	Processed                         *float64 `json:"processed_seconds"`
	Speech                            *bool
	Code                              string
	bytes                             int
}

func (m message) validReady(engine string) bool {
	if m.Type != "ready" || m.Protocol != 1 || m.Engine.Name != engine || m.Engine.Version == "" || m.MaxSeconds <= 0 ||
		len(m.Languages) == 0 || m.Capabilities == nil || m.Settings == nil {
		return false
	}
	for _, lang := range m.Languages {
		if !domain.ValidLanguage(lang) {
			return false
		}
	}
	for _, capability := range m.Capabilities {
		switch capability {
		case "vocabulary", "language_detection", "punctuation", "timestamps", "identify":
		default:
			return false
		}
	}
	return true
}

func (m message) matches(id string) bool {
	if m.ID == nil {
		return id == "" || m.Type == "error"
	}
	var actual string
	return id != "" && json.Unmarshal(m.ID, &actual) == nil && actual == id
}

func (m message) workerError() domain.Code {
	if m.Message == nil {
		return domain.EngineFailed
	}
	switch m.Code {
	case "model_invalid", "request_invalid", "language_unsupported", "memory_limit":
		return domain.Code(m.Code)
	default:
		return domain.EngineFailed
	}
}

func (p *child) read(id string, timeout time.Duration) (message, error) {
	timer := time.AfterFunc(timeout, func() { _ = p.stop(domain.EngineFailed) })
	line, err := p.output.ReadSlice('\n')
	if !timer.Stop() || err != nil {
		return message{}, p.stop(domain.EngineFailed)
	}
	var m message
	if !utf8.Valid(line) || json.Unmarshal(line, &m) != nil || !m.matches(id) {
		return message{}, domain.Fail(domain.EngineFailed)
	}
	if m.Type == "error" {
		return message{}, domain.Fail(m.workerError())
	}
	m.bytes = len(line)
	return m, nil
}

func (p *child) header(id string, piece domain.Piece, run domain.Run) ([]byte, error) {
	if piece.PCM == nil || piece.Samples <= 0 || (piece.Samples-1)/domain.SampleRate >= p.ready.MaxSeconds ||
		len(piece.Vocabulary) > domain.MaxVocabulary || len(piece.Languages) > domain.MaxLanguages {
		return nil, domain.Fail(domain.RequestInvalid)
	}
	for _, word := range piece.Vocabulary {
		if !utf8.ValidString(word) || utf8.RuneCountInString(word) > domain.MaxPhrase {
			return nil, domain.Fail(domain.RequestInvalid)
		}
	}
	for _, lang := range piece.Languages {
		if !domain.ValidLanguage(lang) {
			return nil, domain.Fail(domain.RequestInvalid)
		}
	}
	if piece.Identify {
		if !slices.Contains(p.ready.Capabilities, "identify") || !slices.Contains(run.Capabilities, "identify") || piece.Samples > domain.IdentifySamples {
			return nil, domain.Fail(domain.EngineFailed)
		}
		data, err := json.Marshal(map[string]any{"type": "identify", "id": id, "samples": piece.Samples, "languages": append([]string{}, piece.Languages...)})
		if err != nil {
			return nil, domain.Fail(domain.RequestInvalid)
		}
		return append(data, '\n'), nil
	}
	vocab := []string{}
	if slices.Contains(p.ready.Capabilities, "vocabulary") && slices.Contains(run.Capabilities, "vocabulary") {
		vocab = append(vocab, piece.Vocabulary...)
	}
	settings := run.Settings
	if settings == nil {
		settings = map[string]int{}
	}
	line, err := json.Marshal(map[string]any{
		"type": "transcribe", "id": id, "samples": piece.Samples, "languages": append([]string{}, piece.Languages...),
		"vocabulary": vocab, "settings": settings,
	})
	if err != nil || len(line) >= domain.WorkerLineBytes {
		return nil, domain.Fail(domain.RequestInvalid)
	}
	return append(line, '\n'), nil
}

func (p *child) write(line []byte, piece domain.Piece) error {
	if _, err := p.input.Write(line); err != nil {
		return p.stop(domain.EngineFailed)
	}
	if _, err := io.CopyN(p.input, piece.PCM, int64(piece.Samples)*2); err != nil {
		return p.stop(domain.EngineFailed)
	}
	return nil
}

func (p *child) recognize(piece domain.Piece, run domain.Run) (domain.Recognition, error) {
	p.sequence++
	id := strconv.FormatUint(p.sequence, 10)
	line, err := p.header(id, piece, run)
	if err != nil {
		return domain.Recognition{}, err
	}
	// The absolute deadline also covers PCM transfer and cannot be extended
	// by a worker sending progress without completing the request.
	deadline := time.AfterFunc(p.budgets.Window(piece.Samples), func() { _ = p.stop(domain.EngineFailed) })
	defer deadline.Stop()
	// A broken worker can send an error before draining stdin. Read concurrently
	// and always join the writer before returning ownership of the PCM.
	written := make(chan error, 1)
	go func() { written <- p.write(line, piece) }()
	result, err := p.receive(id, piece)
	if err != nil {
		cause := p.stop(domain.CodeOf(err))
		<-written //nolint:errcheck // The first stop already owns the failure.
		return domain.Recognition{}, cause
	}
	timer := time.AfterFunc(p.budgets.Response, func() { _ = p.stop(domain.EngineFailed) })
	err = <-written
	if !timer.Stop() || !deadline.Stop() || err != nil {
		return domain.Recognition{}, p.stop(domain.EngineFailed)
	}
	return result, nil
}

func (p *child) receive(id string, piece domain.Piece) (domain.Recognition, error) {
	var result domain.Recognition
	duration := float64(piece.Samples) / domain.SampleRate
	var end, progress float64
	remaining := domain.WorkerResponseBytes
	for remaining > 0 {
		m, err := p.read(id, p.budgets.Response)
		if err != nil {
			return domain.Recognition{}, err
		}
		remaining -= m.bytes
		if remaining < 0 {
			break
		}
		switch m.Type {
		case "language":
			if result.Language != "" || len(result.Segments) != 0 || !p.language(m.Language, piece.Languages) ||
				m.Confidence == nil || *m.Confidence < 0 || *m.Confidence > 1 {
				return domain.Recognition{}, domain.Fail(domain.EngineFailed)
			}
			result.Language = *m.Language
		case "segment":
			if piece.Identify || m.Start == nil || m.End == nil || m.Text == nil || *m.Start < end || *m.End < *m.Start || *m.End > duration {
				return domain.Recognition{}, domain.Fail(domain.EngineFailed)
			}
			end = *m.End
			result.Segments = append(result.Segments, domain.Segment{Start: *m.Start, End: end, Text: *m.Text})
		case "progress":
			if m.Processed == nil || *m.Processed < progress || *m.Processed > duration {
				return domain.Recognition{}, domain.Fail(domain.EngineFailed)
			}
			progress = *m.Processed
			if piece.Progress != nil {
				piece.Progress(progress)
			}
		case "done":
			if m.Speech == nil || (!piece.Identify && *m.Speech != (len(result.Segments) > 0)) ||
				(piece.Identify && *m.Speech && result.Language == "") || m.Language == nil ||
				(*m.Speech || *m.Language != "") && !p.language(m.Language, piece.Languages) ||
				result.Language != "" && result.Language != *m.Language {
				return domain.Recognition{}, domain.Fail(domain.EngineFailed)
			}
			result.Language = *m.Language
			result.Speech = *m.Speech
			return result, nil
		default:
			return domain.Recognition{}, domain.Fail(domain.EngineFailed)
		}
	}
	return domain.Recognition{}, domain.Fail(domain.EngineFailed)
}

func (p *child) language(lang *string, allowed []string) bool {
	return lang != nil && slices.Contains(p.ready.Languages, *lang) && (len(allowed) == 0 || slices.Contains(allowed, *lang))
}
