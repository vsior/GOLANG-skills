package orders

import (
	"context"
	"errors"
)

// Page returns amounts in cents and an opaque cursor; empty means end.
type Page func(context.Context, string) ([]int64, string, error)

func Minimum(ctx context.Context, load Page) (int64, bool, error) {
	var cursor string
	var best int64
	var found bool
	for {
		if err := ctx.Err(); err != nil {
			return 0, false, err
		}
		values, next, err := load(ctx, cursor)
		if err != nil {
			return 0, false, err
		}
		for _, n := range values {
			if !found || n < best {
				best, found = n, true
			}
		}
		if next == "" {
			return best, found, nil
		}
		if cursor == next {
			return 0, false, errors.New("cursor did not advance")
		}
		cursor = next
	}
}
