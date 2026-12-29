package catalog

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"strconv"
	"sync"
)

type catalog struct {
	mu    sync.Mutex
	stock map[int]int
}

func NewHandler() http.Handler {
	c := &catalog{stock: make(map[int]int)}
	mux := http.NewServeMux()
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		mux.HandleFunc(method+" /items/{id}", c.item)
	}
	return mux
}

func (c *catalog) item(w http.ResponseWriter, r *http.Request) {
	raw := r.PathValue("id")
	id, err := strconv.Atoi(raw)
	if err != nil || id <= 0 || strconv.Itoa(id) != raw {
		fail(w, 400, "invalid_id")
		return
	}
	status := http.StatusOK
	var stock int
	if r.Method == http.MethodPut {
		value, ok := readStock(w, r)
		if !ok {
			return
		}
		stock = value
		c.mu.Lock()
		_, exists := c.stock[id]
		c.stock[id] = stock
		c.mu.Unlock()
		if !exists {
			status = http.StatusCreated
			w.Header().Set("Location", "/items/"+raw)
		}
	} else {
		var found bool
		c.mu.Lock()
		stock, found = c.stock[id]
		if r.Method == http.MethodDelete {
			delete(c.stock, id)
		}
		c.mu.Unlock()
		if !found {
			fail(w, 404, "not_found")
			return
		}
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	reply(w, status, map[string]int{"id": id, "stock": stock})
}

func readStock(w http.ResponseWriter, r *http.Request) (int, bool) {
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "application/json" {
		fail(w, 415, "expected_json")
		return 0, false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	var input struct {
		Stock *int `json:"stock"`
	}
	err = dec.Decode(&input)
	if err == nil {
		err = dec.Decode(new(json.RawMessage))
		if err == io.EOF {
			if input.Stock == nil || *input.Stock < 0 {
				fail(w, 422, "invalid_stock")
				return 0, false
			}
			return *input.Stock, true
		}
	}
	var limit *http.MaxBytesError
	if errors.As(err, &limit) {
		fail(w, 413, "body_too_large")
	} else {
		fail(w, 400, "invalid_json")
	}
	return 0, false
}

func fail(w http.ResponseWriter, status int, code string) {
	reply(w, status, map[string]string{"code": code})
}

func validResponse(value any) bool {
	switch v := value.(type) {
	case map[string]int:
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
