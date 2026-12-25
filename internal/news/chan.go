package news

import (
	"context"
	"fmt"
	"html"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// miniChannels — публичные Telegram-каналы (t.me/s/…) как источники мини-постов.
var miniChannels = []struct{ Name, Handle string }{
	{"Код Дурова", "kod_ru"},
	{"Шифровальня", "shifrovalnya"},
}

var (
	reChanText    = regexp.MustCompile(`(?s)^([^"]+)".*?<div class="tgme_widget_message_text js-message_text"[^>]*>(.*?)</div>.*?<time[^>]*datetime="([^"]+)"`)
	reTag         = regexp.MustCompile(`<[^>]+>`)
	reTGEmoji     = regexp.MustCompile(`(?s)<tg-emoji emoji-id="(\d+)">(.*?)</tg-emoji>`)
	reTGFallback  = regexp.MustCompile(`<b>([^<]+)</b>`)
	rePostEmoji   = regexp.MustCompile(`[\x{1F000}-\x{1FAFF}\x{2600}-\x{27BF}\x{2B00}-\x{2BFF}\x{231A}-\x{231B}\x{23E9}-\x{23F3}\x{23F8}-\x{23FA}\x{25AA}-\x{25AB}\x{25B6}\x{25C0}\x{25FB}-\x{25FE}\x{203C}\x{2049}\x{2122}\x{2139}\x{2194}-\x{2199}\x{21A9}-\x{21AA}\x{24C2}\x{2934}-\x{2935}\x{2B05}-\x{2B07}\x{3030}\x{303D}\x{3297}\x{3299}](?:\x{FE0F}|\x{20E3}|[\x{1F3FB}-\x{1F3FF}])*`)
	reRefLink     = regexp.MustCompile(`href="(https?://kod\.ru/[^"]+)"`)
	reBR          = regexp.MustCompile(`<br\s*/?>`)
	reURLLine     = regexp.MustCompile(`^\S*\s*https?://\S+$`)
	reEmojiWrap   = regexp.MustCompile(`(?s)<i class="emoji"[^>]*>(.*?)</i>`)
	reLinkTag     = regexp.MustCompile(`(?s)<a\b[^>]*\bhref="([^"]+)"[^>]*>(.*?)</a>`)
	reSpanSpoiler = regexp.MustCompile(`(?s)<span class="tg-spoiler">(.*?)</span>`)
	reAllowedTag  = regexp.MustCompile(`^</?(?i:b|strong|i|em|u|ins|s|strike|del|code|pre|blockquote|tg-spoiler|tg-emoji)(?:\s[^>]*)?>$|^<a href="[^"]*">$|^</a>$`)
)

// postHTML — HTML поста канала в виде, который понимает Telegram: сохраняем
// абзацы, <b>, ссылки и <tg-emoji> (свой анимированный эмодзи), убираем
// служебные теги и лишние атрибуты t.me.
func postHTML(h string) string {
	// <tg-emoji emoji-id="..."><i class="emoji" ...><b>🛑</b></i></tg-emoji> → <tg-emoji emoji-id="...">🛑</tg-emoji>
	h = reTGEmoji.ReplaceAllStringFunc(h, func(s string) string {
		m := reTGEmoji.FindStringSubmatch(s)
		ch := ""
		if fb := reTGFallback.FindStringSubmatch(m[2]); fb != nil {
			ch = fb[1]
		} else {
			ch = strings.TrimSpace(reTag.ReplaceAllString(m[2], ""))
		}
		if ch == "" {
			return ""
		}
		return `<tg-emoji emoji-id="` + m[1] + `">` + ch + `</tg-emoji>`
	})
	// Обычный эмодзи t.me оборачивает в <i class="emoji"><b>😀</b></i>.
	h = reEmojiWrap.ReplaceAllStringFunc(h, func(s string) string {
		m := reEmojiWrap.FindStringSubmatch(s)
		return reTag.ReplaceAllString(m[1], "")
	})
	h = reBR.ReplaceAllString(h, "\n")
	h = reLinkTag.ReplaceAllString(h, `<a href="$1">$2</a>`)
	h = reSpanSpoiler.ReplaceAllString(h, `<tg-spoiler>$1</tg-spoiler>`)
	return reTag.ReplaceAllStringFunc(h, func(tag string) string {
		if reAllowedTag.MatchString(tag) {
			return tag
		}
		return ""
	})
}

// postEmoji — первый эмодзи поста (свой анимированный или обычный): значок
// мини-поста берётся из самого поста, а не подбирается по теме.
func postEmoji(h string) (id, char string) {
	tg := reTGEmoji.FindStringSubmatchIndex(h)
	txt := rePostEmoji.FindStringIndex(h)
	if tg != nil && (txt == nil || tg[0] <= txt[0]) {
		if fb := reTGFallback.FindStringSubmatch(h[tg[4]:tg[5]]); fb != nil {
			return h[tg[2]:tg[3]], fb[1]
		}
	}
	if txt != nil {
		return "", h[txt[0]:txt[1]]
	}
	return "", ""
}

// firstEmoji — первый обычный эмодзи в тексте (RSS-заголовок, описание).
func firstEmoji(s string) string {
	loc := rePostEmoji.FindStringIndex(s)
	if loc == nil {
		return ""
	}
	return s[loc[0]:loc[1]]
}

// fetchChannel разбирает t.me/s/<канал>; ссылка записи — на сам пост.
func fetchChannel(ctx context.Context, name, handle string) ([]Article, error) {
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://t.me/s/"+handle, nil)
	resp, err := doGet(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("t.me/s/%s: %s", handle, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var out []Article
	for _, chunk := range strings.Split(string(b), `data-post="`)[1:] {
		m := reChanText.FindStringSubmatch(chunk)
		if m == nil {
			continue
		}
		t, err := time.Parse(time.RFC3339, m[3])
		if err != nil {
			continue
		}
		title, sum, _ := strings.Cut(tidyPost(m[2]), "\n\n")
		title, sum = cleanMiniText(title, sum)
		if title == "" {
			continue
		}
		a := Article{Source: name, Title: title, Link: "https://t.me/" + m[1], Summary: sum, PublishedAt: t, HTML: postHTML(m[2])}
		a.EmojiID, a.EmojiChar = postEmoji(m[2])
		if r := reRefLink.FindStringSubmatch(m[2]); r != nil {
			a.Ref = refKey(r[1])
		}
		out = append(out, a)
	}
	return out, nil
}

// tidyPost: HTML поста → текст абзацами без хвоста: сноски «* …», строки со ссылкой
// и подводки к ней («…не стоит:»).
func tidyPost(h string) string {
	h = reBR.ReplaceAllString(h, "\n")
	h = html.UnescapeString(reTag.ReplaceAllString(h, ""))
	var paras []string
	for _, p := range strings.Split(h, "\n\n") {
		if p = strings.TrimSpace(p); p != "" {
			paras = append(paras, p)
		}
	}
	for len(paras) > 1 {
		last := paras[len(paras)-1]
		switch {
		case strings.HasPrefix(last, "*"), reURLLine.MatchString(last):
		case strings.HasSuffix(last, ":"):
		default:
			return strings.Join(paras, "\n\n")
		}
		paras = paras[:len(paras)-1]
	}
	return strings.Join(paras, "\n\n")
}

func refKey(u string) string { return strings.TrimRight(strings.SplitN(u, "?", 2)[0], "/") }

// dropRefDupes убирает RSS-статьи, на которые уже ссылается пост канала: приходит пост (со своим эмодзи и фото).
func dropRefDupes(in []Article) []Article {
	refs := map[string]*Article{}
	for _, a := range in {
		if a.Ref != "" {
			refs[a.Ref] = nil
		}
	}
	for i, a := range in {
		if _, ok := refs[refKey(a.Link)]; ok && a.Ref == "" {
			refs[refKey(a.Link)] = &in[i]
		}
	}
	if len(refs) == 0 {
		return in
	}
	out := make([]Article, 0, len(in))
	for _, a := range in {
		if _, ok := refs[refKey(a.Link)]; ok && a.Ref == "" {
			continue
		}
		if a.Ref != "" {
			a.Alt = refs[a.Ref] // фото поста приоритетнее, статья сайта — запас
		}
		out = append(out, a)
	}
	return out
}
