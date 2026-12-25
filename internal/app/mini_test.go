package app

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"treesheild-newsbot/internal/news"
)

func TestNewMini(t *testing.T) {
	now := time.Now()
	arts := []news.Article{{Link: "c", PublishedAt: now}, {Link: "b", PublishedAt: now}, {Link: "a", PublishedAt: now}, {Link: "old", PublishedAt: now.Add(-9 * time.Hour)}}
	since := now.Add(-time.Hour)
	got := newMini(arts, []string{"a"}, 5, since)
	if len(got) != 2 || got[0].Link != "b" || got[1].Link != "c" {
		t.Fatalf("старые первыми, без виденных: %+v", got)
	}
	if got := newMini(arts, nil, 2, since); len(got) != 2 || got[0].Link != "a" {
		t.Fatalf("лимит берёт самые старые: %+v", got)
	}
}

func TestSeenRoundTripAndHTML(t *testing.T) {
	p := filepath.Join(t.TempDir(), "seen")
	if _, ok := readSeen(p); ok {
		t.Fatal("файла нет — ok должен быть false")
	}
	if err := writeSeen(p, []string{"x"}); err != nil {
		t.Fatal(err)
	}
	if l, ok := readSeen(p); !ok || len(l) != 1 {
		t.Fatalf("%v %v", l, ok)
	}
	h := miniHTML(news.Article{Title: "A <b> & B", Link: "http://x/?a=1&b=2", Summary: "s"})
	if !strings.Contains(h, "A &lt;b&gt; &amp; B") || !strings.Contains(h, "a=1&amp;b=2") {
		t.Fatal(h)
	}
}

func TestMiniHTMLFitsCaption(t *testing.T) {
	a := news.Article{Title: "T", Link: "http://x", Source: "S", Summary: strings.Repeat("слово ", 400)}
	if n := len([]rune(miniHTML(a))); n > captionMax {
		t.Fatalf("подпись %d > %d", n, captionMax)
	}
	short := miniHTML(news.Article{Title: "T", Link: "http://x", Source: "S", Summary: "коротко"})
	if !strings.Contains(short, "коротко") || strings.Contains(short, "…") {
		t.Fatal(short)
	}
}

func TestMiniEmoji(t *testing.T) {
	if got := miniEmoji(news.Article{Title: "Роскомнадзор заблокировал сервис"}); got != "" {
		t.Errorf("без эмодзи в посте значка быть не должно: %q", got)
	}
	if got := miniEmoji(news.Article{EmojiChar: "❗️"}); got != "❗️" {
		t.Errorf("обычный эмодзи поста: %q", got)
	}
	got := miniEmoji(news.Article{EmojiID: "4974467474830394346", EmojiChar: "🛑"})
	if !strings.Contains(got, `emoji-id="4974467474830394346"`) || !strings.Contains(got, "🛑") {
		t.Errorf("свой эмодзи поста: %q", got)
	}
	h := miniHTML(news.Article{Title: "Заголовок", Link: "http://x"})
	if strings.HasPrefix(h, " ") || !strings.HasPrefix(h, "<b>Заголовок") {
		t.Errorf("без эмодзи лишних пробелов быть не должно: %q", h)
	}
}

func TestMiniHTMLChannelPost(t *testing.T) {
	post := `<b>Отчёт</b>` + "\n\n" +
		`<tg-emoji emoji-id="4974467474830394346">🛑</tg-emoji>Первый абзац` + "\n\n" +
		`<tg-emoji emoji-id="4974467474830394346">🛑</tg-emoji>Второй <a href="https://t.me/shifr">@shifr</a>`
	if got := miniHTML(news.Article{Title: "Отчёт", Source: "Шифровальня", HTML: post}); got != post {
		t.Errorf("пост канала должен уйти как есть:\n got %q\nwant %q", got, post)
	}
	long := `<b>Заголовок</b>` + "\n\n" + `<a href="https://t.me/shifr">` + strings.Repeat("слово ", 300) + `</a>`
	got := miniHTML(news.Article{HTML: long})
	if n := visibleLen(got); n > captionMax {
		t.Errorf("видимых символов %d > %d", n, captionMax)
	}
	if !strings.HasSuffix(got, "</a>") || !strings.Contains(got, "…</a>") {
		t.Errorf("открытый тег должен закрыться после обрезки: %q", got[len(got)-30:])
	}
}
