package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/shanja-glinka/breans-speech/catalogue"
	"github.com/shanja-glinka/breans-speech/internal/adapters/cli"
	"github.com/shanja-glinka/breans-speech/internal/adapters/decoder"
	"github.com/shanja-glinka/breans-speech/internal/adapters/packstore"
	"github.com/shanja-glinka/breans-speech/internal/adapters/results"
	"github.com/shanja-glinka/breans-speech/internal/adapters/settings"
	"github.com/shanja-glinka/breans-speech/internal/adapters/worker"
	"github.com/shanja-glinka/breans-speech/internal/app"
	"github.com/shanja-glinka/breans-speech/internal/domain"
	"github.com/shanja-glinka/breans-speech/internal/ports"
)

var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.Run(ctx, os.Args[1:], version, os.Stdout, os.Stderr, start)
	stop()
	os.Exit(code)
}

func start(request map[string]string) (ports.Instance, error) {
	cat, err := catalogue.Load()
	if err != nil {
		return ports.Instance{}, domain.Fail(domain.PackCorrupt)
	}
	home, err := settings.Home()
	if err != nil {
		return ports.Instance{}, err
	}
	return openInstance(home, cat, request)
}

func openInstance(home string, cat domain.Catalogue, request map[string]string) (ports.Instance, error) {
	config, err := settings.Load(home, cat, request)
	if err != nil {
		return ports.Instance{}, err
	}
	store, err := results.New(home)
	if err != nil {
		return ports.Instance{}, err
	}
	packs := packstore.New(home, cat, config.App.Policy)
	supervisor := worker.New(packs, config.Idle)
	config.App.Version = version
	config.App.Results = store
	config.App.Packs = packs
	config.App.Decoder = decoder.Decoder{}
	config.App.Worker = supervisor
	service, err := app.New(config.App)
	if err != nil {
		return ports.Instance{}, err
	}
	return ports.Instance{Transcriber: service, Models: service, Options: config.Options, Settings: config.Settings,
		Close: func() { service.Close(); supervisor.Close() }}, nil
}
