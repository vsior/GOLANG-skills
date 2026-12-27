package transfers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"mime"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type transfer struct {
	To    int64 `json:"to"`
	Cents int64 `json:"cents"`
}

type operation struct {
	From int64  `json:"from"`
	Key  string `json:"key"`
}

type command struct {
	operation
	transfer
}

type record struct {
	transfer
	status int // 0: pending, 200: completed, 422: rejected
}

// В каждом сервисе свой журнал в памяти. Mutex заменяет локальную транзакцию
// только в одном процессе: нет восстановления после перезапуска и общей БД реплик.
type journal struct {
	mu   sync.Mutex
	rows map[operation]record
}

func (j *journal) begin(c command) int {
	j.mu.Lock()
	defer j.mu.Unlock()
	if old, ok := j.rows[c.operation]; ok {
		if old.transfer != c.transfer {
			return http.StatusConflict
		}
		return old.status
	}
	j.rows[c.operation] = record{transfer: c.transfer}
	return 0
}

type account struct {
	journal
	active   map[int64]bool
	balances map[int64]int64
	dropNext atomic.Bool
}

func (a *account) apply(c command) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	if old, ok := a.rows[c.operation]; ok {
		if old.transfer != c.transfer {
			return http.StatusConflict
		}
		return old.status
	}

	// Один счёт на профиль, одна валюта. Отказ тоже окончательный.
	status := http.StatusUnprocessableEntity
	src, srcOK := a.balances[c.From]
	dst, dstOK := a.balances[c.To]
	active := a.active[c.From] && a.active[c.To]
	valid := c.From != c.To && c.Cents > 0
	available := srcOK && dstOK && active
	fits := valid && src >= c.Cents && dst <= math.MaxInt64-c.Cents
	if available && fits {
		a.balances[c.From] -= c.Cents
		a.balances[c.To] += c.Cents
		status = http.StatusOK
	}
	a.rows[c.operation] = record{transfer: c.transfer, status: status}
	return status
}

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	err = dec.Decode(dst)
	if err == nil {
		err = dec.Decode(new(any))
		if err == io.EOF {
			return true
		}
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
	} else {
		w.WriteHeader(http.StatusBadRequest)
	}
	return false
}

// Внутренние обработчики доверяют друг другу только на тестовом стенде.
// Вне него нужны проверка вызывающего сервиса и защита переданного субъекта.
func send(ctx context.Context, url string, c command) int {
	body, err := json.Marshal(c)
	if err != nil {
		return http.StatusInternalServerError
	}
	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		url,
		bytes.NewReader(body),
	)
	if err != nil {
		return http.StatusInternalServerError
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if errors.Is(err, context.DeadlineExceeded) {
		return http.StatusGatewayTimeout
	}
	if err != nil {
		return http.StatusBadGateway
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

// Фиксированные серверные часы и тестовые сеансы вместо выдачи токенов.
func auth(w http.ResponseWriter, r *http.Request) {
	now := time.Unix(1000, 0)
	type session struct {
		subject int64
		expires time.Time
		denied  bool
	}
	sessions := map[string]session{
		"Bearer anna":    {subject: 1, expires: now.Add(time.Hour)},
		"Bearer boris":   {subject: 2, expires: now.Add(time.Hour)},
		"Bearer expired": {subject: 1, expires: now},
		"Bearer reader":  {subject: 1, expires: now.Add(time.Hour), denied: true},
	}
	s, ok := sessions[r.Header.Get("Authorization")]
	if !ok || !now.Before(s.expires) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if s.denied {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(s.subject); err != nil {
		return
	}
}

func identify(ctx context.Context, url, authorization string) (int64, int) {
	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodGet,
		url,
		nil,
	)
	if err != nil {
		return 0, http.StatusInternalServerError
	}
	req.Header.Set("Authorization", authorization)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, http.StatusServiceUnavailable
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return 0, resp.StatusCode
	case http.StatusOK:
		var id int64
		body, err := io.ReadAll(io.LimitReader(resp.Body, 65))
		if err != nil || len(body) > 64 {
			return 0, http.StatusServiceUnavailable
		}
		if err := json.Unmarshal(body, &id); err == nil && id > 0 {
			return id, http.StatusOK
		}
	}
	return 0, http.StatusServiceUnavailable
}

type stand struct {
	gateway string
	auth    *httptest.Server
	tx      journal
	account account
	calls   atomic.Int64
}

func newStand(t *testing.T) *stand {
	t.Helper()
	serve := func(pattern string, handle http.HandlerFunc) *httptest.Server {
		mux := http.NewServeMux()
		mux.HandleFunc(pattern, handle)
		s := httptest.NewServer(mux)
		t.Cleanup(s.Close)
		return s
	}
	s := &stand{auth: serve("GET /session", auth)}
	s.tx.rows = make(map[operation]record)
	s.account.rows = make(map[operation]record)
	s.account.active = map[int64]bool{1: true, 2: true}
	s.account.balances = map[int64]int64{1: 1000, 2: 200}

	account := serve("POST /apply", func(w http.ResponseWriter, r *http.Request) {
		var c command
		if !decode(w, r, &c) {
			return
		}
		status := s.account.apply(c)
		if s.account.dropNext.Swap(false) {
			panic(http.ErrAbortHandler) // Разрыв соединения строго после фиксации.
		}
		w.WriteHeader(status)
	})

	tx := serve("POST /commands", func(w http.ResponseWriter, r *http.Request) {
		s.calls.Add(1)
		var c command
		if !decode(w, r, &c) {
			return
		}
		if status := s.tx.begin(c); status != 0 {
			w.WriteHeader(status)
			return
		}
		// Вместо очереди и фоновой сверки клиент повторяет pending с тем же ключом.
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		status := send(ctx, account.URL+"/apply", c)
		if status == http.StatusOK || status == http.StatusUnprocessableEntity {
			s.tx.mu.Lock()
			s.tx.rows[c.operation] = record{transfer: c.transfer, status: status}
			s.tx.mu.Unlock()
		}
		w.WriteHeader(status)
	})

	gateway := serve("POST /transfers", func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Idempotency-Key")
		if key == "" || len(r.Header.Values("Idempotency-Key")) != 1 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var in transfer
		if !decode(w, r, &in) {
			return
		}
		if in.To <= 0 || in.Cents <= 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
		defer cancel()
		from, status := identify(ctx, s.auth.URL+"/session", r.Header.Get("Authorization"))
		if status == http.StatusUnauthorized {
			w.Header().Set("WWW-Authenticate", "Bearer")
		}
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		if from == in.To {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		c := command{operation: operation{From: from, Key: key}, transfer: in}
		w.WriteHeader(send(ctx, tx.URL+"/commands", c))
	})
	s.gateway = gateway.URL + "/transfers"
	return s
}
