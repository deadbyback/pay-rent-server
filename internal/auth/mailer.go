package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"time"
)

// Message is one transactional email.
type Message struct {
	To      string
	Subject string
	Text    string
	HTML    string
}

// Mailer sends transactional email. The provider is hidden behind this
// interface (pay-rent docs/adr/0009).
type Mailer interface {
	Send(ctx context.Context, m Message) error
}

// LogMailer writes emails to the log instead of sending them. Local
// development only: the log then contains sign-in codes.
type LogMailer struct{ Log *slog.Logger }

func (l LogMailer) Send(ctx context.Context, m Message) error {
	l.Log.InfoContext(ctx, "email (not sent, local mailer)", "to", m.To, "subject", m.Subject, "text", m.Text)
	return nil
}

// BrevoMailer sends through Brevo's transactional email API (EU).
type BrevoMailer struct {
	APIKey    string
	FromEmail string
	FromName  string
	Endpoint  string // defaults to https://api.brevo.com/v3/smtp/email
	Client    *http.Client
}

func (b BrevoMailer) Send(ctx context.Context, m Message) error {
	endpoint := b.Endpoint
	if endpoint == "" {
		endpoint = "https://api.brevo.com/v3/smtp/email"
	}
	type party struct {
		Email string `json:"email"`
		Name  string `json:"name,omitempty"`
	}
	body, err := json.Marshal(struct {
		Sender      party   `json:"sender"`
		To          []party `json:"to"`
		Subject     string  `json:"subject"`
		TextContent string  `json:"textContent"`
		HTMLContent string  `json:"htmlContent"`
	}{party{b.FromEmail, b.FromName}, []party{{Email: m.To}}, m.Subject, m.Text, m.HTML})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("api-key", b.APIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := b.Client.Do(req)
	if err != nil {
		return fmt.Errorf("brevo: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("brevo: status %d: %s", resp.StatusCode, detail)
	}
	return nil
}

type codeEmailText struct{ subject, intro, expiry, ignore string }

var codeEmailTexts = map[string]codeEmailText{
	"en": {
		subject: "Your Pay Rent sign-in code: %s",
		intro:   "Enter this code in the Pay Rent app to sign in:",
		expiry:  "The code is valid for 10 minutes.",
		ignore:  "If you did not ask for it, ignore this email: nobody can sign in without the code.",
	},
	"uk": {
		subject: "Код для входу в Pay Rent: %s",
		intro:   "Введіть цей код у застосунку Pay Rent, щоб увійти:",
		expiry:  "Код дійсний 10 хвилин.",
		ignore:  "Якщо ви його не запитували, просто проігноруйте лист: без коду ніхто не увійде.",
	},
	"ru": {
		subject: "Код для входа в Pay Rent: %s",
		intro:   "Введите этот код в приложении Pay Rent, чтобы войти:",
		expiry:  "Код действует 10 минут.",
		ignore:  "Если вы его не запрашивали, просто проигнорируйте письмо: без кода никто не войдёт.",
	},
}

func codeEmail(to, locale, code string) Message {
	t, ok := codeEmailTexts[locale]
	if !ok {
		t = codeEmailTexts["en"]
	}
	text := fmt.Sprintf("%s\n\n%s\n\n%s\n%s\n", t.intro, code, t.expiry, t.ignore)
	htmlBody := fmt.Sprintf(`<p>%s</p><p style="font-size:28px;font-weight:bold;letter-spacing:6px">%s</p><p>%s<br>%s</p>`,
		html.EscapeString(t.intro), code, html.EscapeString(t.expiry), html.EscapeString(t.ignore))
	return Message{To: to, Subject: fmt.Sprintf(t.subject, code), Text: text, HTML: htmlBody}
}
