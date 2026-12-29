package main

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"sort"
	"strconv"
)

type actor struct {
	runner int
	edit   bool
}

type identity func(*http.Request) (actor, bool)
type endpoint func(http.ResponseWriter, *http.Request, int)

func routes(h *history, identify identity) http.Handler {
	mux := http.NewServeMux()
	register := func(pattern string, next endpoint) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			a, ok := identify(r)
			if !ok {
				w.Header().Set("WWW-Authenticate", `Bearer realm="results"`)
				fail(w, 401, "unauthorized")
				return
			}
			runner, valid := positiveID(r.PathValue("runner"))
			if !valid {
				fail(w, 400, "invalid_runner")
				return
			}
			read := r.Method == http.MethodGet || r.Method == http.MethodHead
			if a.runner != runner || (!read && !a.edit) {
				fail(w, 403, "forbidden")
				return
			}
			next(w, r, a.runner)
		})
	}
	const list = "/runners/{runner}/results"
	const item = list + "/{id}"
	register("GET "+list, h.list)
	register("GET /runners/{runner}/records", h.records)
	for _, pattern := range []string{"POST " + list, "GET " + item, "PUT " + item, "DELETE " + item} {
		register(pattern, h.item)
	}
	return mux
}

func positiveID(raw string) (int, bool) {
	n, err := strconv.Atoi(raw)
	return n, err == nil && n > 0 && strconv.Itoa(n) == raw
}

func seasonFilter(r *http.Request) (int, bool) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q) > 1 {
		return 0, false
	}
	if len(q) == 0 {
		return 0, true
	}
	year, err := strconv.Atoi(q.Get("season"))
	return year, err == nil && len(q["season"]) == 1 && validSeason(year)
}

func (h *history) list(w http.ResponseWriter, r *http.Request, runner int) {
	season, ok := seasonFilter(r)
	if !ok {
		fail(w, 400, "invalid_query")
		return
	}
	rows := h.snapshot(runner, season)
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	reply(w, 200, rows)
}

func (h *history) records(w http.ResponseWriter, r *http.Request, runner int) {
	season, ok := seasonFilter(r)
	if !ok || season == 0 {
		fail(w, 400, "invalid_season")
		return
	}
	reply(w, 200, summary(h.snapshot(runner, 0), season))
}

func (h *history) item(w http.ResponseWriter, r *http.Request, runner int) {
	var id int
	if r.Method != http.MethodPost {
		var valid bool
		id, valid = positiveID(r.PathValue("id"))
		if !valid {
			fail(w, 400, "invalid_id")
			return
		}
	}
	if r.Method == http.MethodPost || r.Method == http.MethodPut {
		in := readInput(w, r)
		if in == nil {
			return
		}
		row, ok := h.save(result{ID: id, Runner: runner, input: *in})
		if !ok {
			fail(w, 404, "not_found")
			return
		}
		if id == 0 {
			w.Header().Set("Location", r.URL.EscapedPath()+"/"+strconv.Itoa(row.ID))
			reply(w, 201, row)
			return
		}
		reply(w, 200, row)
		return
	}
	remove := r.Method == http.MethodDelete
	row, ok := h.lookup(runner, id, remove)
	if !ok {
		fail(w, 404, "not_found")
		return
	}
	if remove {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	reply(w, 200, row)
}

func readInput(w http.ResponseWriter, r *http.Request) *input {
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "application/json" {
		fail(w, 415, "expected_json")
		return nil
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	var in *input
	err = dec.Decode(&in)
	if err == nil && in != nil {
		err = dec.Decode(new(json.RawMessage))
		if err == io.EOF {
			if !in.valid() {
				fail(w, 422, "invalid_result")
				return nil
			}
			return in
		}
	}
	var limit *http.MaxBytesError
	if errors.As(err, &limit) {
		fail(w, 413, "body_too_large")
	} else {
		fail(w, 400, "invalid_json")
	}
	return nil
}

func fail(w http.ResponseWriter, status int, code string) {
	reply(w, status, map[string]string{"code": code})
}

func validResponse(value any) bool {
	switch v := value.(type) {
	case result, records:
		return true
	case []result:
		return v != nil
	case map[string]string:
		return v != nil
	default:
		return false
	}
}

func reply(w http.ResponseWriter, status int, value any) {
	if !validResponse(value) {
		log.Printf("unexpected response type %T", value)
		w.Header().Del("Location")
		status = http.StatusInternalServerError
		value = map[string]string{"code": "internal"}
	}
	data, err := json.Marshal(value)
	if err != nil {
		log.Print(err)
		w.Header().Del("Location")
		status = http.StatusInternalServerError
		data = []byte(`{"code":"internal"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if _, err := w.Write(data); err != nil {
		log.Print(err)
	}
}
