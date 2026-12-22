package host

import (
	"context"

	"github.com/toxice/actum/internal/a2a"
)

func (r *Real) Ask(ctx context.Context, q AskRequest) (any, error) { return a2a.Ask(ctx, client, q) }
