# Почтовое ядро KotLetter

Пакет [mailcore](mailcore/command.go) можно импортировать как `kotletter/transport/mailcore`.
Он использует Go с CGO и SQLite. Для другой платформы подключите этот модуль из
отдельного модуля Go. Сборка macOS по-прежнему выполняет `go build .` в этом каталоге.
[Точка входа macOS](main.go) настраивает права создаваемых файлов, журнал и каналы
процесса. Библиотека не завершает процесс и не меняет его настройки.

## Один вызов

```go
cmd := mailcore.ReadCommand(bytes.NewReader(payload))
err := cmd.Execute(ctx, output)
```

- `payload` содержит один объект JSON в UTF-8. Поля определены в [request](mailcore/model.go)
  и [Request](../Sources/KotLetter/Models.swift). Для каждой операции создавайте новую команду.
  Вход читается до конца первого значения, без ожидания закрытия канала.
- `output` реализует `io.Writer`. Принимайте полные строки JSON до символа LF, даже
  если одна строка разбита на несколько фрагментов. Уведомления `progress` и
  `diagnostic` могут идти вместе или по отдельности. Обрабатывайте их сразу,
  чтобы не задерживать чтение IMAP. Не накапливайте события долгого наблюдения.
- Обычно последняя строка содержит `result` или `error`. Значение `false` допустимо.
  Для ошибок `sync` и `watchInbox` также передаётся `diagnostic`.
  Ошибка выполнения почтовой команды приходит в JSON. Отмена и ошибки записи
  возвращаются из `Execute` как ошибка Go, конечная строка может отсутствовать.
- Например, запрос `{"action":"watchInbox"}` без состояния папки даёт
  `{"result":false}`. Повреждённый JSON даёт `{"error":"Неверный запрос."}`.
  Текст ошибки в интерфейсе локализует клиент.

Платформенный код формирует доверенные запросы, управляет учётными данными,
планирует синхронизацию и передаёт абсолютные пути внутри закрытого хранилища
приложения. Не принимайте запросы напрямую от сторонних приложений или из писем.
Не записывайте в журнал запросы, ответы и пароли. Сохраняйте 64-битные идентификаторы
без преобразования в числа с плавающей точкой. Для операций с вложениями клиент
удерживает открытым проверенный каталог и передаёт его идентификаторы устройства
и файла в `attachmentRoot` до завершения операции. См. [Bridge.swift](../Sources/KotLetter/Bridge.swift)
и [проверку каталога](mailcore/attachment_store.go).

## Отмена

Для каждой операции используйте отдельный контекст. Отмена до запуска предотвращает
выполнение любой команды. После запуска она поддерживается для `sync`, `watchInbox`
и `serverFolderCounts`. Их можно определить по `cmd.Interruptible()`. Отмена
прерывает подключение, сетевое чтение и паузы между попытками. Текущая локальная
операция или ожидание протокольного подтверждения могут занять время. Дождитесь
возврата из `Execute` перед повторным запуском. Сохранённые письма остаются в базе.
Отправка по SMTP возвращает свой результат даже при отмене контекста после старта.
Не повторяйте автоматически отправку с неизвестным исходом.

На Mac [Swift](../Sources/KotLetter/Bridge.swift) держит стандартный ввод открытым
до конечного ответа. Если канал закрылся раньше, отдельный процесс этих трёх
команд завершается, как в 1.2.6. Встроенный клиент использует отмену контекста.

## Команды версии 1.2.6

Имена `action` из [диспетчера](mailcore/run.go) чувствительны к регистру.

| Назначение | Команды |
| --- | --- |
| Соединение и синхронизация | `imap`, `smtp`, `checkFolders`, `serverFolderCounts`, `discover`, `sync`, `watchInbox`, `pushSeen` |
| Папки и хранение | `confirm`, `folderEditStarted`, `folderState`, `folders`, `folderSettings`, `newFolder`, `renameFolder`, `reparentFolder`, `removeFolders`, `removeLocalFolders`, `offlinePaths`, `cleanDiscardedFiles` |
| Списки, чтение и поиск | `mailView`, `list`, `locate`, `folderIDs`, `counts`, `folderCounts`, `open`, `read`, `readMessage`, `related`, `threadOutline`, `selectedLetters`, `forwardLetters`, `correspondents`, `addresses`, `senderIcon` |
| Правила, метки и корзина | `apply`, `applyMoveRules`, `batchMove`, `batchSeen`, `folderSeen`, `folderTrashIDs`, `folderTrash`, `setImportant`, `label`, `unlabel`, `labelCounts`, `tags`, `replaceTags`, `renameTag`, `deleteTag`, `trashItems`, `restore`, `purge` |
| Черновики и отправка | `draftOriginal`, `editDraft`, `retireDrafts`, `syncDrafts`, `send`, `pendingSent`, `resolvePendingSent`, `checkPendingSent` |
| Рассылки | `importAddresses`, `previewMailing`, `createMailing`, `mailings`, `mailingReport`, `mailingRetry`, `mailingMessage`, `sendMailing`, `removeMailing` |

## Проверка

Из каталога `macos` запустите `./Tests/release.sh` для проверки ядра, процесса и клиента Swift.
Для отдельной проверки Go запустите
`./Packaging/with-build-work.sh sh -ec 'cd Transport && go vet ./... && go test -count=1 -race ./...'`.
`TestUIBridge` вызывается отдельно тестовым приложением macOS с подменой сетевого сервера.
