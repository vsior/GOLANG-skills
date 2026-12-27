package main

import "sync"

type input struct {
	Season  int `json:"season"`
	Seconds int `json:"seconds"`
}

func validSeason(year int) bool { return year >= 1900 && year <= 2100 }

func (in input) valid() bool {
	validTime := in.Seconds > 0 && in.Seconds < 86400
	return validSeason(in.Season) && validTime
}

type result struct {
	ID     int `json:"id"`
	Runner int `json:"runner_id"`
	input
}

type records struct {
	Personal *int `json:"personal_seconds"`
	Seasonal *int `json:"season_seconds"`
}

func summary(rows []result, season int) records {
	var best records
	for i := range rows {
		row := &rows[i]
		if best.Personal == nil || row.Seconds < *best.Personal {
			best.Personal = &row.Seconds
		}
		if row.Season != season {
			continue
		}
		if best.Seasonal == nil || row.Seconds < *best.Seasonal {
			best.Seasonal = &row.Seconds
		}
	}
	return best
}

type history struct {
	mu   sync.Mutex
	next int
	rows map[int]result
}

func newHistory() *history {
	return &history{rows: make(map[int]result)}
}

func (h *history) save(row result) (result, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if row.ID == 0 {
		h.next++
		row.ID = h.next
	} else if old, ok := h.rows[row.ID]; !ok || old.Runner != row.Runner {
		return result{}, false
	}
	h.rows[row.ID] = row
	return row, true
}

func (h *history) lookup(runner, id int, remove bool) (result, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	row, ok := h.rows[id]
	if !ok || row.Runner != runner {
		return result{}, false
	}
	if remove {
		delete(h.rows, id)
	}
	return row, true
}

func (h *history) snapshot(runner, season int) []result {
	h.mu.Lock()
	defer h.mu.Unlock()
	rows := []result{}
	for _, row := range h.rows {
		if row.Runner == runner && (season == 0 || row.Season == season) {
			rows = append(rows, row)
		}
	}
	return rows
}
