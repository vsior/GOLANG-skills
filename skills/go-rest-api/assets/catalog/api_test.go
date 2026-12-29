package catalog

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func request(h http.Handler, method, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/items/7", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json; charset=utf-8")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestLifecycle(t *testing.T) {
	h := NewHandler()
	call := func(method, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := request(h, method, body)
		if w.Code != status {
			t.Fatalf("%s: got %d %s, want %d", method, w.Code, w.Body, status)
		}
		return w
	}
	const zero = `{"stock":0}`
	w := call("PUT", zero, 201)
	if got := w.Header().Get("Location"); got != "/items/7" {
		t.Fatal(got)
	}
	call("PUT", zero, 200)
	for body, status := range map[string]int{
		`{"stock":-1}`:            422,
		`{}`:                      422,
		`{"stock":null}`:          422,
		`{"stock":3,"id":1}`:      400,
		`{"stock":3} {}`:          400,
		`{"stock":3`:              400,
		strings.Repeat(" ", 1025): 413,
	} {
		call("PUT", body, status)
	}
	checkStock := func(want int) {
		t.Helper()
		got := map[string]int{}
		w := call("GET", "", 200)
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		stock, ok := got["stock"]
		if !ok || stock != want || got["id"] != 7 {
			t.Fatal(got)
		}
	}
	checkStock(0)
	call("PUT", `{"stock":3}`, 200)
	checkStock(3)
	if call("DELETE", "", 204).Body.Len() != 0 {
		t.Fatal("unexpected body")
	}
	call("DELETE", "", 404)
	call("GET", "", 404)
}

func TestReplyRejectsUnexpectedType(t *testing.T) {
	w := httptest.NewRecorder()
	w.Header().Set("Location", "/items/7")
	reply(w, http.StatusOK, struct{ Stock int }{Stock: 1})
	if w.Code != http.StatusInternalServerError || w.Header().Get("Location") != "" {
		t.Fatalf("got %d with Location %q", w.Code, w.Header().Get("Location"))
	}
	var body map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body["code"] != "internal" {
		t.Fatalf("body %q: %v", w.Body, err)
	}
}

func TestConcurrentPut(t *testing.T) {
	h := NewHandler()
	results := make(chan int, 16)
	for range cap(results) {
		go func() { results <- request(h, "PUT", `{"stock":2}`).Code }()
	}
	var created int
	for range cap(results) {
		switch status := <-results; status {
		case http.StatusCreated:
			created++
		case http.StatusOK:
		default:
			t.Errorf("unexpected status: %d", status)
		}
	}
	if created != 1 {
		t.Fatalf("created %d times", created)
	}
}
