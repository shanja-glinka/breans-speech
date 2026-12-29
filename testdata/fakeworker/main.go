package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/shanja-glinka/breans-speech/catalogue"
	"github.com/shanja-glinka/breans-speech/internal/domain"
)

const window = 30

func hello(mode, engine string, describe bool) {
	if engine == "" {
		engine = "transcribe-cpp"
		for _, arg := range os.Args[1:] {
			if strings.HasPrefix(arg, "lid=") {
				engine = "tinyasr"
			}
		}
	}
	c, err := catalogue.Load()
	if err != nil {
		os.Exit(1)
	}
	for _, model := range c.Models {
		if model.Engine != engine || model.Kind == "detector" {
			continue
		}
		settings := append([]string{}, slices.Sorted(maps.Keys(model.Settings))...)
		ready := map[string]any{
			"type": "ready", "protocol": 1, "engine": map[string]string{"name": engine, "version": "test"},
			"capabilities": model.Capabilities, "settings": settings, "max_seconds": window,
		}
		if !describe {
			var langs []string
			for _, v := range model.Variants {
				langs = append(langs, v.Languages...)
			}
			ready["languages"] = slices.Compact(slices.Sorted(slices.Values(langs)))
		}
		if engine == "tinyasr" {
			ready["capabilities"] = append(model.Capabilities, "identify")
		}
		if mode == "version" {
			ready["protocol"] = 2
		}
		json.NewEncoder(os.Stdout).Encode(ready)
		return
	}
	os.Exit(2)
}

func main() {
	if len(os.Args) < 2 {
		os.Exit(2)
	}
	var mode, engine string
	if suffix, ok := strings.CutPrefix(filepath.Base(os.Args[0]), "fakeworker."); ok {
		mode, engine, _ = strings.Cut(suffix, ".")
	}
	switch os.Args[1] {
	case "describe":
		hello(mode, engine, true)
		return
	case "run":
		if len(os.Args) < 4 || os.Args[2] != "--protocol" || os.Args[3] != "1" {
			os.Exit(2)
		}
	default:
		os.Exit(2)
	}
	if mode == "loading" {
		time.Sleep(time.Minute)
	}
	if mode == "badmodel" {
		fmt.Println(`{"type":"error","code":"model_invalid","message":"invalid"}`)
		os.Exit(1)
	}
	hello(mode, engine, false)
	if mode == "blocked" {
		time.Sleep(time.Minute)
		return
	}
	in := bufio.NewReaderSize(os.Stdin, domain.WorkerLineBytes)
	for {
		line, err := in.ReadSlice('\n')
		if err == io.EOF {
			return
		}
		var r request
		if err != nil || json.Unmarshal(line, &r) != nil || (r.Type != "transcribe" && r.Type != "identify") || r.ID == "" ||
			r.Samples <= 0 || r.Samples > window*domain.SampleRate || r.Languages == nil || r.Type == "transcribe" && (r.Vocabulary == nil || r.Settings == nil) || r.Type == "identify" && (r.Vocabulary != nil || r.Settings != nil) {
			os.Exit(1)
		}
		if _, err := io.CopyN(io.Discard, in, int64(r.Samples)*2); err != nil {
			os.Exit(1)
		}
		respond(mode, r)
	}
}

type request struct {
	Type, ID              string
	Samples               int
	Languages, Vocabulary []string
	Settings              map[string]int
}

func respond(mode string, r request) {
	if r.Type == "identify" {
		fmt.Printf("{\"type\":\"language\",\"id\":%q,\"language\":\"ru\",\"confidence\":1}\n", r.ID)
		fmt.Printf("{\"type\":\"done\",\"id\":%q,\"language\":\"ru\",\"speech\":true}\n", r.ID)
		return
	}
	switch mode {
	case "progress":
		for {
			fmt.Printf(`{"type":"progress","id":%q,"processed_seconds":0}`+"\n", r.ID)
			time.Sleep(10 * time.Millisecond)
		}
	case "slow":
		time.Sleep(time.Minute)
	case "crash":
		os.Exit(1)
	case "garbage":
		fmt.Println("bad json")
		return
	case "output":
		fmt.Println(strings.Repeat("x", domain.WorkerLineBytes))
		return
	case "stderr":
		fmt.Fprintln(os.Stderr, strings.Repeat("x", domain.WorkerStderrBytes))
		time.Sleep(time.Minute)
	case "memory":
		data := make([]byte, 64*domain.MiB)
		for i := 0; i < len(data); i += os.Getpagesize() {
			data[i] = 1
		}
		time.Sleep(time.Minute)
		runtime.KeepAlive(data)
	case "exit99":
		os.Exit(99)
	case "wrongid":
		r.ID += "x"
	case "noid":
		fmt.Println(`{"type":"error","code":"language_unsupported","message":"private"}`)
		return
	case "wrongerrorid":
		r.ID += "x"
		fallthrough
	case "error":
		fmt.Printf(`{"type":"error","id":%q,"code":"language_unsupported","message":"private"}`+"\n", r.ID)
		return
	case "verify":
		if !slices.Equal(r.Vocabulary, []string{"test"}) || r.Settings["beam"] != 4 {
			os.Exit(1)
		}
	case "novocab":
		if len(r.Vocabulary) > 0 {
			os.Exit(1)
		}
	}
	lang := "en"
	if len(r.Languages) > 0 {
		lang = r.Languages[0]
	}
	seconds := float64(r.Samples) / domain.SampleRate
	fmt.Printf(`{"type":"progress","id":%q,"processed_seconds":%g}`+"\n", r.ID, seconds)
	fmt.Printf(`{"type":"segment","id":%q,"start":0,"end":%g,"text":"test speech"}`+"\n", r.ID, seconds)
	fmt.Printf(`{"type":"done","id":%q,"language":%q,"speech":true}`+"\n", r.ID, lang)
}
