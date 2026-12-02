package notify

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

type rec struct {
	mu   sync.Mutex
	msgs []Message
	fail error
}

func (r *rec) Send(_ context.Context, m Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail != nil {
		return r.fail
	}
	r.msgs = append(r.msgs, m)
	return nil
}

func (r *rec) n() int { r.mu.Lock(); defer r.mu.Unlock(); return len(r.msgs) }

func TestValidate(t *testing.T) {
	ok := []Roster{{Name: "Shift", MinSeverity: "alarm", Tiers: []Tier{
		{AfterMin: 0, Contacts: []Contact{{"Control room", ChannelWebhook, "https://scada.example/hook"}}},
		{AfterMin: 10, Contacts: []Contact{{"Undermanager", ChannelSMS, "+61 400 000 000"}, {"Vent officer", ChannelEmail, "vo@mine.example"}}},
	}}}
	if err := Validate(ok); err != nil {
		t.Fatal(err)
	}
	bad := []Roster{{Name: "", MinSeverity: "loud", Tiers: []Tier{
		{AfterMin: 5, Contacts: []Contact{{"A", ChannelSMS, "call me"}}},
		{AfterMin: 5, Contacts: []Contact{{"", ChannelEmail, "nope"}, {"C", "pigeon", "x"}}},
	}}}
	err := Validate(bad)
	for _, want := range []string{"unique name", "min_severity", "not a phone number", "must increase", "not an email address", "pigeon", "needs a name"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in %v", want, err)
		}
	}
}

// Tier 1 at once, tier 2 after its delay, once each; quiet alarms send
// nothing; an escalation notifies again; a re-raise notifies again.
func TestEscalation(t *testing.T) {
	sms, hook := &rec{}, &rec{}
	var mu sync.Mutex
	var results []Result
	e := New("Bench Mine", "http://hmi.example", map[string]Sender{ChannelSMS: sms, ChannelWebhook: hook}, func(r Result) {
		mu.Lock()
		results = append(results, r)
		mu.Unlock()
	})
	e.SetRosters([]Roster{{Name: "Shift", MinSeverity: "warning", Tiers: []Tier{
		{AfterMin: 0, Contacts: []Contact{{"Control", ChannelWebhook, "http://x/hook"}}},
		{AfterMin: 10, Contacts: []Contact{{"UM", ChannelSMS, "+61400000000"}}},
	}}})
	a := Alarm{ID: "P03:co_ppm", Severity: "warning", Message: "P03 CO 35 ppm", RaisedAt: t0}
	if n := e.Evaluate(t0, []Alarm{a}); n != 1 {
		t.Errorf("at raise: %d queued", n)
	}
	if n := e.Evaluate(t0.Add(5*time.Minute), []Alarm{a}); n != 0 {
		t.Errorf("before tier 2: %d", n)
	}
	if n := e.Evaluate(t0.Add(11*time.Minute), []Alarm{a}); n != 1 {
		t.Errorf("tier 2: %d", n)
	}
	if n := e.Evaluate(t0.Add(12*time.Minute), []Alarm{a}); n != 0 {
		t.Errorf("repeat: %d", n)
	}
	a.Severity = "alarm" // escalated
	if n := e.Evaluate(t0.Add(13*time.Minute), []Alarm{a}); n != 2 {
		t.Errorf("escalation: %d", n)
	}
	q := a
	q.Quiet = true
	if n := e.Evaluate(t0.Add(14*time.Minute), []Alarm{q}); n != 0 {
		t.Errorf("acknowledged: %d", n)
	}
	a.RaisedAt, a.Severity = t0.Add(20*time.Minute), "warning" // raised again later
	if n := e.Evaluate(t0.Add(20*time.Minute), []Alarm{a}); n != 1 {
		t.Errorf("re-raise: %d", n)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.Run(ctx)
	for end := time.Now().Add(2 * time.Second); hook.n()+sms.n() < 5 && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
	}
	if hook.n() != 3 || sms.n() != 2 {
		t.Fatalf("sent: webhook %d sms %d", hook.n(), sms.n())
	}
	m := sms.msgs[0]
	if m.Tier != 2 || !strings.HasPrefix(m.RespondURL, "http://hmi.example/respond/") || !strings.Contains(Text(m), "escalation, tier 2") {
		t.Errorf("message %+v / %s", m, Text(m))
	}
	tok := strings.TrimPrefix(m.RespondURL, "http://hmi.example/respond/")
	if r, ok := e.Respond(tok, t0.Add(30*time.Minute)); !ok || r.AlarmID != "P03:co_ppm" || r.Contact.Name != "UM" {
		t.Errorf("respond %+v %v", r, ok)
	}
	if _, ok := e.Respond(tok, t0.Add(31*time.Minute)); ok {
		t.Error("a respond token works once")
	}
}

// A failed delivery is retried, then reported, and clears when a later
// delivery to the same contact works.
func TestFailures(t *testing.T) {
	hook := &rec{fail: errors.New("connection refused")}
	done := make(chan Result, 4)
	e := New("Bench", "", map[string]Sender{ChannelWebhook: hook}, func(r Result) { done <- r })
	e.retry = time.Millisecond
	e.SetRosters([]Roster{{Name: "R", MinSeverity: "alarm", Tiers: []Tier{{Contacts: []Contact{{"Control", ChannelWebhook, "http://x"}}}}}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.Run(ctx)
	e.Evaluate(t0, []Alarm{{ID: "a", Severity: "alarm", RaisedAt: t0}})
	r := <-done
	if r.Err == nil || r.Tries != 3 || len(e.Failing()) != 1 {
		t.Fatalf("failure: %+v %v", r, e.Failing())
	}
	hook.mu.Lock()
	hook.fail = nil
	hook.mu.Unlock()
	if err := e.Test("R", t0); err != nil {
		t.Fatal(err)
	}
	if r := <-done; r.Err != nil || len(e.Failing()) != 0 {
		t.Errorf("recovery: %+v %v", r, e.Failing())
	}
}

func TestWebhookAndOutbox(t *testing.T) {
	var got Message
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&got)
	}))
	defer srv.Close()
	m := Message{AlarmID: "x", Severity: "alarm", Text: "CH4 2.1 %", Contact: Contact{"C", ChannelWebhook, srv.URL}, Site: "S"}
	if err := (Webhook{}).Send(context.Background(), m); err != nil || got.Text != "CH4 2.1 %" {
		t.Errorf("webhook %v %+v", err, got)
	}
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }))
	defer bad.Close()
	m.Contact.Address = bad.URL
	if err := (Webhook{}).Send(context.Background(), m); err == nil {
		t.Error("500 accepted")
	}
	var o Outbox
	o.Send(context.Background(), Message{Severity: "alarm", Text: "hello", Contact: Contact{"UM", ChannelSMS, "+61400000000"}, Site: "S"})
	if es := o.Entries(); len(es) != 1 || !strings.Contains(es[0].Text, "S ALARM: hello") || es[0].To != "UM <+61400000000>" {
		t.Errorf("outbox %+v", es)
	}
}
