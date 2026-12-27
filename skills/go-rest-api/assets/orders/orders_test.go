package orders

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func cancelOrder(h http.Handler) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/orders/42/cancellations", nil))
	return w
}

func TestAccess(t *testing.T) {
	for _, tc := range []struct {
		name    string
		actor   Actor
		failure error
		status  int
	}{
		{name: "anonymous", status: 401},
		{name: "identity unavailable", failure: errors.New("offline"), status: 503},
		{name: "reader", actor: Actor{Tenant: 7}, status: 403},
		{name: "other tenant", actor: Actor{Tenant: 8, CanCancel: true}, status: 404},
		{name: "shipped", actor: Actor{Tenant: 7, CanCancel: true}, status: 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := &reservation{tenant: 7, id: 42, shipped: tc.status == 409}
			h := Handler(Service{Repo: o}, func(*http.Request) (Actor, bool, error) {
				return tc.actor, tc.actor.Tenant > 0, tc.failure
			})
			w := cancelOrder(h)
			if w.Code != tc.status || o.available != 0 || o.voided {
				t.Fatalf("status=%d released=%d", w.Code, o.available)
			}
			if w.Code == 401 && w.Header().Get("WWW-Authenticate") != "Bearer" {
				t.Fatal("missing challenge")
			}
		})
	}
}

func TestConcurrentCancellation(t *testing.T) {
	o := &reservation{tenant: 7, id: 42}
	h := Handler(Service{Repo: o}, func(*http.Request) (Actor, bool, error) {
		return Actor{Tenant: 7, CanCancel: true}, true, nil
	})
	results := make(chan int, 2)
	for range 2 {
		go func() { results <- cancelOrder(h).Code }()
	}
	for range 2 {
		if code := <-results; code != 204 {
			t.Errorf("status=%d", code)
		}
	}
	if !o.voided || o.available != 1 {
		t.Fatal("expected exactly one release")
	}
}

func TestMinimum(t *testing.T) {
	failed := errors.New("last page failed")
	for _, lastErr := range []error{nil, failed} {
		load := func(_ context.Context, cursor string) ([]int64, string, error) {
			switch cursor {
			case "":
				return []int64{9}, "middle", nil
			case "middle":
				return []int64{}, "last", nil
			default:
				return []int64{0}, "", lastErr
			}
		}
		n, found, err := Minimum(context.Background(), load)
		if n != 0 || found != (lastErr == nil) || !errors.Is(err, lastErr) {
			t.Fatal(n, found, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := Minimum(ctx, func(context.Context, string) ([]int64, string, error) {
		t.Fatal("unexpected read")
		return []int64{}, "", nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
