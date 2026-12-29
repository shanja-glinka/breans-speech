package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"strings"

	"github.com/shanja-glinka/breans-speech/internal/domain"
	"github.com/shanja-glinka/breans-speech/internal/ports"
)

const usage = `breans-speech transcribe FILE [--use recording|voice_message|dictation]
  [--profile accurate|fast|small] [--language auto|ru,en] [--max-seconds N]
  [--model ID] [--variant ID] [--vocabulary PHRASE,...] [--setting model.ID.NAME=VALUE]
breans-speech models list
breans-speech models install MODEL [--variant ID] [--language CODE]
breans-speech models remove MODEL [--variant ID]
breans-speech settings explain
breans-speech doctor
breans-speech version

Every command accepts --json. Configure settings.toml and policy.toml in
BREANS_SPEECH_HOME. Development workers require allow_engine_override = true.
Exit codes are 0 success, 2 usage or settings, 3 input, 4 model or policy,
5 service or recognition, 130 cancelled.`

// Start builds the configured instance once the request is known.
type Start func(map[string]string) (ports.Instance, error)

type command struct {
	name, argument string
	request        map[string]string
	json           bool
}

func parse(args []string) (command, error) {
	var words []string
	c := command{request: make(map[string]string)}
	invalid := domain.Fail(domain.RequestInvalid)
	positional := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case positional:
			words = append(words, arg)
		case arg == "--":
			positional = true
		case arg == "--json":
			c.json = true
		case arg == "--help" || arg == "-h":
			c.name = "help"
			return c, nil
		case strings.HasPrefix(arg, "--"):
			name, value, inline := strings.Cut(arg[2:], "=")
			if !inline {
				i++
				if i >= len(args) || strings.HasPrefix(args[i], "--") {
					return c, invalid
				}
				value = args[i]
			}
			if name == "setting" {
				var ok bool
				name, value, ok = strings.Cut(value, "=")
				if !ok || !strings.HasPrefix(name, "model.") {
					return c, invalid
				}
			}
			if name == "max-seconds" {
				name = "max_seconds"
			}
			if _, exists := c.request[name]; exists {
				return c, invalid
			}
			c.request[name] = value
		default:
			words = append(words, arg)
		}
	}
	if len(words) == 0 {
		return c, invalid
	}
	c.name = words[0]
	if c.name == "models" || c.name == "settings" {
		if len(words) < 2 {
			return c, invalid
		}
		c.name += " " + words[1]
		words = words[1:]
	}
	switch c.name {
	case "transcribe", "models install", "models remove":
		if len(words) != 2 || words[1] == "" {
			return c, invalid
		}
		c.argument = words[1]
		if c.name != "transcribe" {
			for name := range c.request {
				if name != "variant" && !(name == "language" && c.name == "models install") {
					return c, invalid
				}
			}
			c.request["model"] = c.argument
		}
	case "models list", "settings explain", "doctor", "version":
		if len(words) != 1 || len(c.request) > 0 {
			return c, invalid
		}
	default:
		return c, invalid
	}
	return c, nil
}

// Run keeps diagnostics separate from the machine-readable output.
func Run(ctx context.Context, args []string, version string, out, diagnostics io.Writer, start Start) int {
	c, err := parse(args)
	if err != nil {
		return c.finish(diagnostics, err)
	}
	if c.name == "help" {
		_, err := fmt.Fprintln(out, usage)
		return c.finish(diagnostics, err)
	}
	if c.name == "version" {
		return c.finish(diagnostics, c.write(out, map[string]string{"version": version}, version))
	}
	instance, err := start(c.request)
	if err != nil {
		return c.finish(diagnostics, err)
	}
	defer instance.Close()
	if c.name == "transcribe" {
		return c.transcribe(ctx, instance, out, diagnostics)
	}
	return c.finish(diagnostics, c.execute(ctx, instance, out))
}

func (c command) report(diag io.Writer, problem *domain.Error) error {
	if c.json {
		return json.NewEncoder(diag).Encode(problem)
	}
	message := problem.Message + "\n" + problem.Action
	if problem.Code == domain.RequestInvalid {
		message += "\n" + usage
	}
	_, err := fmt.Fprintln(diag, message)
	return err
}

func (c command) finish(diag io.Writer, err error) int {
	if err == nil {
		return 0
	}
	problem := domain.Fail(domain.CodeOf(err))
	if c.report(diag, problem) != nil {
		return exitCode(domain.ServiceUnavailable)
	}
	return exitCode(problem.Code)
}

func exitCode(code domain.Code) int {
	switch code {
	case domain.Cancelled:
		return 130
	case domain.RequestInvalid, domain.SettingInvalid:
		return 2
	case domain.FileNotFound, domain.AudioUnreadable, domain.DecoderMissing, domain.PathNotAllowed:
		return 3
	case domain.ModelUnknown, domain.LanguageUnsupported, domain.ModelNotInstalled, domain.PolicyDenied, domain.PackCorrupt, domain.DiskFull, domain.DownloadFailed:
		return 4
	default:
		return 5
	}
}

func (c command) execute(ctx context.Context, instance ports.Instance, out io.Writer) error {
	switch c.name {
	case "models install":
		key, err := instance.InstallPack(ctx, instance.Options)
		if err != nil {
			return err
		}
		return c.write(out, key, "Installed "+key.Model+"/"+key.Variant)
	case "models remove":
		key := domain.Key{Model: c.argument, Variant: c.request["variant"]}
		if err := instance.RemovePack(ctx, key); err != nil {
			return err
		}
		return c.write(out, key, "Removed "+strings.TrimSuffix(key.Model+"/"+key.Variant, "/"))
	case "settings explain":
		var lines []string
		for _, v := range instance.Settings {
			lines = append(lines, fmt.Sprintf("%s = %v (%s)  %s", v.Name, v.Value, v.Source, v.Help))
		}
		return c.write(out, instance.Settings, strings.Join(lines, "\n"))
	default:
		return c.status(ctx, instance, out)
	}
}

func (c command) status(ctx context.Context, models ports.Models, out io.Writer) error {
	status, err := models.Status(ctx)
	if err != nil {
		return err
	}
	if c.name == "doctor" {
		line := fmt.Sprintf("Version %s\nReady: %t\nQueued: %d\nWorker memory: %d MiB", status.Version, status.Ready, status.Queue, status.Memory.Max)
		if !status.Ready {
			line += "\n" + domain.Fail(domain.ModelNotInstalled).Action
		}
		return c.write(out, status, line)
	}
	lines := []string{"MODEL/VARIANT  INSTALLED  ALLOWED  MEMORY  LANGUAGES"}
	for _, m := range status.Models {
		lines = append(lines, fmt.Sprintf("%s/%s  %t  %t  %d MiB  %s", m.ID, m.Variant, m.Installed, m.Allowed, m.MemoryMB, strings.Join(m.Languages, ",")))
	}
	return c.write(out, status.Models, strings.Join(lines, "\n"))
}

func (c command) write(out io.Writer, data any, human string) error {
	if c.json {
		return json.NewEncoder(out).Encode(data)
	}
	_, err := fmt.Fprintln(out, human)
	return err
}

func (c command) transcribe(ctx context.Context, instance ports.Instance, out, diag io.Writer) int {
	// Opening a FIFO for an ordinary read could block before admission.
	input, err := os.OpenFile(c.argument, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		code := domain.AudioUnreadable
		if os.IsNotExist(err) {
			code = domain.FileNotFound
		}
		return c.finish(diag, domain.Fail(code))
	}
	terminalOutput := false
	if f, ok := diag.(*os.File); ok && terminal(f) {
		terminalOutput = true
		fmt.Fprintln(f, "Transcribing...")
	}
	id, err := instance.Transcribe(ctx, input, instance.Options)
	if err != nil {
		return c.finish(diag, err)
	}
	j, err := instance.Wait(ctx, id)
	if err != nil {
		return c.finish(diag, err)
	}
	if j.Error != nil {
		if c.report(diag, j.Error) != nil {
			return exitCode(domain.ServiceUnavailable)
		}
		if err := instance.Confirm(id); err != nil {
			// The client has already received its one JSON error object.
			if c.json {
				return exitCode(domain.ServiceUnavailable)
			}
			return c.finish(diag, err)
		}
		return exitCode(j.Error.Code)
	}
	t := j.Transcript
	if t == nil {
		return c.finish(diag, domain.Fail(domain.EngineFailed))
	}
	if terminalOutput {
		fmt.Fprintf(diag, "Processed %g seconds.\n", t.ProcessedSeconds)
	}
	text := t.Text
	if t.Truncated {
		text = fmt.Sprintf("[Truncated after %g seconds by %s]\n%s", t.ProcessedSeconds, t.Limit.Source, text)
	}
	if err := c.write(out, t, text); err != nil {
		return c.finish(diag, domain.Fail(domain.ServiceUnavailable))
	}
	return c.finish(diag, instance.Confirm(id))
}
