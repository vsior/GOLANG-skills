package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const (
	collection = "/runners/7/results"
	report     = "/runners/7/records?season=2026"
	fast       = `{"season":2026,"seconds":1480}`
)

type client struct {
	*testing.T
	http.Handler
}

func (c client) call(method, path, body string, status int) *httptest.ResponseRecorder {
	c.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	w := httptest.NewRecorder()
	c.ServeHTTP(w, r)
	if w.Code != status || (status == 204 && w.Body.Len() != 0) {
		c.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
	}
	return w
}

func (c client) get(path string, dst any) {
	c.Helper()
	w := c.call("GET", path, "", 200)
	if err := json.Unmarshal(w.Body.Bytes(), dst); err != nil {
		c.Fatal(err)
	}
}

func (c client) create(body string) string {
	c.Helper()
	w := c.call("POST", collection, body, 201)
	loc := w.Header().Get("Location")
	var row result
	c.get(loc, &row)
	if row.ID <= 0 || loc != collection+"/"+strconv.Itoa(row.ID) || row.Runner != 7 {
		c.Fatal(loc, row)
	}
	return loc
}

func (c client) check(personal, seasonal string) {
	c.Helper()
	var got map[string]json.RawMessage
	c.get(report, &got)
	if string(got["personal_seconds"]) != personal || string(got["season_seconds"]) != seasonal {
		c.Fatal(string(got["personal_seconds"]), string(got["season_seconds"]))
	}
}

func TestDeleteRecord(t *testing.T) {
	c := client{T: t, Handler: routes(newHistory(), localEditor)}
	c.check("null", "null")
	old := c.create(`{"season":2025,"seconds":1450}`)
	slow := c.create(`{"season":2026,"seconds":1500}`)
	best := c.create(fast)
	var rows []result
	c.get(collection+"?season=2026", &rows)
	if len(rows) != 2 || rows[0].Seconds != 1500 || rows[1].Seconds != 1480 {
		t.Fatal(rows)
	}
	c.check("1450", "1480")
	c.call("DELETE", best, "", 204)
	c.check("1450", "1500")
	c.call("GET", best, "", 404)
	c.call("DELETE", best, "", 404)
	c.call("PUT", best, fast, 404)
	c.get(collection, &rows)
	if len(rows) != 2 || rows[0].Seconds != 1450 || rows[1].Seconds != 1500 {
		t.Fatal(rows)
	}
	c.call("DELETE", slow, "", 204)
	c.check("1450", "null")
	c.call("DELETE", old, "", 204)
	c.check("null", "null")
}

func TestReplaceAndTie(t *testing.T) {
	c := client{T: t, Handler: routes(newHistory(), localEditor)}
	a := c.create(fast)
	b := c.create(fast)
	c.call("DELETE", a, "", 204)
	c.check("1480", "1480")
	for range 2 {
		c.call("PUT", b, `{"season":2025,"seconds":1470}`, 200)
		c.check("1470", "null")
	}
	var rows []result
	c.get(collection+"?season=2025", &rows)
	if len(rows) != 1 || rows[0].Seconds != 1470 {
		t.Fatal(rows)
	}
}

func TestAccess(t *testing.T) {
	h := newHistory()
	c := client{T: t, Handler: routes(h, localEditor)}
	loc := c.create(fast)
	other, _ := h.save(result{Runner: 8, input: input{Season: 2026, Seconds: 1}})
	foreign := collection + "/" + strconv.Itoa(other.ID)
	c.call("GET", "/runners/8/results", "", 403)
	c.call("GET", "/runners/8/records?season=2026", "", 403)
	c.call("GET", foreign, "", 404)
	c.call("PUT", foreign, fast, 404)
	c.call("DELETE", foreign, "", 404)
	if row, ok := h.lookup(8, other.ID, false); !ok || row != other {
		t.Fatal(row)
	}
	c.Handler = routes(h, func(*http.Request) (actor, bool) { return actor{runner: 7}, true })
	c.check("1480", "1480")
	c.call("HEAD", loc, "", 200)
	c.call("POST", collection, fast, 403)
	c.call("PUT", loc, `{"season":2025,"seconds":1}`, 403)
	c.call("DELETE", loc, "", 403)
	c.Handler = routes(h, func(*http.Request) (actor, bool) { return actor{}, false })
	if c.call("DELETE", loc, "", 401).Header().Get("WWW-Authenticate") == "" {
		t.Fatal("missing challenge")
	}
	c.Handler = routes(h, localEditor)
	c.check("1480", "1480")
	var rows []result
	c.get(collection, &rows)
	if len(rows) != 1 || rows[0].Runner != 7 {
		t.Fatal(rows)
	}
}

func TestInvalidRequests(t *testing.T) {
	c := client{T: t, Handler: routes(newHistory(), localEditor)}
	for _, body := range []string{"null", "{", fast + " {}", `{"runner_id":7}`, `{"id":1}`} {
		c.call("POST", collection, body, 400)
	}
	c.call("POST", collection, "", 415)
	c.call("POST", collection, fast+strings.Repeat(" ", 4096), 413)
	c.call("POST", collection, `{"season":2026,"seconds":0}`, 422)
	c.call("GET", "/runners/7/records", "", 400)
	for _, suffix := range []string{"/0", "?season=2026&season=2025", "?season=", "?other=1", "?season=2101"} {
		c.call("GET", collection+suffix, "", 400)
	}
	if !strings.Contains(c.call("PATCH", collection, "", 405).Header().Get("Allow"), "POST") {
		t.Fatal("missing POST")
	}
	var rows []result
	c.get(collection, &rows)
	if rows == nil || len(rows) != 0 {
		t.Fatal("expected []")
	}
	loc := c.create(fast)
	c.call("PUT", loc, `{"seconds":1}`, 422)
	c.check("1480", "1480")
}

func TestSummary(t *testing.T) {
	rows := []result{
		{input: input{Season: 2026, Seconds: 1500}},
		{input: input{Season: 2026, Seconds: 1480}},
		{input: input{Season: 2025, Seconds: 1450}},
	}
	before := slices.Clone(rows)
	best := summary(rows, 2026)
	if best.Personal == nil || *best.Personal != 1450 {
		t.Fatal("wrong personal record")
	}
	if best.Seasonal == nil || *best.Seasonal != 1480 {
		t.Fatal("wrong season record")
	}
	if !slices.Equal(rows, before) {
		t.Fatal("summary modified input")
	}
}

func TestReplyRejectsUnexpectedType(t *testing.T) {
	w := httptest.NewRecorder()
	w.Header().Set("Location", "/runners/7/results/1")
	var unexpected *result
	reply(w, http.StatusOK, unexpected)
	if w.Code != http.StatusInternalServerError || w.Header().Get("Location") != "" {
		t.Fatalf("got %d with Location %q", w.Code, w.Header().Get("Location"))
	}
	var body map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body["code"] != "internal" {
		t.Fatalf("body %q: %v", w.Body, err)
	}
}

func TestConcurrentCreate(t *testing.T) {
	h := newHistory()
	var wg sync.WaitGroup
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h.save(result{Runner: 7, input: input{Season: 2026, Seconds: 1500}})
			h.snapshot(7, 0)
		}()
	}
	wg.Wait()
	if n := len(h.snapshot(7, 0)); n != 32 {
		t.Fatalf("got %d results, want 32", n)
	}
}
