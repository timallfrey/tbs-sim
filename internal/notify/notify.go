// Package notify sends alarm notifications to people off the HMI (PLAN.md
// §19, layer 2): rosters of contacts by SMS, email or webhook, escalating
// through tiers while an alarm stays unacknowledged. A failed delivery is
// reported so the app can raise it as an alarm in its own right. Each
// message carries a link for a remote "acknowledged, responding"; clearing
// and shelving stay at the HMI.
package notify

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Channels.
const (
	ChannelSMS     = "sms"
	ChannelEmail   = "email"
	ChannelWebhook = "webhook"
)

// Contact is one person or system to notify.
type Contact struct {
	Name    string `json:"name"`
	Channel string `json:"channel"`
	Address string `json:"address"` // phone number, email address, or https URL
}

func (c Contact) key() string { return c.Channel + ":" + c.Address }

// Tier is a step of escalation: these contacts, once an alarm has been
// unacknowledged for AfterMin minutes (0 = at once).
type Tier struct {
	AfterMin int       `json:"after_min"`
	Contacts []Contact `json:"contacts"`
}

// Roster is who hears about which alarms, and how it escalates.
type Roster struct {
	Name        string `json:"name"`
	MinSeverity string `json:"min_severity"` // warning or alarm
	Tiers       []Tier `json:"tiers"`
}

var (
	phone = regexp.MustCompile(`^\+?[0-9 ]{8,16}$`)
	email = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
)

// Validate checks rosters: names, severities, known channels, plausible
// addresses, at least one contact per tier, tiers in time order.
func Validate(rs []Roster) error {
	var errs []error
	bad := func(f string, a ...any) { errs = append(errs, fmt.Errorf(f, a...)) }
	names := map[string]bool{}
	for i, r := range rs {
		p := fmt.Sprintf("roster %d", i+1)
		if strings.TrimSpace(r.Name) == "" || names[r.Name] {
			bad("%s: a unique name is required", p)
		}
		names[r.Name] = true
		if sevRank(r.MinSeverity) == 0 {
			bad("%s: min_severity is warning, alarm or critical (last-resort limits only)", r.Name)
		}
		if len(r.Tiers) == 0 {
			bad("%s: at least one tier", r.Name)
		}
		for j, t := range r.Tiers {
			tp := fmt.Sprintf("%s tier %d", r.Name, j+1)
			if t.AfterMin < 0 || j > 0 && t.AfterMin <= r.Tiers[j-1].AfterMin {
				bad("%s: after_min must increase from tier to tier", tp)
			}
			if len(t.Contacts) == 0 {
				bad("%s: at least one contact", tp)
			}
			for _, c := range t.Contacts {
				switch c.Channel {
				case ChannelSMS:
					if !phone.MatchString(c.Address) {
						bad("%s: %q is not a phone number", tp, c.Address)
					}
				case ChannelEmail:
					if !email.MatchString(c.Address) {
						bad("%s: %q is not an email address", tp, c.Address)
					}
				case ChannelWebhook:
					u, err := url.Parse(c.Address)
					if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
						bad("%s: %q is not an http(s) URL", tp, c.Address)
					}
				default:
					bad("%s: channel %q (sms, email, webhook)", tp, c.Channel)
				}
				if strings.TrimSpace(c.Name) == "" {
					bad("%s: every contact needs a name", tp)
				}
			}
		}
	}
	return errors.Join(errs...)
}

// Alarm is what the engine needs to know about an alarm.
type Alarm struct {
	ID       string
	Severity string // warning, alarm
	Message  string
	RaisedAt time.Time
	// Quiet: acknowledged, shelved, suppressed or cleared. Nothing (more)
	// is sent for it.
	Quiet bool
}

// Message is one notification to one contact.
type Message struct {
	AlarmID    string    `json:"alarm_id"`
	Severity   string    `json:"severity"`
	Text       string    `json:"text"`
	RespondURL string    `json:"respond_url,omitempty"`
	Roster     string    `json:"roster"`
	Tier       int       `json:"tier"` // 1-based
	Contact    Contact   `json:"contact"`
	Site       string    `json:"site"`
	Time       time.Time `json:"time"`
	Test       bool      `json:"test,omitempty"`
}

// Sender delivers on one channel.
type Sender interface {
	Send(ctx context.Context, m Message) error
}

// Result is a delivery outcome, for the app's events and alarms.
type Result struct {
	Message Message
	Err     error
	Tries   int
}

// Response is a remote "acknowledged, responding".
type Response struct {
	AlarmID string
	Contact Contact
}

type token struct {
	Response
	expires time.Time
}

// Engine decides what to send, and sends it.
type Engine struct {
	mu      sync.Mutex
	site    string
	base    string // public URL of the server, for respond links
	rosters []Roster
	senders map[string]Sender
	sent    map[string]bool   // alarm id|raised|severity|roster|tier
	failing map[string]string // contact key → last error
	tokens  map[string]token
	queue   chan Message
	onDone  func(Result)
	retry   time.Duration
}

// New makes an engine. onDone hears every delivery result (from the
// sending goroutine).
func New(site, baseURL string, senders map[string]Sender, onDone func(Result)) *Engine {
	return &Engine{site: site, base: strings.TrimRight(baseURL, "/"), senders: senders, sent: map[string]bool{},
		failing: map[string]string{}, tokens: map[string]token{}, queue: make(chan Message, 256), onDone: onDone, retry: 2 * time.Second}
}

// SetRetry sets the delay between delivery tries (2 s, then 4 s).
func (e *Engine) SetRetry(d time.Duration) { e.retry = d }

// SetRosters replaces the rosters (already validated).
func (e *Engine) SetRosters(rs []Roster) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.rosters = slices.Clone(rs)
}

// Rosters returns the rosters in force.
func (e *Engine) Rosters() []Roster {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.rosters)
}

func sevRank(s string) int {
	switch s {
	case "critical": // the PLC's last-resort limits
		return 3
	case "alarm":
		return 2
	case "warning":
		return 1
	}
	return 0
}

// Evaluate queues what is due: for each loud alarm, each roster tier whose
// delay has passed since the alarm was raised, once. An escalation to a
// higher severity counts as new. It returns how many messages it queued.
func (e *Engine) Evaluate(now time.Time, alarms []Alarm) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	live := map[string]bool{}
	for _, a := range alarms {
		if a.Quiet {
			continue
		}
		for _, r := range e.rosters {
			if sevRank(a.Severity) < sevRank(r.MinSeverity) {
				continue
			}
			for ti, t := range r.Tiers {
				key := fmt.Sprintf("%s|%d|%s|%s|%d", a.ID, a.RaisedAt.UnixNano(), a.Severity, r.Name, ti)
				live[key] = true
				if e.sent[key] || now.Sub(a.RaisedAt) < time.Duration(t.AfterMin)*time.Minute {
					continue
				}
				e.sent[key] = true
				for _, c := range t.Contacts {
					m := Message{AlarmID: a.ID, Severity: a.Severity, Text: a.Message, Roster: r.Name, Tier: ti + 1, Contact: c, Site: e.site, Time: now}
					m.RespondURL = e.newToken(Response{AlarmID: a.ID, Contact: c}, now)
					select {
					case e.queue <- m:
						n++
					default: // queue full: reported as a failure
						go e.done(Result{Message: m, Err: errors.New("notification queue full")})
					}
				}
			}
		}
	}
	for k := range e.sent { // forget alarms that went quiet, so a new raise notifies again
		if !live[k] {
			delete(e.sent, k)
		}
	}
	return n
}

// Test sends a test message to every contact of a roster.
func (e *Engine) Test(roster string, now time.Time) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range e.rosters {
		if r.Name != roster {
			continue
		}
		for ti, t := range r.Tiers {
			for _, c := range t.Contacts {
				e.queue <- Message{AlarmID: "test", Severity: "warning", Text: "Test notification from the tube bundle system: no alarm.", Roster: r.Name, Tier: ti + 1, Contact: c, Site: e.site, Time: now, Test: true}
			}
		}
		return nil
	}
	return fmt.Errorf("no roster %q", roster)
}

// newToken makes a respond link. Tokens live 24 h of wall time (alarm
// times follow the PLC clock, which an accelerated bench runs fast).
func (e *Engine) newToken(r Response, _ time.Time) string {
	if e.base == "" {
		return ""
	}
	now := time.Now().UTC()
	b := make([]byte, 16)
	rand.Read(b)
	t := hex.EncodeToString(b)
	e.tokens[t] = token{r, now.Add(24 * time.Hour)}
	for k, v := range e.tokens {
		if now.After(v.expires) {
			delete(e.tokens, k)
		}
	}
	return e.base + "/respond/" + t
}

// Peek returns what a respond token is for, without using it.
func (e *Engine) Peek(tok string, now time.Time) (Response, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	t, ok := e.tokens[tok]
	return t.Response, ok && now.Before(t.expires)
}

// Respond uses a respond token (once).
func (e *Engine) Respond(tok string, now time.Time) (Response, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	t, ok := e.tokens[tok]
	delete(e.tokens, tok)
	return t.Response, ok && now.Before(t.expires)
}

// Failing returns contacts whose last delivery failed, with the error.
func (e *Engine) Failing() map[string]string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := map[string]string{}
	for k, v := range e.failing {
		out[k] = v
	}
	return out
}

// Run sends queued messages until ctx ends, trying each up to 3 times.
func (e *Engine) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-e.queue:
			s := e.senders[m.Contact.Channel]
			var err error
			tries := 0
			for tries < 3 {
				tries++
				if s == nil {
					err = fmt.Errorf("no sender for channel %q", m.Contact.Channel)
					break
				}
				sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				err = s.Send(sctx, m)
				cancel()
				if err == nil || ctx.Err() != nil {
					break
				}
				select {
				case <-ctx.Done():
				case <-time.After(e.retry * time.Duration(tries)):
				}
			}
			e.done(Result{Message: m, Err: err, Tries: tries})
		}
	}
}

func (e *Engine) done(r Result) {
	e.mu.Lock()
	if r.Err != nil {
		e.failing[r.Message.Contact.key()] = fmt.Sprintf("%s (%s): %v", r.Message.Contact.Name, r.Message.Contact.key(), r.Err)
	} else {
		delete(e.failing, r.Message.Contact.key())
	}
	e.mu.Unlock()
	if e.onDone != nil {
		e.onDone(r)
	}
}
