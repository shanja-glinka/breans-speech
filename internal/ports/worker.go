package ports

import (
	"context"
	"github.com/shanja-glinka/breans-speech/internal/domain"
)

// Resolver lends verified launch assets for the duration of a callback.
type Resolver interface {
	WithAssets(context.Context, domain.Key, func(domain.Assets) error) error
}
