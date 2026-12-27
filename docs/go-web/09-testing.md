# 09. Тестирование веб-сервиса

**Задача:** превратить ручное воспроизведение ошибки в независимые автоматические проверки.

## Выбор уровня

| Уровень | Что подать на вход | Что проверять |
| --- | --- | --- |
| Ручной сценарий | Последовательность запросов с известными данными | Статусы, тела ответов и состояние при повторном чтении |
| Модульный тест | Список результатов и фиксированные границы сезона | Правило выбора рекорда без сети и базы |
| Тест обработчика | HTTP-запрос и подменённый сервис | Разбор параметров, заголовки, JSON и отображение ошибок |
| Интеграционный тест | Реальный роутер и изолированная тестовая база | Согласованность записи, выборки и ограничений схемы |

## Пример регрессии

1. Создай участника и три записи из [контрольного сценария](README.md). Сохрани выданные идентификаторы, не предполагай, что нумерация начинается с единицы.
2. Проверь оба рекорда до изменения. Если подготовка неверна, тест должен остановиться здесь.
3. Удали результат 24:40, проверь статус и отсутствие тела. Выполни новый запрос чтения, а не проверку локальной копии объекта.
4. Сравни длительности как числа: личная 1450 секунд, сезонная 1500. Убедись, что остались две записи.

Добавь табличные случаи для пустой истории, равных времён, недопустимого имени и забега точно на границе сезона. Не используй текущую дату в ожидаемых значениях. Для параллельных тестов разделяй данные. Откат транзакции теста не очистит записи, сделанные сервером через другое соединение.

**Проверка:** сценарий должен проходить отдельно, повторно и в составе всего пакета. Если поведение в редакторе и терминале различается, сравни рабочий каталог, переменные окружения и выбранные тесты.

## Исполняемые проверки API

Этот блок собирается как `api_test.go`. `httptest.NewRecorder` фиксирует заголовки, статус и тело без сети. Запрос проходит через настоящий роутер, поэтому тест проверяет разбор пути и политику доступа, а не только вызов функции. Тесты не требуют базы данных.

```go
package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestAPI(t *testing.T) {
	db := &memory{rows: map[int]Result{}}
	h := routes(db, localEditor)
	const path = "/runners/7/results"
	const records = "/runners/7/records?season=2026"
	call := func(method, url, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, url, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json; charset=utf-8")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: status=%d body=%s", method, url, w.Code, w.Body)
		}
		return w
	}
	check := func(want int) {
		t.Helper()
		w := call("GET", records, "", 200)
		var got Records
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.Personal == nil || *got.Personal != 1450 {
			t.Fatal(w.Body.String())
		}
		if got.Seasonal == nil || *got.Seasonal != want {
			t.Fatal(w.Body.String())
		}
	}
	for _, bad := range []string{"null", `{} {}`, `{"id":1}`, `{`} {
		call("POST", path, bad, 400)
	}
	call("POST", path, strings.Repeat(" ", 4097), 413)
	call("POST", path, `{"season":2026,"seconds":0}`, 422)
	call("GET", path+"?season=2026&season=2025", "", 400)
	call("GET", "/runners/8/results", "", 403)
	if got := call("GET", path, "", 200).Body.String(); got != "[]" {
		t.Fatal(got)
	}
	call("POST", path, `{"season":2025,"seconds":1450}`, 201)
	call("POST", path, `{"season":2026,"seconds":1500}`, 201)
	w := call("POST", path, `{"season":2026,"seconds":1480}`, 201)
	loc := w.Header().Get("Location")
	call("GET", loc, "", 200)
	check(1480)
	call("PUT", loc, `{"season":2026,"seconds":1470}`, 200)
	check(1470)
	if call("DELETE", loc, "", 204).Body.Len() != 0 {
		t.Fatal("unexpected body")
	}
	call("DELETE", loc, "", 404)
	check(1500)
	h = routes(db, func(*http.Request) (Actor, bool) { return Actor{Runner: 7}, true })
	call("POST", path, `{"season":2026,"seconds":1}`, 403)
	check(1500)
	h = routes(db, func(*http.Request) (Actor, bool) { return Actor{}, false })
	call("GET", path, "", 401)
	if len(db.list(7)) != 2 {
		t.Fatal("unexpected row count")
	}
}

func TestPages(t *testing.T) {
	load := func(_ context.Context, cursor string) ([]Result, string, error) {
		switch cursor {
		case "":
			return []Result{{Input: Input{Seconds: 1500}}}, "second", nil
		case "second":
			return []Result{}, "last", nil
		default:
			return []Result{{Input: Input{Seconds: 1480}}}, "", nil
		}
	}
	n, ok, err := pagedBest(context.Background(), load, 0)
	if err != nil || !ok || n != 1480 {
		t.Fatal(n, ok, err)
	}
}

func TestConcurrentCreate(t *testing.T) {
	db := &memory{rows: map[int]Result{}}
	var wg sync.WaitGroup
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			db.save(Result{Runner: 7, Input: Input{Season: 2026, Seconds: 1500}})
			db.list(7)
		}()
	}
	wg.Wait()
	if n := len(db.list(7)); n != 32 {
		t.Fatal(n)
	}
}
```

В тесте изменения времени промежуточная проверка `1470` важна: без неё обработчик мог бы проигнорировать `PUT`, а проверка после удаления всё равно прошла бы. Тест конкурентности одновременно проверяет отсутствие потерянных ID и даёт детектору гонок пересекающиеся чтения и записи. Он не гарантирует отсутствие всех возможных гонок.

При переносе на заказы добавь две конкурентные отмены и проверь число снятий резерва, а не только статус заказа. Для настоящей БД повтори проверку с двумя независимыми соединениями и реальной схемой. См. [net/http/httptest](https://pkg.go.dev/net/http/httptest).
