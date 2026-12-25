package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"treesheild-newsbot/internal/settings"
	"unicode/utf8"

	"treesheild-newsbot/internal/config"
	"treesheild-newsbot/internal/digest"
	"treesheild-newsbot/internal/gemini"
	"treesheild-newsbot/internal/news"
	"treesheild-newsbot/internal/telegram"
)

const (
	miniMaxPerTick = 5   // защита от потока, если kod.ru выложил пачку
	miniSeenMax    = 300 // сколько последних ссылок помним
	// Старше — не мини-пост: новая лента не завалит личку архивом.
	miniMaxAge = 3 * time.Hour
)

// Больше miniBatchMin новых за проход (обычно утро после тихих часов) — одно сообщение-подборка.
const (
	miniBatchMin = 3
	miniBatchCap = 15
)

var miniMu sync.Mutex

// miniRecent — заголовки отправленных в этом запуске: убирает дубли kod.ru и Gram News.
var miniRecent []string

func recentDup(title string, recent []string) bool {
	for _, t := range recent {
		if digest.SimilarTitles(title, t) {
			return true
		}
	}
	return false
}

// miniSince — нижняя граница свежести. С 00 до 08 мини-посты копятся, утром (08–11)
// уходит всё накопленное за ночь.
func miniSince(now time.Time) time.Time {
	if os.Getenv("MINI_MAX_AGE") != "" {
		return now.Add(-maxAge())
	}
	if h := now.Hour(); h >= 8 && h < 11 && !settings.Get().NoQuiet {
		return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	}
	return now.Add(-maxAge())
}

func quietHours(now time.Time) bool {
	return os.Getenv("MINI_MAX_AGE") == "" && now.Hour() < 8 && !settings.Get().NoQuiet
}

func miniSeenPath() string {
	if p := os.Getenv("MINI_SEEN_FILE"); p != "" {
		return p
	}
	if exe, err := os.Executable(); err == nil {
		return filepath.Join(filepath.Dir(exe), ".mini_seen")
	}
	return ".mini_seen"
}

// readSeen: ok=false — файла ещё нет (первый запуск).
func readSeen(path string) (links []string, ok bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	if json.Unmarshal(raw, &links) != nil {
		return nil, false
	}
	return links, true
}

func writeSeen(path string, links []string) error {
	if len(links) > miniSeenMax {
		links = links[len(links)-miniSeenMax:]
	}
	data, err := json.Marshal(links)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// captionMax — лимит подписи к фото в Telegram.
const captionMax = 1024

// miniHTML — жирный заголовок, описание и источник-ссылка; целиком укладывается в подпись к фото.
// У поста Telegram-канала HTML уже готов (с абзацами и <tg-emoji>) — отдаём как есть.
func miniHTML(a news.Article) string {
	if a.HTML != "" {
		return fitHTML(a.HTML, captionMax)
	}
	sum := []rune(a.Summary)
	lead := ""
	if e := miniEmoji(a); e != "" {
		lead = e + "  "
	}
	for {
		s := fmt.Sprintf(`%s<b>%s</b>`, lead, html.EscapeString(a.Title))
		if len([]rune(a.Title)) > 200 { // длинный текст поста целиком жирным нечитаем
			s = fmt.Sprintf("%s%s", lead, html.EscapeString(a.Title))
		}
		if len(sum) > 0 {
			s += "\n\n" + html.EscapeString(string(sum))
		}
		s += fmt.Sprintf("\n\n<a href=\"%s\"><i>%s</i></a>", html.EscapeString(a.Link), html.EscapeString(a.Source))
		if len([]rune(s)) <= captionMax || len(sum) == 0 {
			return s
		}
		sum = append(sum[:len(sum)*8/10-1], '…') // ужимаем описание, пока не влезет
	}
}

var (
	reHTMLTag     = regexp.MustCompile(`<[^>]*>`)
	reOpenTag     = regexp.MustCompile(`^<([a-zA-Z][a-zA-Z0-9-]*)(?:\s[^>]*)?>$`)
	reCloseTag    = regexp.MustCompile(`^</([a-zA-Z][a-zA-Z0-9-]*)>$`)
	reEntityStart = regexp.MustCompile(`^&(?:#\d+|#[xX][0-9A-Fa-f]+|[A-Za-z][A-Za-z0-9]*);`)
)

// visibleLen — сколько символов Telegram видит в HTML (без тегов, сущности — один символ).
func visibleLen(s string) int {
	return utf8.RuneCountInString(html.UnescapeString(reHTMLTag.ReplaceAllString(s, "")))
}

// fitHTML укорачивает HTML до max видимых символов и закрывает открытые теги.
func fitHTML(s string, max int) string {
	if max <= 0 || visibleLen(s) <= max {
		return s
	}
	limit := max - 1 // место под «…»
	var b strings.Builder
	var stack []string
	used, i := 0, 0
	truncated := false
	for i < len(s) && !truncated {
		if s[i] == '<' {
			j := strings.IndexByte(s[i:], '>')
			if j < 0 {
				break
			}
			tag := s[i : i+j+1]
			i += j + 1
			if m := reCloseTag.FindStringSubmatch(tag); m != nil {
				b.WriteString(tag)
				for k := len(stack) - 1; k >= 0; k-- {
					if stack[k] == strings.ToLower(m[1]) {
						stack = append(stack[:k], stack[k+1:]...)
						break
					}
				}
				continue
			}
			if m := reOpenTag.FindStringSubmatch(tag); m != nil {
				b.WriteString(tag)
				stack = append(stack, strings.ToLower(m[1]))
			}
			continue
		}
		j := strings.IndexByte(s[i:], '<')
		if j < 0 {
			j = len(s) - i
		}
		seg := s[i : i+j]
		i += j
		for len(seg) > 0 {
			tok := ""
			if seg[0] == '&' {
				tok = reEntityStart.FindString(seg)
			}
			if tok == "" {
				_, size := utf8.DecodeRuneInString(seg)
				tok = seg[:size]
			}
			if used >= limit {
				truncated = true
				break
			}
			b.WriteString(tok)
			used++
			seg = seg[len(tok):]
		}
	}
	if truncated {
		b.WriteString("…")
	}
	for k := len(stack) - 1; k >= 0; k-- {
		b.WriteString("</" + stack[k] + ">")
	}
	return b.String()
}

// newMini — непоказанные статьи, старые первыми, не больше max.
func newMini(arts []news.Article, seen []string, max int, since time.Time) []news.Article {
	have := make(map[string]struct{}, len(seen))
	for _, l := range seen {
		have[l] = struct{}{}
	}
	var out []news.Article
	for i := len(arts) - 1; i >= 0; i-- { // arts: новые первыми
		if _, ok := have[arts[i].Link]; !ok && arts[i].PublishedAt.After(since) {
			out = append(out, arts[i])
		}
	}
	if len(out) > max {
		out = out[:max]
	}
	return out
}

// RunMini шлёт в личку новые записи kod.ru мини-постами. Первый запуск только
// запоминает текущую ленту, чтобы не завалить личку старьём.
func RunMini(cfg config.Config) (err error) {
	if !miniMu.TryLock() {
		return nil
	}
	defer miniMu.Unlock()
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("паника: %v", r)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	arts, err := news.FetchMini(ctx)
	if err != nil {
		return err
	}
	path := miniSeenPath()
	seen, ok := readSeen(path)
	if !ok {
		for _, a := range arts {
			seen = append(seen, a.Link)
		}
		log.Printf("мини-посты: первый запуск, запомнил %d записей", len(seen))
		return writeSeen(path, seen)
	}
	if quietHours(time.Now()) {
		return nil
	}
	if all := newMini(arts, seen, miniBatchCap, miniSince(time.Now())); len(all) > miniBatchMin {
		return sendBatch(ctx, cfg, all, seen, path)
	}
	for _, a := range newMini(arts, seen, miniMaxPerTick, miniSince(time.Now())) {
		telegram.NoteChecked()
		if recentDup(a.Title, miniRecent) {
			seen = append(seen, a.Link) // тот же сюжет уже присылали из другого источника
			log.Printf("мини-пост: дубль, пропущен: %s", a.Title)
			telegram.NoteSkipped("дубль", a.Title)
			if err := writeSeen(path, seen); err != nil { // иначе та же запись считается дублем каждую минуту
				return err
			}
			continue
		}
		if a.Source == "Код Дурова" && !gemini.OnTopic(ctx, cfg, a.Title, a.Summary) {
			seen = append(seen, a.Link)
			log.Printf("мини-пост: не по теме (Gemini): %s", a.Title)
			telegram.NoteSkipped("не по теме", a.Title)
			if err := writeSeen(path, seen); err != nil { // иначе проверка темы (и квота Gemini) повторяется каждый тик
				return err
			}
			continue
		}
		photo := news.DownloadImage(ctx, news.ImageFor(ctx, a)) // nil — уйдёт текстом
		if err := telegram.SendMini(cfg, miniHTML(a), photo); err != nil {
			return err // не отмечена — уйдёт на следующем проходе
		}
		telegram.NoteSent()
		seen = append(seen, a.Link)
		if miniRecent = append(miniRecent, a.Title); len(miniRecent) > 50 {
			miniRecent = miniRecent[1:]
		}
		if err := writeSeen(path, seen); err != nil {
			return err
		}
		log.Printf("мини-пост: %s", a.Title)
	}
	return nil
}

// maxAge — окно свежести; MINI_MAX_AGE (например 48h) нужен для ручной проверки.
func maxAge() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("MINI_MAX_AGE")); err == nil && d > 0 {
		return d
	}
	return miniMaxAge
}

// miniEmoji — эмодзи из самого поста-источника; если его в посте нет, значка нет.
func miniEmoji(a news.Article) string {
	switch {
	case a.EmojiID != "" && a.EmojiChar != "":
		return tgEmoji(a.EmojiID, a.EmojiChar)
	case a.EmojiChar != "":
		return a.EmojiChar
	}
	return ""
}

func tgEmoji(id, fallback string) string {
	return `<tg-emoji emoji-id="` + id + `">` + fallback + `</tg-emoji>`
}

// manualSent — что уже присылали по кнопке «Одиночный пост», чтобы не повторять одно и то же.
var manualSent = map[string]bool{}

// RunMiniOne шлёт самую свежую по теме новость, которую ещё не присылали по кнопке.
func RunMiniOne(cfg config.Config) error {
	miniMu.Lock()
	defer miniMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	arts, err := news.FetchMini(ctx)
	if err != nil {
		return err
	}
	for _, a := range arts { // новые первыми
		if manualSent[a.Link] || (a.Source == "Код Дурова" && !gemini.OnTopic(ctx, cfg, a.Title, a.Summary)) {
			continue
		}
		photo := news.DownloadImage(ctx, news.ImageFor(ctx, a))
		if err := telegram.SendMini(cfg, miniHTML(a), photo); err != nil {
			return err
		}
		manualSent[a.Link] = true
		// чтобы фоновая лента не прислала ту же новость второй раз
		path := miniSeenPath()
		if seen, ok := readSeen(path); ok {
			_ = writeSeen(path, append(seen, a.Link))
		}
		log.Printf("мини-пост по кнопке: %s", a.Title)
		return nil
	}
	return errors.New("новее подходящих новостей нет")
}

// ClearMini забывает просмотренные ссылки; следующий опрос заново снимет «базу» без отправки.
func ClearMini() error {
	miniMu.Lock()
	defer miniMu.Unlock()
	if err := os.Remove(miniSeenPath()); err != nil && !os.IsNotExist(err) {
		return err
	}
	miniRecent = nil
	manualSent = map[string]bool{}
	return nil
}

// batchHTML — подборка списком: заголовок со ссылкой на пост/статью; влезает в одно сообщение.
func batchHTML(arts []news.Article) string {
	s := fmt.Sprintf("🌅 <b>Накопилось новостей: %d</b>\n", len(arts))
	for _, a := range arts {
		t := []rune(a.Title)
		if len(t) > 120 {
			t = append(t[:119], '…')
		}
		line := fmt.Sprintf("\n• <a href=\"%s\">%s</a>", html.EscapeString(a.Link), html.EscapeString(string(t)))
		if len([]rune(s+line)) > 3900 {
			break
		}
		s += line
	}
	return s
}

// sendBatch отправляет подборку вместо потока одиночных постов; в ней те же фильтры (дубли, тема).
func sendBatch(ctx context.Context, cfg config.Config, all []news.Article, seen []string, path string) error {
	var keep []news.Article
	var titles []string
	for _, a := range all {
		telegram.NoteChecked()
		seen = append(seen, a.Link)
		if recentDup(a.Title, miniRecent) || recentDup(a.Title, titles) {
			telegram.NoteSkipped("дубль", a.Title)
			continue
		}
		if a.Source == "Код Дурова" && !gemini.OnTopic(ctx, cfg, a.Title, a.Summary) {
			telegram.NoteSkipped("не по теме", a.Title)
			continue
		}
		keep = append(keep, a)
		telegram.NoteSent()
		titles = append(titles, a.Title)
	}
	if len(keep) > 0 {
		if err := telegram.SendText(cfg, batchHTML(keep)); err != nil {
			return err // не отмечены — уйдут на следующем проходе
		}
		miniRecent = append(miniRecent, titles...)
		if len(miniRecent) > 50 {
			miniRecent = miniRecent[len(miniRecent)-50:]
		}
	}
	log.Printf("мини-посты: подборка, в ней %d из %d", len(keep), len(all))
	return writeSeen(path, seen)
}
