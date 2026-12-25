package bridge

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

const demoProfile = "demo-v1"

// Only the offline demo seeds messages directly. mailcore owns the schema,
// folder mapping and all subsequent reads and changes to message state.
func seedDemo(root string) error {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root || filepath.Base(root) != demoProfile {
		return errors.New("invalid demo directory")
	}
	if err := prepareInbox(root); err != nil {
		return err
	}

	u := url.URL{Scheme: "file", Path: filepath.Join(root, "mail", demoProfile+".sqlite")}
	db, err := sql.Open("sqlite3", u.String()+"?mode=rw&_txlock=immediate&_foreign_keys=on")
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Check inside the same write transaction as the inserts so a restart
	// never exposes a half-filled inbox or resets the user's stars.
	var filled bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM messages)").Scan(&filled); err != nil {
		return err
	}
	if filled {
		return nil
	}
	if _, err := tx.Exec("UPDATE folders SET valid=1, baseline=? WHERE remote='INBOX'", len(demoLetters)); err != nil {
		return err
	}
	now := time.Now()
	for i, m := range demoLetters {
		uid := len(demoLetters) - i
		// Real message IDs are negative int64s. Keep adjacent values beyond
		// double precision to catch lossy JSON conversions on the mobile side.
		id := int64(-9_000_000_000_000_000_000) + int64(uid)
		mid := fmt.Sprintf("<demo-%d@example.test>", uid)
		date := now.Add(-m.age).Unix()
		address := m.account + "@example.test"
		content, err := json.Marshal(map[string]any{
			"Version": 2, "MessageID": mid, "Date": date,
			"Sender": m.sender, "Address": address, "To": "demo@example.test",
			"Subject": m.subject, "Body": m.body, "Seen": !m.unread, "Flagged": m.important,
			"Count": 1, "Files": []any{}, "Refs": []string{}, "Tags": []string{},
		})
		if err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
			VALUES(?,'INBOX',1,?,?,?,?,?,?,?)`, id, uid, mid, date, m.sender+" "+address, m.subject, !m.unread, string(content))
		if err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO links(ref,thread) VALUES(?,?)", mid, mid); err != nil {
			return err
		}
		if m.important {
			if _, err := tx.Exec("INSERT INTO importance(message,marked,dirty) VALUES(?,1,0)", id); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

var demoLetters = []struct {
	sender, account, subject, body string
	age                            time.Duration
	unread, important              bool
}{
	{
		sender: "Анна Соколова", account: "anna", subject: "Макеты нового сайта",
		body: "Подготовила два варианта главной страницы. В первом сразу видны наши проекты, во втором больше места для истории студии.\n\nМне больше нравится первый. На телефоне фотографии хорошо смотрятся в одну колонку, а до контактов можно добраться одним нажатием.\n\nКакой вариант покажем ребятам на встрече?\n\nАня",
		age:  4 * time.Minute, unread: true,
	},
	{
		sender: "Илья Воронов", account: "ilya", subject: "Встреча в четверг",
		body: "Забронировал переговорную на 11:00. Будем на втором этаже, в комнате с зелёной дверью.\n\nСначала обсудим запуск, потом оставим полчаса на вопросы. Тебе удобно?",
		age:  29 * time.Minute, important: true,
	},
	{
		sender: "Маяк", account: "mayak", subject: "Ваш заказ готов",
		body: "Книги уже в магазине на Садовой. Мы отложили их для вас на пять дней.\n\nНазовите на кассе номер заказа 4218. Работаем каждый день с 10:00 до 21:00.",
		age:  75 * time.Minute, unread: true,
	},
	{
		sender: "Полина Орлова", account: "polina", subject: "Маршрут на выходные",
		body: "Предлагаю начать с набережной и пройти через старый парк. Там как раз открылась маленькая кофейня с видом на реку.\n\nЕсли соберёмся к десяти, успеем на дневную экскурсию в музей.",
		age:  3 * time.Hour,
	},
	{
		sender: "Денис Ким", account: "denis", subject: "Фотографии для каталога",
		body: "Выбрал восемь кадров для первой серии. Особенно хорошо получились утренние снимки у окна.\n\nВ пятницу могу заехать в студию и показать пробные отпечатки.",
		age:  23 * time.Hour,
	},
	{
		sender: "Елена Волкова", account: "elena", subject: "Программа конференции",
		body: "Наш доклад поставили сразу после перерыва. На выступление отвели двадцать минут и ещё десять на вопросы.\n\nОрганизаторам нужна короткая аннотация до конца недели. Успеем вместе её посмотреть?",
		age:  26 * time.Hour, unread: true, important: true,
	},
	{
		sender: "Кинотеатр «Луч»", account: "luch", subject: "Бронь подтверждена",
		body: "Ждём вас в субботу на вечернем сеансе. Начало в 19:30, малый зал, ряд 5, места 7 и 8.\n\nВыкупить билеты можно в кассе за полчаса до начала.",
		age:  29 * time.Hour,
	},
	{
		sender: "Михаил Беляев", account: "mikhail", subject: "Ключи от мастерской",
		body: "Оставил запасной комплект у администратора. Вход теперь со двора, рядом с велопарковкой.\n\nЕсли приедешь раньше меня, открой, пожалуйста, окна в большом зале.",
		age:  47 * time.Hour,
	},
	{
		sender: "Софья Лебедева", account: "sofia", subject: "План на следующую неделю",
		body: "В понедельник предлагаю спокойно закончить тексты, а во вторник собрать первую версию каталога.\n\nСреду оставим для правок после встречи с редактором.",
		age:  51 * time.Hour,
	},
	{
		sender: "Артём Лапин", account: "artem", subject: "Нашёл тот самый винил",
		body: "В магазине рядом с вокзалом был последний экземпляр! Забрал для тебя, как договаривались.\n\nЗаглядывай на чай в воскресенье, послушаем вместе.",
		age:  74 * time.Hour, unread: true,
	},
	{
		sender: "Бюро «Север»", account: "sever", subject: "Открытая лекция об архитектуре",
		body: "В эту пятницу поговорим о том, как старые фабрики превращаются в общественные пространства.\n\nНачало в 18:00 в лектории на первом этаже. Вход свободный.",
		age:  98 * time.Hour,
	},
	{
		sender: "Мария Зайцева", account: "maria", subject: "Спасибо за помощь!",
		body: "Плакаты уже развесили в фойе. Яркие буквы отлично видны даже со входа.\n\nСпасибо, что помогла команда студии. Передай всем от меня большой привет!",
		age:  120 * time.Hour,
	},
}
