package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"golang.org/x/sys/unix"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/shanja-glinka/breans-speech/client"
	"github.com/shanja-glinka/breans-speech/internal/adapters/cli"
	"github.com/shanja-glinka/breans-speech/internal/adapters/instance"
	"github.com/shanja-glinka/breans-speech/internal/domain"
)

func testWave(t *testing.T, dir string) string {
	t.Helper()
	n := 31 * domain.SampleRate
	b := make([]byte, 44+2*n)
	copy(b, "RIFF")
	le := binary.LittleEndian
	le.PutUint32(b[4:], uint32(len(b)-8))
	copy(b[8:], "WAVEfmt ")
	le.PutUint32(b[16:], 16)
	le.PutUint16(b[20:], 1)
	le.PutUint16(b[22:], 1)
	le.PutUint32(b[24:], domain.SampleRate)
	le.PutUint32(b[28:], 2*domain.SampleRate)
	le.PutUint16(b[32:], 2)
	le.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	le.PutUint32(b[40:], uint32(n*2))
	for i := 44; i < len(b); i += 4 {
		le.PutUint16(b[i:], 1000)
	}
	file := filepath.Join(dir, "recording.wav")
	if err := os.WriteFile(file, b, 0600); err != nil {
		t.Fatal(err)
	}
	return file
}

var weights = []byte("fixture")

func fixtureCatalogue() domain.Catalogue {
	hash := sha256.Sum256(weights)
	pin := domain.File{Asset: "model", Bytes: int64(len(weights)), SHA256: hex.EncodeToString(hash[:])}
	variant := domain.Variant{ID: "test", Languages: []string{"ru", "en"}, MemoryMB: 128, Files: []domain.File{pin}}
	lid := pin
	lid.Asset = "lid"
	detector := domain.Model{ID: "language-detector", Kind: "detector", Engine: "tinyasr", Capabilities: []string{"identify"}, Variants: []domain.Variant{{ID: "default", MemoryMB: 60, Files: []domain.File{lid}}}}
	return domain.Catalogue{Models: []domain.Model{detector, {ID: "fixture", Engine: "transcribe-cpp", Variants: []domain.Variant{variant}}}}
}

// Re-exec the actual entry points with local pins. Production has no test mode.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "mcp" && os.Getenv("SPEECH_FIXTURE") == "1" {
		os.Exit(run(context.Background()))
	}
	if len(os.Args) > 1 && os.Args[1] == "serve" && os.Getenv("SPEECH_FIXTURE") == "1" {
		home := os.Getenv("BREANS_SPEECH_HOME")
		version = os.Getenv("SPEECH_RELEASE")
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		if os.WriteFile(filepath.Join(home, "pid"), []byte(strconv.Itoa(os.Getpid())), 0600) != nil {
			os.Exit(1)
		}
		code := cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr, commands(home, os.Args[0], fixtureCatalogue()))
		stop()
		os.Exit(code)
	}
	os.Exit(m.Run())
}

func serviceHome(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../../testdata")
	if err != nil {
		t.Fatal(err)
	}
	home, err := os.MkdirTemp(root, "s")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if data, e := os.ReadFile(filepath.Join(home, "pid")); e == nil {
			pid, _ := strconv.Atoi(string(data))
			if pid > 0 && running(home) {
				_ = syscall.Kill(pid, syscall.SIGTERM)
				waitExit(t, home)
			}
		}
		if err := os.RemoveAll(home); err != nil {
			t.Error(err)
		}
	})
	exe := filepath.Join(home, "fakeworker")
	if data, err := exec.Command("go", "build", "-o", exe, "../../testdata/fakeworker").CombinedOutput(); err != nil {
		t.Fatalf("fake worker build: %s %v", data, err)
	}
	t.Setenv("BREANS_SPEECH_ENGINE_TRANSCRIBE_CPP", exe)
	t.Setenv("BREANS_SPEECH_ENGINE_TINYASR", exe)
	t.Setenv("SPEECH_FIXTURE", "1")
	// Doctor must be deterministic on machines without a system decoder.
	t.Setenv("BREANS_SPEECH_FFMPEG_PATH", "/usr/bin/true")
	t.Setenv("SPEECH_RELEASE", client.Version)
	if err := os.WriteFile(filepath.Join(home, "policy.toml"), []byte("allow_engine_override = true\nmemory_cap_mb = 512\n"), 0600); err != nil {
		t.Fatal(err)
	}
	packs := filepath.Join(home, "packs")
	if err := os.Mkdir(packs, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packs, fmt.Sprintf("%x", sha256.Sum256(weights))), weights, 0600); err != nil {
		t.Fatal(err)
	}
	return home
}

func running(home string) bool {
	f, err := instance.Lock(home, "service.lock")
	if err != nil {
		return true
	}
	f.Close()
	return false
}

func waitExit(t *testing.T, home string) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for running(home) {
		if time.Now().After(deadline) {
			t.Fatal("service survived shutdown")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func pid(t *testing.T, home string) int {
	data, err := os.ReadFile(filepath.Join(home, "pid"))
	if err != nil {
		t.Fatal(err)
	}
	id, err := strconv.Atoi(string(data))
	if err != nil || id <= 0 {
		t.Fatal("missing service PID")
	}
	return id
}

func connect(t *testing.T, o client.Options) *client.Client {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	c, err := client.Connect(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestStandalone(t *testing.T) {
	home := serviceHome(t)
	cmd := commands(home, os.Args[0], fixtureCatalogue())
	call := func(args ...string) []byte {
		t.Helper()
		var out, diag bytes.Buffer
		code := cli.Run(t.Context(), append(args, "--json"), &out, &diag, cmd)
		if code != 0 || diag.Len() != 0 || !json.Valid(out.Bytes()) {
			t.Fatalf("%s failed, exit %d: %s", args[0], code, diag.String())
		}
		return out.Bytes()
	}
	call("models", "install", "fixture")
	call("models", "list")
	call("settings", "explain")
	call("version")
	if !bytes.Contains(call("doctor"), []byte(`"ready":true`)) {
		t.Fatal("installed model unavailable")
	}
	path := testWave(t, home)
	var result struct {
		client.Transcript
		Plan *client.Plan
	}
	if err := json.Unmarshal(call("transcribe", path), &result); err != nil {
		t.Fatal(err)
	}
	if result.Plan == nil || len(result.Plan.Reasons) == 0 || !result.Speech || result.Truncated || result.DurationSeconds == nil || result.ProcessedSeconds != 31 || len(result.Models) != 1 || len(result.Segments) != 2 || result.Language != "ru" {
		t.Fatal("bad detection or coverage")
	}
	if err := json.Unmarshal(call("transcribe", path, "--max-seconds", "1.25", "--language", "en"), &result); err != nil {
		t.Fatal(err)
	}
	if !result.Truncated || result.ProcessedSeconds != 1.25 || result.Language != "en" || result.Limit.Source != "request" {
		t.Fatal("request limit missing")
	}
	synchronous(t, home, path)
	entries, err := os.ReadDir(filepath.Join(home, "results"))
	if err != nil || len(entries) != 0 {
		t.Fatal("confirmed text retained")
	}
	call("models", "remove", "fixture")
	var out, diag bytes.Buffer
	if code := cli.Run(t.Context(), []string{"doctor", "--json"}, &out, &diag, cmd); code != 5 || !bytes.Contains(out.Bytes(), []byte(`"code":"model_not_installed"`)) {
		t.Fatal("model survived removal")
	}
}

func synchronous(t *testing.T, home, path string) {
	socket, err := instance.Socket(home)
	if err != nil {
		t.Fatal(err)
	}
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	defer tr.CloseIdleConnections()
	c := &http.Client{Transport: tr, Timeout: 10 * time.Second}
	// An older client cannot change state by sending control headers on a read.
	req, err := http.NewRequestWithContext(t.Context(), "GET", "http://localhost/v1/status", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"Drain", "Doctor"} {
		req.Header.Set("Breans-"+key, "1")
	}
	response, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var status client.Status
	if err = json.NewDecoder(response.Body).Decode(&status); err != nil || status.Draining || !status.Ready {
		t.Fatal("status read changed admission", err)
	}
	for key := range response.Header {
		if strings.HasPrefix(key, "Breans-") {
			t.Fatal("unexpected service control header")
		}
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"text", "json", "verbose_json"} {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		part, _ := writer.CreateFormFile("file", "audio")
		part.Write(data)
		writer.WriteField("response_format", format)
		writer.WriteField("prompt", "hint,another")
		writer.Close()
		resp, err := c.Post("http://localhost/v1/audio/transcriptions", writer.FormDataContentType(), &body)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 || resp.Header.Get("Breans-Truncated") != "false" || resp.Header.Get("Breans-Processed-Seconds") != "31" || !bytes.Contains(b, []byte("test speech")) || (format != "text" && !json.Valid(b)) {
			t.Fatal("synchronous response", resp.StatusCode, err)
		}
	}
}

func TestRecovery(t *testing.T) {
	home := serviceHome(t)
	idle := 300 * time.Millisecond
	o := client.Options{Home: home, Executable: os.Args[0], IdleExit: &idle}
	var clients [2]*client.Client
	var errs [2]error
	var wg sync.WaitGroup
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	for i := range clients {
		wg.Go(func() { clients[i], errs[i] = client.Connect(ctx, o) })
	}
	wg.Wait()
	for i, c := range clients {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		t.Cleanup(c.Close)
	}
	socket, err := instance.Socket(home)
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(socket); err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("bad socket mode")
	}
	if err := clients[0].Install(ctx, "fixture", "test"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(testWave(t, home))
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	j, err := clients[1].Transcribe(ctx, bytes.NewReader(data), client.Request{}, func(client.Job) { calls++ })
	if err != nil || calls == 0 || j.Transcript == nil {
		t.Fatal("job", err)
	}
	if err := syscall.Kill(pid(t, home), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitExit(t, home)
	if _, err := os.Stat(socket); err != nil {
		t.Fatal("expected a stale socket")
	}
	c := connect(t, o)
	c.Close()
	time.Sleep(2 * idle)
	if !running(home) {
		t.Fatal("idle exit lost unconfirmed job")
	}
	got, err := c.Job(ctx, j.ID, 0)
	if err != nil || got.Transcript == nil || got.Transcript.Text != j.Transcript.Text {
		t.Fatal("restart lost result", err)
	}
	if err := c.Confirm(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Job(ctx, j.ID, 0); err == nil {
		t.Fatal("confirmed job retained")
	}
	time.Sleep(2 * idle)
	if !running(home) {
		t.Fatal("idle exit ignored client")
	}
	c.Close()
	waitExit(t, home)
}

func TestVersionReplacement(t *testing.T) {
	home := serviceHome(t)
	o := client.Options{Home: home, Executable: os.Args[0]}
	connect(t, o)
	first := pid(t, home)
	c := connect(t, o)
	data, err := os.ReadFile(testWave(t, home))
	if err != nil {
		t.Fatal(err)
	}
	j, err := c.Transcribe(t.Context(), bytes.NewReader(data), client.Request{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	o.Version = "1.1.0"
	o.Env = []string{"SPEECH_RELEASE=1.1.0"}
	reader := connect(t, o)
	if first != pid(t, home) {
		t.Fatal("upgraded with outstanding result")
	}
	if err := reader.Confirm(t.Context(), j.ID); err != nil {
		t.Fatal(err)
	}
	updated := connect(t, o)
	if status, err := updated.Status(t.Context()); err != nil || status.Version != o.Version || first == pid(t, home) {
		t.Fatal("older service not replaced", err)
	}
	second := pid(t, home)
	o.Version = client.Version
	connect(t, o)
	if second != pid(t, home) {
		t.Fatal("downgraded newer service")
	}
	o.Version = "2.0.0"
	_, err = client.Connect(t.Context(), o)
	expectCode(t, err, domain.VersionConflict)
}

func TestRejectPipe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pipe")
	if err := unix.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	if code := cli.Run(t.Context(), []string{"transcribe", path}, &out, &diag, cli.Commands{}); code != 3 {
		t.Fatal("expected audio_unreadable", code)
	}
}

func TestStdio(t *testing.T) {
	home := serviceHome(t)
	t.Setenv("BREANS_SPEECH_HOME", home)
	c := connect(t, client.Options{Home: home, Executable: os.Args[0]})
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	session, err := sdk.NewClient(&sdk.Implementation{Name: "fixture", Version: "1.0.0"}, nil).Connect(ctx, &sdk.CommandTransport{Command: exec.CommandContext(ctx, os.Args[0], "mcp", "--allow-dir", home, "--wait", "0")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	tools, err := session.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 3 {
		t.Fatal("missing tools", err)
	}
	call := func(name string, args map[string]any) *sdk.CallToolResult {
		t.Helper()
		res, err := session.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
		if err != nil || res.IsError || res.StructuredContent == nil || len(res.Content) == 0 {
			t.Fatal(name, "failed", err)
		}
		return res
	}
	call("speech_status", map[string]any{})
	res := call("transcribe_audio", map[string]any{"path": testWave(t, home)})
	details := res.StructuredContent.(map[string]any)
	id := details["id"].(string)
	j, err := c.Job(ctx, id, 10*time.Second)
	if err != nil || j.Transcript == nil {
		t.Fatal("MCP lost its job", err)
	}
	page := call("get_transcription", map[string]any{"id": id})
	if !bytes.Contains([]byte(page.Content[0].(*sdk.TextContent).Text), []byte("> test speech")) {
		t.Fatal("unframed text")
	}
	if err := c.Confirm(ctx, id); err != nil {
		t.Fatal(err)
	}
}
