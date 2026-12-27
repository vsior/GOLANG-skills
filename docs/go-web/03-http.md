# 03. Веб-серверы, HTTP и JSON

**Задача:** определить контракт ресурса до написания обработчика.

## Путь запроса

Клиент отправляет метод, адрес, заголовки и при необходимости тело. Обратный прокси может завершать TLS и менять путь до приложения. При расхождении маршрутов сравни внешний адрес и путь, который видит роутер. Сведения о клиенте из пересылаемых заголовков принимай только от доверенного прокси.

## Пример контракта

| Запрос | Результат |
| --- | --- |
| `GET /runners/7/results?season=2026` | `200` и массив результатов; для существующего участника без записей верни `[]` |
| `POST /runners/7/results` | `201` и адрес созданной записи в `Location` |
| `DELETE /runners/7/results/42` | `204` без тела при успешном удалении |

Путь определяет ресурс, параметры запроса ограничивают выборку. Метод и путь проверяются вместе. Для известного пути с неподдерживаемым методом используй `405` и укажи разрешённые методы в `Allow`.

В JSON заранее определи единицы времени, формат даты и смысл отсутствующего поля, `null` и нуля. Отделяй ошибку разбора от конфликта с уже сохранёнными данными. Для ошибок определи стабильный код, пригодный для клиента, и безопасное пояснение.

**Проверка:** повторное удаление может вернуть `404`, но не должно менять другие записи. Идемпотентность касается итогового состояния, а не совпадения двух ответов. Повтор создания после сетевого сбоя требует отдельного правила защиты от дублей.

## Один запрос, один JSON-документ

```http
POST /runners/7/results HTTP/1.1
Host: localhost:8080
Content-Type: application/json
Content-Length: 30

{"season":2026,"seconds":1480}
```

```http
HTTP/1.1 201 Created
Content-Type: application/json
Location: /runners/7/results/1

{"id":1,"runner_id":7,"season":2026,"seconds":1480}
```

Не разбирай `Content-Type` сравнением всей строки: у типа бывают параметры. Ограничивай объём реально читаемых данных, а не только объявленную длину. Второе чтение необходимо, потому что декодер способен читать поток из нескольких JSON-значений.

```go
package main

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
)

func reply(w http.ResponseWriter, status int, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		log.Print(err)
		status = http.StatusInternalServerError
		data = []byte(`{"code":"internal"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if _, err := w.Write(data); err != nil {
		log.Print(err)
	}
}

func fail(w http.ResponseWriter, status int, code string) {
	reply(w, status, map[string]string{"code": code})
}

func readInput(w http.ResponseWriter, r *http.Request) (Input, bool) {
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "application/json" {
		fail(w, 415, "expected_json")
		return Input{}, false
	}
	body := http.MaxBytesReader(w, r.Body, 4096)
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	var in *Input
	err = dec.Decode(&in)
	if err == nil {
		err = dec.Decode(new(json.RawMessage))
		if err == io.EOF && in != nil {
			return *in, true
		}
	}
	var limit *http.MaxBytesError
	if errors.As(err, &limit) {
		fail(w, 413, "body_too_large")
	} else {
		fail(w, 400, "invalid_json")
	}
	return Input{}, false
}
```

`null`, неизвестный `id`, дробные секунды и второй объект не проходят разбор. Правильный объект с отрицательным временем проходит разбор, но получает `422` при проверке модели. Повторяющиеся имена полей этот декодер не запрещает. Если контракт требует уникальности ключей, проверяй токены до преобразования в структуру.

### Как различать операции

| Задача | Контракт | Что проверить после повтора |
| --- | --- | --- |
| Заменить результат | `PUT /runners/7/results/1` с обоими полями | ID прежний, новой строки нет |
| Частично изменить профиль | `PATCH /profiles/7` с выбранными полями | Неуказанные свойства сохранены |
| Запустить экспорт | `POST /exports`, ответ `202` и ссылка для опроса | Не запущен второй экспорт с тем же ключом операции |
| Избежать потери правки | `PUT` с `If-Match` для полученного `ETag` | Устаревшая версия даёт `412` без записи |

В демонстрации реализована первая строка. Остальные требуют своих правил хранения. Для `If-Match` проверяй версию одновременно с записью, а не отдельным чтением перед ней. См. [HTTP Semantics](https://www.rfc-editor.org/rfc/rfc9110) и [encoding/json](https://pkg.go.dev/encoding/json).
