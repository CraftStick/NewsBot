package news

import "testing"

func TestTidyPost(t *testing.T) {
	in := `<b>🤗</b><b> Выдыхайте</b><br/><br/>Дуров объяснил.<br/><br/>Почему не стоит паниковать:<br/><br/>↖️ <a href="https://kod.ru/x">https://kod.ru/x</a><br/><i><br/>* внесён в перечень</i>`
	want := "🤗 Выдыхайте\n\nДуров объяснил."
	if got := tidyPost(in); got != want {
		t.Fatalf("got %q", got)
	}
}

func TestPostEmoji(t *testing.T) {
	// Свой анимированный эмодзи в начале поста.
	if id, ch := postEmoji(`<b><tg-emoji emoji-id="535"><i class="emoji" style="x"><b>🤗</b></i></tg-emoji></b><b> Выдыхайте</b>`); id != "535" || ch != "🤗" {
		t.Fatalf("tg emoji: %q %q", id, ch)
	}
	// Свой анимированный эмодзи в середине поста (список с 🛑).
	h := `<b>Запрет рекламы</b><br/><br/>Вот как это будет:<br/>` +
		`<tg-emoji emoji-id="4974467474830394346"><i class="emoji"><b>🛑</b></i></tg-emoji>в РКН выделили деньги`
	if id, ch := postEmoji(h); id != "4974467474830394346" || ch != "🛑" {
		t.Fatalf("mid tg emoji: %q %q", id, ch)
	}
	// Обычный эмодзи поста.
	if id, ch := postEmoji(`<b>❗️</b><b>С 2027 года реклама в Telegram будет запрещена</b>`); id != "" || ch != "❗️" {
		t.Fatalf("plain emoji: %q %q", id, ch)
	}
	// Эмодзи в посте нет — ничего не придумываем.
	if id, ch := postEmoji(`<b>Глава Минцифры рассказал про 5G</b><br/><br/>Текст без картинок`); id != "" || ch != "" {
		t.Fatalf("no emoji: %q %q", id, ch)
	}
}

func TestPostHTML(t *testing.T) {
	in := `<b>Отчёт</b><br/><br/>` +
		`<tg-emoji emoji-id="4974467474830394346"><i class="emoji" style="background-image:url('//telegram.org/img/emoji/40/F09F9B91.png')"><b>🛑</b></i></tg-emoji>Первый абзац<br/><br/>` +
		`<i class="emoji" style="background-image:url('//telegram.org/img/emoji/40/F09F9882.png')"><b>😂</b></i>Второй <a href="https://t.me/shifr" target="_blank">@shifr</a>` +
		`<span class="tg-spoiler">секрет</span><script>bad()</script>`
	want := `<b>Отчёт</b>` + "\n\n" +
		`<tg-emoji emoji-id="4974467474830394346">🛑</tg-emoji>Первый абзац` + "\n\n" +
		`😂Второй <a href="https://t.me/shifr">@shifr</a>` +
		`<tg-spoiler>секрет</tg-spoiler>bad()`
	if got := postHTML(in); got != want {
		t.Fatalf("postHTML:\n got %q\nwant %q", got, want)
	}
}
