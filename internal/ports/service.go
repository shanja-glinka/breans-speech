package ports

import (
	"context"
	"github.com/shanja-glinka/breans-speech/internal/app"
	"github.com/shanja-glinka/breans-speech/internal/domain"
	"os"
)

// Transcriber lets a synchronous client confirm only after successful delivery.
type Transcriber interface {
	Transcribe(context.Context, *os.File, domain.Options) (string, error)
	Wait(context.Context, string) (domain.Job, error)
	Confirm(string) error
}

// Models exposes the inventory and the two pack transactions.
type Models interface {
	Status(context.Context) (app.Status, error)
	InstallPack(context.Context, domain.Options) (domain.Key, error)
	RemovePack(context.Context, domain.Key) error
}

// Setting describes an effective value and its winning layer.
type Setting struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Range  string `json:"range,omitempty"`
	Value  any    `json:"value"`
	Source string `json:"source"`
	Help   string `json:"help"`
}

// Instance provides a client with one configured service lifetime.
type Instance struct {
	Transcriber
	Models
	Options  domain.Options
	Settings []Setting
	Close    func()
}
