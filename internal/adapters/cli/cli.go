package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/shanja-glinka/breans-speech/client"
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
breans-speech serve [--inference-only] [--idle-exit DURATION] [--tcp ADDRESS --token-file FILE]
breans-speech mcp [--allow-dir DIR]... [--wait DURATION]
breans-speech doctor
breans-speech stop
breans-speech version

Every command accepts --json. Configure settings.toml and policy.toml in
BREANS_SPEECH_HOME. Development workers require allow_engine_override = true.
Exit codes are 0 success, 2 usage or settings, 3 input, 4 model or policy,
5 service, recognition or doctor problems, 130 cancelled.`

// Commands wires the client and the two long-lived entry points.
type Commands struct {
	Version   string
	Home      string
	Catalogue domain.Catalogue
	Connect   func(context.Context) (*client.Client, error)
	Serve     func(context.Context, ports.ServeConfig) error
	MCP       func(context.Context, *client.Client, []string, time.Duration) error
}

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
				if name != "variant" && (name != "language" || c.name != "models install") {
					return c, invalid
				}
			}
			c.request["model"] = c.argument
		}
	case "models list", "settings explain", "doctor", "stop", "version":
		if len(words) != 1 || len(c.request) > 0 {
			return c, invalid
		}
	default:
		return c, invalid
	}
	return c, nil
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
	code := domain.CodeOf(err)
	var apiErr *client.Error
	if errors.As(err, &apiErr) {
		code = domain.Code(apiErr.Code)
	}
	problem := domain.Fail(code)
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
	case domain.ModelInvalid, domain.ModelUnknown, domain.LanguageUnsupported, domain.ModelNotInstalled, domain.PolicyDenied, domain.PackCorrupt, domain.DiskFull, domain.DownloadFailed:
		return 4
	default:
		return 5
	}
}

func (c command) write(out io.Writer, data any, human string) error {
	if c.json {
		return json.NewEncoder(out).Encode(data)
	}
	_, err := fmt.Fprintln(out, human)
	return err
}

// Run keeps diagnostics separate from the machine-readable output.
func Run(ctx context.Context, args []string, out, diag io.Writer, cmd Commands) int {
	if len(args) > 0 && (args[0] == "serve" || args[0] == "mcp") {
		return process(ctx, args, diag, cmd)
	}
	c, err := parse(args)
	if err != nil {
		return c.finish(diag, err)
	}
	switch c.name {
	case "help":
		_, err = fmt.Fprintln(out, usage)
	case "version":
		err = c.write(out, map[string]string{"version": cmd.Version}, cmd.Version)
	case "stop":
		if err = client.Stop(ctx, cmd.Home); err == nil {
			err = c.write(out, map[string]bool{"stopped": true}, "Service stopped.")
		}
	case "transcribe":
		return c.transcribe(ctx, cmd, out, diag)
	default:
		var conn *client.Client
		conn, err = cmd.Connect(ctx)
		if err == nil {
			defer conn.Close()
			if c.name == "doctor" {
				status, problems, e := conn.Doctor(ctx)
				if e != nil {
					return c.offline(out, diag, e)
				}
				return c.diagnosis(out, status, problems)
			}
			err = c.execute(ctx, conn, cmd.Catalogue, out)
		} else if c.name == "doctor" {
			return c.offline(out, diag, err)
		}
	}
	return c.finish(diag, err)
}

func process(ctx context.Context, args []string, diag io.Writer, cmd Commands) int {
	c := command{name: args[0]}
	set := flag.NewFlagSet(c.name, flag.ContinueOnError)
	set.SetOutput(io.Discard)
	set.BoolVar(&c.json, "json", false, "")
	config := ports.ServeConfig{Home: cmd.Home}
	var dirs []string
	var wait time.Duration
	if c.name == "serve" {
		set.BoolVar(&config.InferenceOnly, "inference-only", false, "")
		set.DurationVar(&config.IdleExit, "idle-exit", domain.IdleExit, "")
		set.StringVar(&config.TCP, "tcp", "", "")
		set.StringVar(&config.TokenFile, "token-file", "", "")
	} else {
		set.Func("allow-dir", "", func(dir string) error {
			if dir == "" {
				return domain.Fail(domain.RequestInvalid)
			}
			dirs = append(dirs, dir)
			return nil
		})
		set.DurationVar(&wait, "wait", domain.MCPWait, "")
	}
	if set.Parse(args[1:]) != nil || set.NArg() != 0 || wait < 0 {
		return c.finish(diag, domain.Fail(domain.RequestInvalid))
	}
	if c.name == "serve" {
		return c.finish(diag, cmd.Serve(ctx, config))
	}
	conn, err := cmd.Connect(ctx)
	if err != nil {
		return c.finish(diag, err)
	}
	defer conn.Close()
	return c.finish(diag, cmd.MCP(ctx, conn, dirs, wait))
}

func (c command) options() (client.Request, error) {
	var o client.Request
	invalid := domain.Fail(domain.SettingInvalid)
	for key, value := range c.request {
		if value == "" {
			return o, invalid
		}
		switch key {
		case "profile":
			o.Profile = value
		case "model":
			o.Model = value
		case "variant":
			o.Variant = value
		case "use":
			o.Use = value
		case "language":
			o.Languages = strings.Split(value, ",")
			if value == "auto" {
				o.Languages = []string{}
			}
		case "vocabulary":
			o.Vocabulary = strings.Split(value, ",")
		case "max_seconds":
			n, err := strconv.ParseFloat(value, 64)
			if err != nil || !(n > 0) {
				return o, invalid
			}
			o.MaxSeconds = n
		default:
			parts := strings.Split(key, ".")
			if len(parts) != 3 || parts[0] != "model" || parts[1] == "" || parts[2] == "" || c.request["model"] != "" && c.request["model"] != parts[1] || o.Model != "" && o.Model != parts[1] {
				return o, invalid
			}
			o.Model = parts[1]
			if parts[2] == "variant" {
				if c.request["variant"] != "" {
					return o, invalid
				}
				o.Variant = value
				continue
			}
			n, err := strconv.Atoi(value)
			if err != nil {
				return o, invalid
			}
			if o.Settings == nil {
				o.Settings = map[string]int{}
			}
			o.Settings[parts[2]] = n
		}
	}
	return o, nil
}

func (c command) transcribe(ctx context.Context, cmd Commands, out, diag io.Writer) int {
	opts, err := c.options()
	if err != nil {
		return c.finish(diag, err)
	}
	file, err := os.OpenFile(c.argument, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if os.IsNotExist(err) {
		return c.finish(diag, domain.Fail(domain.FileNotFound))
	}
	if err != nil {
		return c.finish(diag, domain.Fail(domain.AudioUnreadable))
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return c.finish(diag, domain.Fail(domain.AudioUnreadable))
	}
	conn, err := cmd.Connect(ctx)
	if err != nil {
		return c.finish(diag, err)
	}
	defer conn.Close()
	var progress func(client.Job)
	if f, ok := diag.(*os.File); ok && terminal(f) {
		progress = func(j client.Job) { _, _ = fmt.Fprintf(f, "%s %g seconds\n", j.State, j.ProcessedSeconds) }
	}
	job, err := conn.Transcribe(ctx, file, opts, progress)
	if err != nil && job.Error == nil {
		return c.finish(diag, err)
	}
	return c.deliver(job, out, diag, func() error { return conn.Confirm(ctx, job.ID) })
}

func (c command) deliver(j client.Job, out, diag io.Writer, confirm func() error) int {
	if j.Error != nil {
		problem := domain.Fail(domain.Code(j.Error.Code))
		if c.report(diag, problem) != nil || confirm() != nil {
			return exitCode(domain.ServiceUnavailable)
		}
		return exitCode(problem.Code)
	}
	t := j.Transcript
	if t == nil {
		return c.finish(diag, domain.Fail(domain.EngineFailed))
	}
	text := t.Text
	if t.Truncated {
		text = fmt.Sprintf("[Truncated after %g seconds by %s]\n%s", t.ProcessedSeconds, t.Limit.Source, text)
	}
	result := struct {
		*client.Transcript
		Plan *client.Plan `json:"plan"`
	}{t, j.Plan}
	if err := c.write(out, result, text); err != nil {
		return c.finish(diag, domain.Fail(domain.ServiceUnavailable))
	}
	return c.finish(diag, confirm())
}

func (c command) execute(ctx context.Context, conn *client.Client, cat domain.Catalogue, out io.Writer) error {
	switch c.name {
	case "settings explain":
		values, err := conn.Settings(ctx)
		if err != nil {
			return err
		}
		var lines []string
		for _, v := range values {
			lines = append(lines, fmt.Sprintf("%s = %v (%s)  %s", v.Name, v.Value, v.Source, v.Help))
		}
		return c.write(out, values, strings.Join(lines, "\n"))
	}
	models, err := conn.Models(ctx)
	if err != nil {
		return err
	}
	if c.name == "models list" {
		lines := []string{"MODEL/VARIANT  INSTALLED  ALLOWED  MEMORY  LANGUAGES"}
		for _, m := range models {
			lines = append(lines, fmt.Sprintf("%s/%s  %t  %t  %d MiB  %s", m.ID, m.Variant, m.Installed, m.Allowed, m.MemoryMB, strings.Join(m.Languages, ",")))
		}
		return c.write(out, models, strings.Join(lines, "\n"))
	}
	return c.changePack(ctx, conn, cat, models, out)
}

func (c command) changePack(ctx context.Context, conn *client.Client, cat domain.Catalogue, models []client.Model, out io.Writer) error {
	key := domain.Key{Model: c.argument, Variant: c.request["variant"]}
	if c.name == "models remove" {
		found := false
		for _, m := range models {
			if m.ID == key.Model && (key.Variant == "" || key.Variant == m.Variant) {
				found = true
				if err := conn.Remove(ctx, m.ID, m.Variant); err != nil {
					return err
				}
			}
		}
		if !found {
			return domain.Fail(domain.ModelUnknown)
		}
		return c.write(out, key, "Removed "+strings.TrimSuffix(key.Model+"/"+key.Variant, "/"))
	}
	opts, err := c.options()
	if err != nil {
		return err
	}
	if key.Variant == "" {
		// Explicit installation ranks all allowed variants by quality.
		eligible := make(map[domain.Key]bool)
		for _, m := range models {
			if m.Allowed {
				eligible[domain.Key{Model: m.ID, Variant: m.Variant}] = true
			}
		}
		p, err := domain.Plan(domain.Options{Model: key.Model, Languages: opts.Languages}, cat, eligible, domain.Machine{Memory: domain.Limit{Max: domain.MaxMemoryMB}}, domain.Policy{Downloads: true})
		if err != nil {
			return err
		}
		key = p.Key
	}
	if err := conn.Install(ctx, key.Model, key.Variant); err != nil {
		return err
	}
	return c.write(out, key, "Installed "+key.Model+"/"+key.Variant)
}

func (c command) diagnosis(out io.Writer, status client.Status, problems []client.Error) int {
	for i := range problems {
		p := &problems[i]
		switch domain.Code(p.Code) {
		case domain.EngineFailed:
			p.Message = "An allowed speech engine is unavailable or could not start."
			p.Action = "Install a verified worker build for this platform."
			status.Ready = false
		case domain.ModelNotInstalled:
			p.Message = "No allowed transcription pack is installed."
			for _, m := range status.Models {
				if m.Allowed {
					p.Action = "Run breans-speech models install " + m.ID + " --variant " + m.Variant + "."
					break
				}
			}
		case domain.DecoderMissing:
			p.Action = "Set ffmpeg_path to a working ffmpeg executable."
		}
	}
	lines := make([]string, 0, len(problems))
	for _, p := range problems {
		lines = append(lines, p.Message+" "+p.Action)
	}
	if len(problems) == 0 {
		lines = append(lines, "All checks passed.")
	}
	if err := c.write(out, struct {
		client.Status
		Problems []client.Error `json:"problems"`
	}{status, problems}, strings.Join(lines, "\n")); err != nil || len(problems) > 0 {
		return 5
	}
	return 0
}

func (c command) offline(out, diag io.Writer, err error) int {
	code := domain.CodeOf(err)
	var problem *client.Error
	if errors.As(err, &problem) {
		code = domain.Code(problem.Code)
	}
	if code == domain.Cancelled {
		return c.finish(diag, err)
	}
	e := domain.Fail(code)
	p := client.Error{Code: string(e.Code), Message: e.Message, Action: e.Action, Retryable: e.Retryable}
	switch code {
	case domain.ServiceUnavailable:
		p.Action = "Run breans-speech serve to see its startup diagnostic."
	case domain.HomeUnsafe:
		p.Action = "Use a home owned by the current user with mode 0700."
	case domain.SettingInvalid:
		p.Action = "Correct unknown fields or invalid limits in policy.toml, settings.toml and the environment."
	}
	return c.diagnosis(out, client.Status{}, []client.Error{p})
}

// Failure renders a startup error before command dispatch.
func Failure(args []string, out, diag io.Writer, code domain.Code) int {
	c := command{json: slices.Contains(args, "--json")}
	if parsed, err := parse(args); err == nil && parsed.name == "doctor" {
		return c.offline(out, diag, domain.Fail(code))
	}
	return c.finish(diag, domain.Fail(code))
}
