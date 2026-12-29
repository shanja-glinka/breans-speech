package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shanja-glinka/breans-speech/client"
	"github.com/shanja-glinka/breans-speech/internal/adapters/privatefile"
	"github.com/shanja-glinka/breans-speech/internal/domain"
)

type upload struct {
	file    *os.File
	options domain.Options
	format  string
}

func (a *api) upload(w http.ResponseWriter, r *http.Request, openAI bool) (upload, error) {
	bad := domain.Fail(domain.RequestInvalid)
	var result upload
	if r.ContentLength > domain.BodyBytes {
		return result, bad
	}
	media, _, e := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if e != nil || media != "multipart/form-data" {
		return result, bad
	}
	r.Body = http.MaxBytesReader(w, r.Body, domain.BodyBytes)
	reader, err := r.MultipartReader()
	if err != nil {
		return result, bad
	}
	result.options = a.instance.Options.Snapshot()
	fields := make(map[string]string)
	fileKey := "audio"
	if openAI {
		fileKey = "file"
	}
	ok := false
	defer func() {
		if !ok && result.file != nil {
			result.file.Close()
		}
	}()
	for {
		part, e := reader.NextRawPart()
		if e == io.EOF {
			break
		}
		if e != nil || part.Header.Get("Content-Transfer-Encoding") != "" {
			return result, bad
		}
		name := part.FormName()
		if name == fileKey {
			if result.file != nil {
				return result, bad
			}
			result.file, err = privatefile.Open(a.home)
			if err != nil {
				return result, err
			}
			if err = copyAudio(result.file, part); err != nil {
				return result, err
			}
			continue
		}
		if _, seen := fields[name]; seen || part.FileName() != "" || !optionField(name, openAI) {
			return result, bad
		}
		data, e := io.ReadAll(io.LimitReader(part, domain.ConfigBytes+1))
		if e != nil || len(data) > domain.ConfigBytes || !utf8.Valid(data) {
			return result, bad
		}
		fields[name] = string(data)
	}
	// Multipart permits an epilogue. Count those bytes against the same budget.
	if _, e := io.Copy(io.Discard, r.Body); e != nil || result.file == nil {
		return result, bad
	}
	if openAI {
		if err = result.openAI(fields); err != nil {
			return result, err
		}
	} else if raw, exists := fields["options"]; exists {
		if err = decodeOptions([]byte(raw), &result.options); err != nil {
			return result, err
		}
	}
	if err = result.options.Validate(); err != nil {
		return result, err
	}
	ok = true
	return result, nil
}

func copyAudio(dst *os.File, src *multipart.Part) error {
	buf := make([]byte, domain.HashBlock)
	var size int64
	for {
		n, err := src.Read(buf)
		size += int64(n)
		if size > domain.UploadBytes {
			return domain.Fail(domain.RequestInvalid)
		}
		if n > 0 {
			if _, e := dst.Write(buf[:n]); e != nil {
				return domain.Fail(domain.DiskFull)
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return domain.Fail(domain.RequestInvalid)
		}
	}
}

var openAIFields = []string{"file", "model", "language", "prompt", "response_format"}

func optionField(key string, openAI bool) bool {
	if !openAI {
		return key == "options"
	}
	for _, name := range openAIFields[1:] {
		if key == name {
			return true
		}
	}
	return false
}

func (u *upload) openAI(fields map[string]string) error {
	u.format = "json"
	for name, v := range fields {
		switch name {
		case "model":
			u.options.Model = v
		case "language":
			u.options.Languages = []string{v}
			if v == "auto" {
				u.options.Languages = []string{}
			}
		case "prompt":
			u.options.Vocabulary = nil
			for _, phrase := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == '\n' || r == '\r' }) {
				if phrase = strings.TrimSpace(phrase); phrase != "" {
					u.options.Vocabulary = append(u.options.Vocabulary, phrase)
				}
			}
		case "response_format":
			if v != "json" && v != "text" && v != "verbose_json" {
				return domain.Fail(domain.RequestInvalid)
			}
			u.format = v
		}
	}
	return nil
}

// Validate member names before decoding. encoding/json otherwise accepts
// case-folded names, duplicate members and null for scalar fields.
func decodeOptions(raw []byte, o *domain.Options) error {
	bad := domain.Fail(domain.RequestInvalid)
	if !json.Valid(raw) {
		return bad
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, _ := d.Token(); tok != json.Delim('{') {
		return bad
	}
	seen := map[string]bool{}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return bad
		}
		name := key.(string)
		if seen[name] {
			return bad
		}
		seen[name] = true
		switch name {
		case "use", "profile", "model", "variant", "languages", "vocabulary", "max_seconds", "settings":
		default:
			return bad
		}
		var v json.RawMessage
		if d.Decode(&v) != nil || bytes.Equal(v, []byte("null")) {
			return bad
		}
		if name == "settings" && !validSettings(v) {
			return bad
		}
		if name == "languages" || name == "vocabulary" {
			var list []*string
			if json.Unmarshal(v, &list) != nil {
				return bad
			}
			for _, item := range list {
				if item == nil {
					return bad
				}
			}
		}
	}
	var opts client.Request
	if json.Unmarshal(raw, &opts) != nil {
		return bad
	}
	return applyOptions(o, opts, seen)
}

func applyOptions(o *domain.Options, opts client.Request, seen map[string]bool) error {
	bad := domain.Fail(domain.RequestInvalid)
	if seen["use"] {
		if opts.Use == "" {
			return bad
		}
		o.Use = opts.Use
	}
	if seen["profile"] {
		if opts.Profile == "" {
			return bad
		}
		o.Profile = opts.Profile
	}
	if seen["model"] {
		o.Model = opts.Model
	}
	if seen["variant"] {
		o.Variant = opts.Variant
	}
	if opts.Languages != nil {
		o.Languages = opts.Languages
	}
	if opts.Vocabulary != nil {
		o.Vocabulary = opts.Vocabulary
	}
	if seen["max_seconds"] {
		if opts.MaxSeconds < 1.0/domain.SampleRate {
			return bad
		}
		maxDuration := time.Duration(min(opts.MaxSeconds, domain.Longest.Seconds()) * float64(time.Second))
		if o.Max == 0 || maxDuration < o.Max {
			o.Max = maxDuration
		}
	}
	o.Settings = opts.Settings
	return nil
}

func validSettings(raw []byte) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, _ := d.Token(); t != json.Delim('{') {
		return false
	}
	seen := map[string]bool{}
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return false
		}
		key := t.(string)
		var v *int
		if seen[key] || d.Decode(&v) != nil || v == nil {
			return false
		}
		seen[key] = true
	}
	return true
}
