# 06. Реализация слоёв приложения

**Задача:** добавить операцию записи результата, не связывая бизнес-правила с HTTP и драйвером базы.

## Запуск и остановка

В точке входа прочитай конфигурацию, проверь обязательные значения и единицы таймаутов. Создай подключение, репозитории, сервисы и обработчики в порядке зависимостей. До открытия порта сообщи о несовместимых параметрах без вывода секретов. При остановке прекрати приём запросов, дождись активных операций в пределах заданного срока и только потом закрой их зависимости.

## Один запрос по слоям

| Слой | Действие | Чего здесь не должно быть |
| --- | --- | --- |
| HTTP-обработчик | Разобрать идентификатор, ограничить тело, прочитать JSON, сформировать ответ | SQL и расчёта рекордов |
| Сервис | Проверить допустимость времени, дату, участника и правила изменения | Зависимости от контекста конкретного роутера |
| Репозиторий | Согласованно записать результат и зависимые данные | Выбора HTTP-статуса |

Сохраняй различие между участником и результатом. Операция над вложенной записью должна учитывать оба идентификатора. Передавай сигнал отмены от запроса до хранилища. Не копируй все поля тела в сохраняемую модель: идентификатор владельца и вычисляемые рекорды назначает сервер.

**Проверка:** подставь репозиторий, который регистрирует обращения. При отрицательном времени запись не вызывается. При недоступном хранилище клиент получает ошибку, а не подтверждение создания. Логика сервиса проверяется без запуска роутера.

## Полный набор маршрутов

В демонстрации участник 7 имеет права редактора своей истории. Граница доступа описана в [главе 10](10-access.md). Входную модель и сериализацию предоставляет [глава 03](03-http.md). Метод `PUT` заменяет только существующую запись, а `POST` всегда создаёт новую. Обработчик сводки принимает обязательный сезон, список допускает отсутствие фильтра.

```go
package main

import (
	"net/http"
	"net/url"
	"strconv"
)

func routes(db *memory, identify Identity) http.Handler {
	mux := http.NewServeMux()
	const collection = "/runners/{runner}/results"
	const item = collection + "/{id}"
	mux.HandleFunc("GET "+collection, authorize(identify, readMany(db, false)))
	mux.HandleFunc("GET /runners/{runner}/records", authorize(identify, readMany(db, true)))
	itemHandler := authorize(identify, func(w http.ResponseWriter, r *http.Request, runner int) {
		one(
			w,
			r,
			db,
			runner,
		)
	})
	for _, pattern := range []string{"POST " + collection, "GET " + item, "PUT " + item, "DELETE " + item} {
		mux.HandleFunc(pattern, itemHandler)
	}
	return mux
}

func readMany(db *memory, records bool) endpoint {
	return func(w http.ResponseWriter, r *http.Request, runner int) {
		season, ok := readSeason(w, r)
		if !ok {
			return
		}
		if records {
			if season == 0 {
				fail(w, 400, "season_required")
				return
			}
			reply(w, 200, summary(db, runner, season))
			return
		}
		out := []Result{}
		for _, row := range db.list(runner) {
			if season == 0 || season == row.Season {
				out = append(out, row)
			}
		}
		reply(w, 200, out)
	}
}

func readSeason(w http.ResponseWriter, r *http.Request) (int, bool) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q) > 1 {
		fail(w, 400, "invalid_query")
		return 0, false
	}
	var season int
	if len(q) != 0 {
		season, err = strconv.Atoi(q.Get("season"))
		valid := season >= 1900 && season <= 2100
		if err != nil || !valid || len(q["season"]) != 1 {
			fail(w, 400, "invalid_season")
			return 0, false
		}
	}
	return season, true
}

func one(w http.ResponseWriter, r *http.Request, db *memory, runner int) {
	var id int
	if r.Method != http.MethodPost {
		var err error
		id, err = strconv.Atoi(r.PathValue("id"))
		if err != nil || id <= 0 {
			fail(w, 400, "invalid_id")
			return
		}
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if row, ok := db.get(runner, id); ok {
			reply(w, 200, row)
			return
		}
	case http.MethodDelete:
		if db.remove(runner, id) {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	case http.MethodPost, http.MethodPut:
		in, ok := readInput(w, r)
		if !ok {
			return
		}
		if !in.valid() {
			fail(w, 422, "invalid_result")
			return
		}
		row, saved := db.save(Result{ID: id, Runner: runner, Input: in})
		if saved {
			status := http.StatusOK
			if id == 0 {
				status = http.StatusCreated
				w.Header().Set("Location", r.URL.EscapedPath()+"/"+strconv.Itoa(row.ID))
			}
			reply(w, status, row)
			return
		}
	}
	fail(w, 404, "result_not_found")
}
```

`ServeMux` самостоятельно выбирает метод и заполняет `PathValue` перед вызовом обработчика. Для `GET` также подходит `HEAD`. Ошибки самого роутера для неизвестного пути и неподдерживаемого метода имеют стандартное текстовое тело; `fail` задаёт JSON только для прикладных ошибок.

При переносе в проект с отдельным сервисом оставь роутеру разбор HTTP и сериализацию. Вынеси проверку модели и изменение состояния в сервис, когда появятся дополнительные точки входа, например импорт CSV. Не дублируй правила для HTTP и импорта. Для внешнего хранилища передавай `r.Context()` и отличай ошибку чтения от отсутствия записи.
