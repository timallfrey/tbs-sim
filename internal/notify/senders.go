package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/smtp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Webhook posts the message as JSON to the contact's URL.
type Webhook struct{ Client *http.Client }

func (w Webhook) Send(ctx context.Context, m Message) error {
	return postJSON(ctx, w.Client, m.Contact.Address, m)
}

func postJSON(ctx context.Context, c *http.Client, url string, v any) error {
	if c == nil {
		c = http.DefaultClient
	}
	b, _ := json.Marshal(v)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s answered %s", url, resp.Status)
	}
	return nil
}

// SMSGateway posts {to, text} to an SMS gateway's HTTP API.
type SMSGateway struct {
	URL    string
	Client *http.Client
}

func (g SMSGateway) Send(ctx context.Context, m Message) error {
	return postJSON(ctx, g.Client, g.URL, map[string]string{"to": m.Contact.Address, "text": Text(m)})
}

// Email sends through an SMTP relay (no auth: a site relay on the TBS network).
type Email struct {
	Addr string // host:port
	From string
}

func (e Email) Send(_ context.Context, m Message) error {
	subj := fmt.Sprintf("[%s] %s %s", m.Site, strings.ToUpper(m.Severity), m.AlarmID)
	body := fmt.Sprintf("To: %s\r\nFrom: %s\r\nSubject: %s\r\n\r\n%s\r\n", m.Contact.Address, e.From, subj, Text(m))
	return smtp.SendMail(e.Addr, nil, e.From, []string{m.Contact.Address}, []byte(body))
}

// Text is a message as plain text (SMS, email).
func Text(m Message) string {
	s := fmt.Sprintf("%s %s: %s", m.Site, strings.ToUpper(m.Severity), m.Text)
	if m.Tier > 1 {
		s += fmt.Sprintf(" (escalation, tier %d)", m.Tier)
	}
	if m.RespondURL != "" {
		s += " Acknowledge and say you're responding: " + m.RespondURL
	}
	return s
}

// Outbox stands in for a channel with no gateway configured: it keeps the
// messages for the HMI to show (bench), and sends nothing.
type Outbox struct {
	mu   sync.Mutex
	msgs []OutboxEntry
}

// OutboxEntry is one message that would have been sent.
type OutboxEntry struct {
	Time    time.Time `json:"time"`
	Channel string    `json:"channel"`
	To      string    `json:"to"`
	Text    string    `json:"text"`
}

func (o *Outbox) Send(_ context.Context, m Message) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.msgs = append(o.msgs, OutboxEntry{Time: m.Time, Channel: m.Contact.Channel, To: m.Contact.Name + " <" + m.Contact.Address + ">", Text: Text(m)})
	if len(o.msgs) > 200 {
		o.msgs = o.msgs[len(o.msgs)-200:]
	}
	return nil
}

// Entries returns the newest first.
func (o *Outbox) Entries() []OutboxEntry {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := slices.Clone(o.msgs)
	slices.Reverse(out)
	return out
}
