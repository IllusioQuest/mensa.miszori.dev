package web

import (
	"html"
	"html/template"
)

// The server stores nothing about visitors and reads no cookie. Every text is sent in both
// English and German, each in a <span lang="..">, and the stylesheet shows only the spans of
// the page's language. The visitor's choice of language, like all other settings, lives in the
// browser (localStorage): static/boot.js sets the page's language before anything is drawn.

// pageLang is the page's language as sent: the same for every visitor, so Cloudflare can keep
// one copy of each page. boot.js switches to German when the visitor picked it or the browser
// prefers it; only search engines, link previews and visitors without JavaScript keep this.
const pageLang = "en"

// both returns a text in English and German as HTML: two spans, of which the stylesheet shows
// the one in the page's language, or the text alone when both are the same. Both texts are
// escaped here, since the result is not escaped again.
func both(en, de string) template.HTML {
	if en == "" {
		en = de
	}
	if de == "" {
		de = en
	}
	if en == de {
		return template.HTML(html.EscapeString(en))
	}
	return template.HTML(`<span lang="en">` + html.EscapeString(en) + `</span><span lang="de">` + html.EscapeString(de) + `</span>`)
}

// isoDates are the modes that write dates in ISO 8601, like 2026-12-17.
var isoDates = []string{"informatiker"}

// dated is normal, a text with a date in it, and iso, the same text with the date in ISO 8601,
// for the modes that write dates so (isoDates); app.css shows the one of the page's mode.
func dated(normal, iso template.HTML) template.HTML {
	if normal == iso {
		return normal
	}
	variants := ""
	for _, mode := range isoDates {
		variants += `<span data-mode-text="` + mode + `">` + string(iso) + `</span>`
	}
	return template.HTML(`<span data-mode-text="">` + string(normal) + `</span>` + variants)
}

// tr is an interface text in both languages, formatted with args like fmt.Sprintf. A text that
// differs in a mode (see modeTexts) is there in every mode, each in a
// <span data-mode-text="mode">, "" for the page without a mode; app.css shows only those of the
// page's mode.
func tr(key string, args ...any) template.HTML {
	return trEach(key, func(string) []any { return args })
}

// trEach is tr with the arguments for each language from args, such as a word.
func trEach(key string, args func(lang string) []any) template.HTML {
	normal := both(translate("en", key, args("en")...), translate("de", key, args("de")...))
	var variants string
	for _, mode := range modes {
		if hasModeText(mode, key) {
			en, de := modeHTML(mode, "en", key, args("en")...), modeHTML(mode, "de", key, args("de")...)
			text := en
			if en != de {
				text = `<span lang="en">` + en + `</span><span lang="de">` + de + `</span>`
			}
			variants += `<span data-mode-text="` + mode + `">` + string(text) + `</span>`
		}
	}
	if variants == "" {
		return normal
	}
	return template.HTML(`<span data-mode-text="">` + string(normal) + `</span>` + variants)
}
