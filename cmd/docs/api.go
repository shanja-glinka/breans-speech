package main

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/shanja-glinka/breans-speech/internal/domain"
)

// The contract uses block operations and both block and single-line properties.
// Reject unsupported forms so a layout change cannot silently drop a field.
var (
	pollRange   = regexp.MustCompile(`name: wait_ms, in: query, schema: \{ type: integer, minimum: (\d+), maximum: (\d+), default: (\d+) \}`)
	operation   = regexp.MustCompile(`(?m)^    (get|post|put|delete):$`)
	success     = regexp.MustCompile(`"(2[0-9][0-9])":`)
	schemaStart = regexp.MustCompile(`(?m)^    (\w+):`)
	property    = regexp.MustCompile(`(\w+): (\{(?:[^{}]|\{[^{}]*\})*\})`)
	required    = regexp.MustCompile(`required: \[([^\]]+)\]`)
)

func apiPage(source string) (string, error) {
	var p page
	paths, schemas, ok := strings.Cut(source, "  schemas:\n")
	if !ok {
		return "", fmt.Errorf("OpenAPI component schemas missing")
	}
	p.line("# Local HTTP API\n")
	p.line("Use the private Unix socket as the service user. Optional loopback TCP requires a bearer token. Errors use the [error catalogue](ERRORS.md).\n")
	p.line("## First request\n")
	p.line("For a short instance path, start the service in one terminal and leave it running.")
	p.example("sh", `export BREANS_SPEECH_HOME="$HOME/.breans-speech"
breans-speech serve`)
	p.line("\nIn another terminal, check readiness. Use a readable WAV file and an installed model for transcription.")
	p.example("sh", `socket="$HOME/.breans-speech/service.sock"
curl --unix-socket "$socket" http://localhost/v1/status
curl --unix-socket "$socket" -F file=@note.wav -F language=en -F response_format=verbose_json http://localhost/v1/audio/transcriptions`)
	p.line("\n## Operations\n")
	p.table("Method", "Path", "Success", "Purpose")
	if err := operations(&p, paths); err != nil {
		return "", err
	}
	p.line("\n## Uploads and results\n")
	p.line("Send multipart form data. The synchronous endpoint accepts only the fields in `OpenAIRequest`. Separate prompt phrases with commas or newlines. Read `Breans-Truncated` and `Breans-Processed-Seconds` for coverage even in text mode.\n")
	limits := pollRange.FindStringSubmatch(paths)
	if limits == nil {
		return "", fmt.Errorf("OpenAPI wait_ms range missing")
	}
	p.line("For queued work send `audio` and an optional JSON `options` field. Poll the returned ID with `wait_ms` from %s to %s (default %s). Save the final job before confirming it. Unconfirmed results expire after %g minutes. Draining rejects new jobs while allowing retrieval and confirmation.", limits[1], limits[2], limits[3], domain.Retention.Minutes())
	p.example("sh", `curl --unix-socket "$socket" -F audio=@note.wav -F 'options={"languages":["en"]}' http://localhost/v1/jobs`)
	p.line("\nReplace `JOB_ID` with the returned ID. Run the confirmation only after saving a final result.")
	p.example("sh", `id=JOB_ID
curl --unix-socket "$socket" "http://localhost/v1/jobs/$id?wait_ms=1000"
curl --unix-socket "$socket" -X POST "http://localhost/v1/jobs/$id/confirm"`)
	p.line("\n## Data types\n")
	p.line("Required fields are marked in bold. Arrays list their item type.\n")
	return renderSchemas(&p, schemas)
}

func operations(p *page, paths string) error {
	var path, method, summary string
	for line := range strings.SplitSeq(paths, "\n") {
		switch {
		case strings.HasPrefix(line, "  /"):
			path = strings.TrimSuffix(strings.TrimSpace(line), ":")
		case operation.MatchString(line):
			if method != "" {
				return fmt.Errorf("missing success response for %s", method)
			}
			method = strings.ToUpper(strings.TrimSuffix(strings.TrimSpace(line), ":"))
		case strings.HasPrefix(line, "      summary: "):
			summary = strings.TrimPrefix(line, "      summary: ")
		case success.MatchString(line):
			if path == "" || method == "" || summary == "" {
				return fmt.Errorf("incomplete operation at %q", line)
			}
			p.row(method, code(path), success.FindStringSubmatch(line)[1], summary)
			method, summary = "", ""
		}
	}
	if path == "" || method != "" {
		return fmt.Errorf("incomplete OpenAPI paths")
	}
	return nil
}

func renderSchemas(p *page, schemas string) (string, error) {
	starts := schemaStart.FindAllStringSubmatchIndex(schemas, -1)
	if len(starts) == 0 {
		return "", fmt.Errorf("no OpenAPI schemas")
	}
	for i, m := range starts {
		end := len(schemas)
		if i+1 < len(starts) {
			end = starts[i+1][0]
		}
		name := schemas[m[2]:m[3]]
		header, props, ok := strings.Cut(schemas[m[1]:end], "properties:")
		if !ok {
			return "", fmt.Errorf("missing properties for %s", name)
		}
		p.line("### %s\n", name)
		p.table("Field", "Type and constraints")
		mandatory := ","
		if match := required.FindStringSubmatch(header); match != nil {
			mandatory += strings.ReplaceAll(match[1], " ", "") + ","
		}
		if strings.HasPrefix(strings.TrimSpace(header), "{") {
			props = strings.TrimSuffix(strings.TrimSpace(props), "}")
		}
		if err := fields(p, mandatory, props); err != nil {
			return "", fmt.Errorf("%s: %w", name, err)
		}
		if i+1 < len(starts) {
			p.WriteByte('\n')
		}
	}
	return p.String(), nil
}

func fields(p *page, mandatory, props string) error {
	props = strings.TrimSpace(props)
	if strings.HasPrefix(props, "{") {
		props = strings.TrimSuffix(props[1:], "}")
	}
	count := 0
	for strings.TrimSpace(props) != "" {
		props = strings.TrimSpace(props)
		match := property.FindStringSubmatch(props)
		if match == nil || !strings.HasPrefix(props, match[0]) {
			return fmt.Errorf("unsupported OpenAPI property near %q", props)
		}
		label := code(match[1])
		if strings.Contains(mandatory, ","+match[1]+",") {
			label = "**" + label + "**"
		}
		p.row(label, describe(match[2]))
		props = strings.TrimPrefix(props[len(match[0]):], ",")
		count++
	}
	if count == 0 {
		return fmt.Errorf("empty property list")
	}
	return nil
}

func describe(raw string) string {
	if raw == "{}" {
		return "any"
	}
	s := strings.TrimSpace(raw[1 : len(raw)-1])
	s = strings.NewReplacer(
		`$ref: "#/components/schemas/`, "", `"`, "", "type: ", "",
		"items: { ", "of ", "additionalProperties: { ", "values of type ", " }", "",
		"enum: ", "one of ", ", description: ", ". ", "maxItems: ", "at most ",
		"maxLength: ", "maximum length ", "exclusiveMinimum: ", "greater than ",
		"format: ", "", "default: ", "default ",
	).Replace(s)
	return strings.ReplaceAll(s, "array, of ", "array of ")
}
