package transfers

import (
	"context"
	"maps"
	"math"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

const payment = `{"to":2,"cents":300}`

type request struct {
	session string
	key     string
	body    string
}

func (s *stand) post(t *testing.T, in request) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		s.gateway,
		strings.NewReader(in.body),
	)
	if err != nil {
		t.Error(err)
		return 0
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", in.key)
	req.Header.Set("X-User-ID", "2") // Gateway не должен доверять этому заголовку.
	if in.session != "" {
		req.Header.Set("Authorization", "Bearer "+in.session)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Error(err)
		return 0
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized && resp.Header.Get("WWW-Authenticate") != "Bearer" {
		t.Error("missing Bearer challenge")
	}
	return resp.StatusCode
}

func (s *stand) expect(t *testing.T, in request, want int) {
	t.Helper()
	if got := s.post(t, in); got != want {
		t.Fatalf("%+v: HTTP %d, want %d", in, got, want)
	}
}

func (s *stand) check(t *testing.T, anna int64, want map[operation]record) {
	t.Helper()
	s.account.mu.Lock()
	defer s.account.mu.Unlock()
	s.tx.mu.Lock()
	defer s.tx.mu.Unlock()
	balances := map[int64]int64{1: anna, 2: 1200 - anna}
	if !maps.Equal(s.account.balances, balances) {
		t.Errorf("balances: %v, want %v", s.account.balances, balances)
	}
	if !maps.Equal(s.account.rows, want) || !maps.Equal(s.tx.rows, want) {
		t.Errorf("account=%v transaction=%v want=%v", s.account.rows, s.tx.rows, want)
	}
}

func TestLostResponse(t *testing.T) {
	s := newStand(t)
	in := request{session: "anna", key: "p7", body: payment}
	op := operation{From: 1, Key: "p7"}
	value := transfer{To: 2, Cents: 300}
	s.account.dropNext.Store(true)
	s.expect(t, in, 502)
	s.tx.mu.Lock()
	pending := s.tx.rows[op]
	s.tx.mu.Unlock()
	if pending != (record{transfer: value}) {
		t.Fatalf("expected pending, got %+v", pending)
	}
	s.account.mu.Lock()
	committed := s.account.rows[op]
	balances := maps.Clone(s.account.balances)
	s.account.mu.Unlock()
	if committed != (record{transfer: value, status: 200}) || !maps.Equal(balances, map[int64]int64{1: 700, 2: 500}) {
		t.Fatalf("before retry: %+v, balances %v", committed, balances)
	}
	s.expect(t, request{session: "anna", key: "p7", body: `{"to":2,"cents":301}`}, 409)
	s.expect(t, in, 200)
	s.expect(t, in, 200)
	s.expect(t, request{session: "anna", key: "p7", body: `{"to":3,"cents":300}`}, 409)
	s.check(t, 700, map[operation]record{op: committed})
}

func TestGatewayRefusals(t *testing.T) {
	s := newStand(t)
	for _, session := range []string{"", "unknown", "expired"} {
		s.expect(t, request{session: session, key: "p7", body: payment}, 401)
	}
	s.expect(t, request{session: "reader", key: "p7", body: payment}, 403)
	s.expect(t, request{session: "anna", body: payment}, 400)
	s.expect(t, request{session: "anna", key: "p7", body: `{"to":1,"cents":300}`}, 400)
	for _, body := range []string{`{"from":2,"to":1,"cents":10}`, `{"to":2,"cents":0}`, payment + `{}`} {
		s.expect(t, request{session: "anna", key: "p7", body: body}, 400)
	}
	s.expect(t, request{session: "anna", key: "p7", body: payment + strings.Repeat(" ", 1024)}, 413)
	s.auth.Close()
	s.expect(t, request{session: "anna", key: "p7", body: payment}, 503)
	if n := s.calls.Load(); n != 0 {
		t.Errorf("unexpected Transaction calls: %d", n)
	}
	s.check(t, 1000, map[operation]record{})
}

func TestInvalidDestination(t *testing.T) {
	for _, missing := range []bool{true, false} {
		s := newStand(t)
		s.account.mu.Lock()
		if missing {
			delete(s.account.balances, 2)
		} else {
			s.account.balances[2] = math.MaxInt64
		}
		before := maps.Clone(s.account.balances)
		s.account.mu.Unlock()
		s.expect(t, request{session: "anna", key: "p7", body: payment}, 422)
		s.account.mu.Lock()
		if !maps.Equal(before, s.account.balances) {
			t.Errorf("balances changed from %v to %v", before, s.account.balances)
		}
		s.account.mu.Unlock()
	}
}

func TestInactiveProfiles(t *testing.T) {
	for _, id := range []int64{1, 2} {
		s := newStand(t)
		s.account.mu.Lock()
		s.account.active[id] = false
		s.account.mu.Unlock()
		s.expect(t, request{session: "anna", key: "p7", body: payment}, 422)
		s.check(t, 1000, map[operation]record{
			{From: 1, Key: "p7"}: {transfer: transfer{To: 2, Cents: 300}, status: 422},
		})
	}
}

func TestRejectedReplayAfterCredit(t *testing.T) {
	s := newStand(t)
	in := request{session: "boris", key: "p7", body: `{"to":1,"cents":300}`}
	// Transaction не знает об отказе и после пополнения снова вызовет Account.
	s.account.dropNext.Store(true)
	s.expect(t, in, 502)
	s.expect(t, request{session: "anna", key: "p7", body: payment}, 200)
	s.expect(t, in, 422)
	s.check(t, 700, map[operation]record{
		{From: 2, Key: "p7"}: {transfer: transfer{To: 1, Cents: 300}, status: 422},
		{From: 1, Key: "p7"}: {transfer: transfer{To: 2, Cents: 300}, status: 200},
	})
}

func TestConcurrentCommands(t *testing.T) {
	s := newStand(t)
	keys := []string{"a", "b", "a", "b"}
	statuses := make([]int, len(keys))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, key := range keys {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			statuses[i] = s.post(t, request{session: "anna", key: key, body: `{"to":2,"cents":700}`})
		}()
	}
	close(start)
	wg.Wait() // Все запросы ограничены по времени и завершены до чтения результатов.
	a, b := statuses[0], statuses[1]
	oneWinner := a == 200 && b == 422 || a == 422 && b == 200
	if !oneWinner || statuses[2] != a || statuses[3] != b {
		t.Fatalf("keys %v: HTTP %v", keys, statuses)
	}
	s.check(t, 300, map[operation]record{
		{From: 1, Key: "a"}: {transfer: transfer{To: 2, Cents: 700}, status: a},
		{From: 1, Key: "b"}: {transfer: transfer{To: 2, Cents: 700}, status: b},
	})
}
