package domain_test

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/shanja-glinka/breans-speech/catalogue"
	"github.com/shanja-glinka/breans-speech/internal/domain"
)

func TestEngineSchema(t *testing.T) {
	data, err := os.ReadFile("../../catalogue/engines.json")
	if err != nil {
		t.Fatal(err)
	}
	var entries []domain.Engine
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&entries); err != nil || entries == nil {
		t.Fatal("engines must be an array", err)
	}
	c, err := catalogue.Load()
	if err != nil || !reflect.DeepEqual(entries, c.Engines) {
		t.Fatal("engine pins missing from build", err)
	}
	for _, e := range entries {
		sum, err := hex.DecodeString(e.File.SHA256)
		if err != nil || len(sum) != 32 || e.Name == "" || e.Protocol != 1 || e.Platform == "" || e.Revision == "" || e.Source == "" || e.License == "" || len(e.Formats) == 0 || e.Build == "" || e.File.Bytes <= 0 || e.File.URL == "" {
			t.Fatal("invalid engine pin")
		}
	}
	if _, err := domain.Plan(domain.Options{Model: "language-detector"}, c, nil, domain.Machine{Memory: domain.Limit{Max: 1024}}, domain.Policy{Downloads: true}); domain.CodeOf(err) != domain.ModelUnknown {
		t.Fatal("offered detector for transcription")
	}
}
