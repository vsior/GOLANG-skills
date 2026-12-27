package debit

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func (a *account) handleDebit(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Amount int64 `json:"amount"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&input); err != nil || dec.Decode(new(any)) != io.EOF {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	result := a.debit(r.PathValue("key"), input.Amount)
	switch result.err {
	case nil:
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(result.after); err != nil {
			return // The debit is committed even if the response fails.
		}
	case errConflict:
		w.WriteHeader(http.StatusConflict)
	case errFunds:
		w.WriteHeader(http.StatusUnprocessableEntity)
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}

func TestHTTPReplay(t *testing.T) {
	a := account{balance: 1000, receipts: map[string]receipt{}}
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /debits/{key}", a.handleDebit)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	client := srv.Client()
	client.Timeout = 5 * time.Second

	check := func(body string, status int, want string) {
		t.Helper()
		req, err := http.NewRequestWithContext(
			context.Background(),
			http.MethodPut,
			srv.URL+"/debits/p7",
			strings.NewReader(body),
		)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(io.LimitReader(resp.Body, 1024))
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != status || strings.TrimSpace(string(data)) != want {
			t.Fatalf("unexpected response: %d %q", resp.StatusCode, data)
		}
	}
	check(`{"amount":300} {}`, http.StatusBadRequest, "")
	check(`{"amount":300}`, http.StatusOK, "700")
	check(`{"amount":300}`, http.StatusOK, "700")
	check(`{"amount":400}`, http.StatusConflict, "")
	srv.Close()
	if a.balance != 700 || len(a.receipts) != 1 {
		t.Fatalf("balance = %d, receipts = %v", a.balance, a.receipts)
	}
}
