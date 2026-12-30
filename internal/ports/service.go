package ports

import (
	"context"
	"crypto/sha256"
	"github.com/shanja-glinka/breans-speech/internal/app"
	"github.com/shanja-glinka/breans-speech/internal/domain"
	"time"
)

// Setting describes an effective value and its winning layer.
type Setting struct {
	Name   string `json:"name"`
	Type   string `json:"-"`
	Range  string `json:"-"`
	Value  any    `json:"value"`
	Source string `json:"source"`
	Help   string `json:"help"`
}

// Instance binds one service lifetime to its local settings and health checks.
type Instance struct {
	Service      *app.Service
	Options      domain.Options
	Settings     []Setting
	Pending      func() (int, error)
	ConfigDigest [sha256.Size]byte
	Diagnose     func(context.Context) []domain.Code
	Close        func()
}

// ServeConfig holds trusted process options. TCP requires a literal loopback address.
type ServeConfig struct {
	Home           string
	IdleExit       time.Duration
	TCP, TokenFile string
	InferenceOnly  bool
}
