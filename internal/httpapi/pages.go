package httpapi

import (
	"bytes"
	"embed"
	"html/template"
	"net/http"
	"strconv"
)

//go:embed templates/*.html
var templateFS embed.FS

var (
	passwordTemplate = template.Must(template.ParseFS(templateFS, "templates/layout.html", "templates/password.html"))
	messageTemplate  = template.Must(template.ParseFS(templateFS, "templates/layout.html", "templates/message.html"))
)

// contentSecurityPolicy allows only inline styles and same-origin form posts.
const contentSecurityPolicy = "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"

type pageData struct {
	Title     string
	Message   string
	ShortCode string
	Error     string
}

// Public pages. Texts are shown to visitors and reveal no internal details.
var (
	pageNotFound = pageData{
		Title:   "Ссылка не найдена",
		Message: "Проверьте адрес: такой короткой ссылки не существует.",
	}
	pageGone = pageData{
		Title:   "Ссылка недоступна",
		Message: "Срок действия ссылки истёк, она отозвана владельцем или исчерпан лимит переходов.",
	}
	pageBadRequest = pageData{
		Title:   "Некорректный запрос",
		Message: "Не удалось прочитать отправленную форму. Вернитесь назад и попробуйте ещё раз.",
	}
	pageInternalError = pageData{
		Title:   "Внутренняя ошибка",
		Message: "Что-то пошло не так. Попробуйте ещё раз через несколько секунд.",
	}
	pageUnavailable = pageData{
		Title:   "Сервис временно недоступен",
		Message: "Не удалось проверить ссылку. Попробуйте ещё раз через несколько секунд.",
	}
)

// setPublicHeaders sets headers shared by all visitor-facing responses.
func setPublicHeaders(h http.Header) {
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
}

func renderMessage(w http.ResponseWriter, status int, page pageData) {
	render(w, status, messageTemplate, page)
}

func renderPasswordForm(w http.ResponseWriter, status int, shortCode, errMsg string) {
	render(w, status, passwordTemplate, pageData{Title: "Введите пароль", ShortCode: shortCode, Error: errMsg})
}

// render executes the template into a buffer first, so a template error
// never produces a half-written page.
func render(w http.ResponseWriter, status int, tmpl *template.Template, data pageData) {
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "layout", data); err != nil {
		// Templates are static and covered by tests; this is a programming error.
		panic(err)
	}
	h := w.Header()
	setPublicHeaders(h)
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", contentSecurityPolicy)
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Length", strconv.Itoa(buf.Len()))
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}
