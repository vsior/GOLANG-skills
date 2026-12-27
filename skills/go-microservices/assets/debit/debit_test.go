package debit

import (
	"errors"
	"sync"
	"testing"
)

var (
	errConflict = errors.New("amount differs for existing key")
	errFunds    = errors.New("insufficient funds")
)

type receipt struct {
	amount int64
	after  int64
	err    error
}

// Модель одного счёта. Блокировка действует только внутри этого процесса.
type account struct {
	mu       sync.Mutex
	balance  int64
	receipts map[string]receipt
}

func (a *account) debit(key string, amount int64) receipt {
	if key == "" || amount <= 0 {
		return receipt{err: errors.New("invalid debit")}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if prev, ok := a.receipts[key]; ok {
		if prev.amount != amount {
			return receipt{err: errConflict}
		}
		return prev
	}
	r := receipt{amount: amount, after: a.balance}
	if amount > a.balance {
		r.err = errFunds
	} else {
		a.balance -= amount
		r.after = a.balance
	}
	a.receipts[key] = r
	return r
}

func TestConcurrentDelivery(t *testing.T) {
	a := account{balance: 1000, receipts: map[string]receipt{}}
	results := make(chan receipt, 2)
	start := make(chan struct{})
	for range 2 {
		go func() {
			<-start
			results <- a.debit("p7", 300)
		}()
	}
	close(start)
	want := receipt{amount: 300, after: 700}
	for range 2 {
		if got := <-results; got != want {
			t.Errorf("receipt = %+v, want %+v", got, want)
		}
	}
	if got := a.debit("p7", 400); got.err != errConflict {
		t.Fatalf("changed amount: %+v", got)
	}
	if a.balance != 700 || len(a.receipts) != 1 {
		t.Fatalf("balance = %d, receipts = %v", a.balance, a.receipts)
	}
}

func TestRejectedReplay(t *testing.T) {
	a := account{balance: 100, receipts: map[string]receipt{}}
	first := a.debit("p8", 300)
	if first.err != errFunds || a.balance != 100 {
		t.Fatalf("first attempt: %+v, balance = %d", first, a.balance)
	}
	a.balance += 400
	if got := a.debit("p8", 300); got != first || a.balance != 500 {
		t.Fatalf("replay: %+v, balance = %d", got, a.balance)
	}
	if got := a.debit("p9", 300); got.err != nil || a.balance != 200 {
		t.Fatalf("new operation: %+v, balance = %d", got, a.balance)
	}
}
