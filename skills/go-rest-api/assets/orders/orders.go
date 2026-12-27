package orders

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync"
)

var (
	ErrMissing   = errors.New("order not found")
	ErrShipped   = errors.New("already shipped")
	ErrForbidden = errors.New("cannot cancel")
)

type Actor struct {
	Tenant    int
	CanCancel bool
}

type Repository interface {
	Cancel(ctx context.Context, tenant, id int) error
}

type Service struct{ Repo Repository }

func (s Service) Cancel(ctx context.Context, actor Actor, id int) error {
	if !actor.CanCancel || actor.Tenant <= 0 {
		return ErrForbidden
	}
	return s.Repo.Cancel(ctx, actor.Tenant, id)
}

type Identity func(*http.Request) (Actor, bool, error)

func Handler(s Service, identify Identity) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /orders/{id}/cancellations", func(w http.ResponseWriter, r *http.Request) {
		actor, authenticated, err := identify(r)
		if err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if !authenticated {
			w.Header().Set("WWW-Authenticate", "Bearer")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		id, err := strconv.Atoi(r.PathValue("id"))
		if err != nil || id <= 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		err = s.Cancel(r.Context(), actor, id)
		switch {
		case err == nil:
			w.WriteHeader(http.StatusNoContent)
		case errors.Is(err, ErrForbidden):
			w.WriteHeader(http.StatusForbidden)
		case errors.Is(err, ErrMissing):
			w.WriteHeader(http.StatusNotFound)
		case errors.Is(err, ErrShipped):
			w.WriteHeader(http.StatusConflict)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	return mux
}

// One order with one reserved unit, for the contract tests only.
type reservation struct {
	mu              sync.Mutex
	tenant, id      int
	shipped, voided bool
	available       int
}

func (o *reservation) Cancel(ctx context.Context, tenant, id int) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if o.tenant != tenant || o.id != id {
		return ErrMissing
	}
	if o.shipped {
		return ErrShipped
	}
	if !o.voided {
		o.voided = true
		o.available++
	}
	return nil
}
