package transfers

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// Модель уже подтверждённого сеанса. Версия защищает от конкурирующей
// записи, не подтверждает личность и не является токеном доступа.
func TestSessionRotation(t *testing.T) {
	var mu sync.Mutex
	version := 1
	var revoked bool
	mux := http.NewServeMux()
	mux.HandleFunc("GET /profile", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if revoked {
			w.Header().Set("WWW-Authenticate", "Bearer")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("POST /refresh", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if revoked {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Header.Get("If-Match") != fmt.Sprintf(`"%d"`, version) {
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		version++
		w.Header().Set("ETag", fmt.Sprintf(`"%d"`, version))
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /logout", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		revoked = true
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	client := srv.Client()
	client.Timeout = 3 * time.Second
	call := func(method, path, tag string) int {
		req, err := http.NewRequestWithContext(
			context.Background(),
			method,
			srv.URL+path,
			nil,
		)
		if err != nil {
			t.Error(err)
			return 0
		}
		if tag != "" {
			req.Header.Set("If-Match", tag)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Error(err)
			return 0
		}
		defer resp.Body.Close()
		if path == "/refresh" && resp.StatusCode == 204 {
			if got := resp.Header.Get("ETag"); got != `"2"` {
				t.Errorf("new version = %s", got)
			}
		}
		return resp.StatusCode
	}
	start := make(chan struct{})
	results := make(chan int, 2)
	for range 2 {
		go func() {
			<-start
			results <- call("POST", "/refresh", `"1"`)
		}()
	}
	close(start)
	counts := map[int]int{}
	for range 2 {
		counts[<-results]++
	}
	if counts[204] != 1 || counts[412] != 1 {
		t.Fatalf("rotation statuses: %v", counts)
	}
	if got := call("GET", "/profile", ""); got != 200 {
		t.Fatalf("profile before logout: %d", got)
	}
	for range 2 {
		if got := call("POST", "/logout", ""); got != 204 {
			t.Fatalf("logout: %d", got)
		}
	}
	if got := call("GET", "/profile", ""); got != 401 {
		t.Fatalf("profile after logout: %d", got)
	}
	if got := call("POST", "/refresh", `"2"`); got != 403 {
		t.Fatalf("refresh after logout: %d", got)
	}
}
