package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/shanja-glinka/breans-speech/catalogue"
	"github.com/shanja-glinka/breans-speech/client"
	"github.com/shanja-glinka/breans-speech/internal/adapters/cli"
	"github.com/shanja-glinka/breans-speech/internal/adapters/decoder"
	"github.com/shanja-glinka/breans-speech/internal/adapters/httpapi"
	"github.com/shanja-glinka/breans-speech/internal/adapters/instance"
	"github.com/shanja-glinka/breans-speech/internal/adapters/mcp"
	"github.com/shanja-glinka/breans-speech/internal/adapters/packstore"
	"github.com/shanja-glinka/breans-speech/internal/adapters/results"
	"github.com/shanja-glinka/breans-speech/internal/adapters/settings"
	"github.com/shanja-glinka/breans-speech/internal/adapters/worker"
	"github.com/shanja-glinka/breans-speech/internal/app"
	"github.com/shanja-glinka/breans-speech/internal/domain"
	"github.com/shanja-glinka/breans-speech/internal/ports"
)

var version = client.Version

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx)
	stop()
	os.Exit(code)
}

func run(ctx context.Context) int {
	cat, err := catalogue.Load()
	if err != nil {
		return cli.Failure(os.Args[1:], os.Stdout, os.Stderr, domain.PackCorrupt)
	}
	home, err := instance.Home("")
	if err != nil {
		return cli.Failure(os.Args[1:], os.Stdout, os.Stderr, domain.CodeOf(err))
	}
	exe, err := os.Executable()
	if err != nil {
		return cli.Failure(os.Args[1:], os.Stdout, os.Stderr, domain.ServiceUnavailable)
	}
	return cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr, commands(home, exe, cat))
}

func commands(home, exe string, cat domain.Catalogue) cli.Commands {
	return cli.Commands{Home: home, Version: version, Catalogue: cat,
		Connect: func(ctx context.Context) (*client.Client, error) {
			return client.Connect(ctx, client.Options{Executable: exe, Home: home, Version: version})
		},
		Serve: func(ctx context.Context, c ports.ServeConfig) error {
			return httpapi.Serve(ctx, c, func() (ports.Instance, error) { return openInstance(home, cat) })
		}, MCP: mcp.Run}
}

func openInstance(home string, cat domain.Catalogue) (ports.Instance, error) {
	config, err := settings.Load(home, cat, nil)
	if err != nil {
		return ports.Instance{}, err
	}
	store, err := results.New(home)
	if err != nil {
		return ports.Instance{}, err
	}
	packs := packstore.New(home, cat, config.App.Policy)
	supervisors := make([]*worker.Supervisor, config.WorkerCount)
	for i := range supervisors {
		supervisors[i] = worker.New(packs, config.Idle)
		config.App.Workers = append(config.App.Workers, supervisors[i])
	}
	config.App.Version = version
	config.App.Results = store
	config.App.Packs = packs
	config.App.Decoder = decoder.Decoder{Home: home, FFmpeg: config.FFmpeg}

	service, err := app.New(config.App)
	if err != nil {
		return ports.Instance{}, err
	}
	return ports.Instance{Service: service, Options: config.Options, Settings: config.Settings, Pending: store.Pending, ConfigDigest: config.Digest,
		Diagnose: service.Diagnose,
		Close: func() {
			service.Close()
			for _, supervisor := range supervisors {
				_ = supervisor.Close()
			}
		}}, nil
}
