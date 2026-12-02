package api

import (
	"errors"
	"html/template"
	"net/http"
	"time"

	"github.com/timallfrey/tbs-sim/internal/alarms"
	"github.com/timallfrey/tbs-sim/internal/app"
	"github.com/timallfrey/tbs-sim/internal/notify"
)

// Notifications (PLAN.md §19): rosters (Site Admin), test sends, the bench
// outbox, the remote "acknowledged, responding" page, and the mine
// interface's alarm data set.

// WithOutbox shows the bench outbox (messages for channels with no gateway).
func (s *Server) WithOutbox(o *notify.Outbox) *Server {
	s.outbox = o
	return s
}

func (s *Server) rosterList(w http.ResponseWriter, _ *http.Request) {
	rs := s.app.Rosters()
	if rs == nil {
		rs = []notify.Roster{}
	}
	writeJSON(w, http.StatusOK, rs)
}

func (s *Server) rosterSet(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Rosters []notify.Roster `json:"rosters"`
		Reason  string          `json:"reason"`
	}
	if !decode(w, r, &body) {
		return
	}
	if err := s.app.SetRosters(r.Context(), userOf(r), body.Rosters, body.Reason); err != nil {
		writeSettingError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.app.Rosters())
}

func (s *Server) rosterTest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Roster string `json:"roster"`
	}
	if !decode(w, r, &body) {
		return
	}
	if err := s.app.TestRoster(userOf(r), body.Roster); err != nil {
		writeSettingError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"result": "queued"})
}

func (s *Server) outboxList(w http.ResponseWriter, _ *http.Request) {
	es := []notify.OutboxEntry{}
	if s.outbox != nil {
		es = s.outbox.Entries()
	}
	writeJSON(w, http.StatusOK, es)
}

var respondPage = template.Must(template.New("respond").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Tube bundle alarm</title>
<style>body{font-family:system-ui,sans-serif;background:#0b0f14;color:#d5dde6;max-width:30rem;margin:2rem auto;padding:0 1rem}
.box{border:1px solid #3d4856;border-radius:6px;padding:1rem}button{font:inherit;padding:.6rem 1rem;border-radius:5px;border:1px solid #7aa2f7;background:#23395d;color:#fff}
.muted{color:#8b98a9}</style></head><body>
<h1>Tube bundle alarm</h1>
{{if .Done}}<div class="box"><p>{{.Done}}</p></div>
{{else if .Alarm}}<div class="box"><p><b>{{.Alarm}}</b></p>
<form method="post"><button>Acknowledge: I'm responding ({{.Contact}})</button></form>
<p class="muted">This acknowledges the alarm in your name. Clearing and shelving are done at the control room HMI.</p></div>
{{else}}<div class="box"><p>This link has expired or was already used.</p></div>{{end}}
</body></html>`))

// respond serves the link in a notification. GET shows the alarm; POST
// acknowledges it as "responding". The token in the link is the only
// credential, it works once, and it can do nothing else.
func (s *Server) respond(w http.ResponseWriter, r *http.Request) {
	tok := r.PathValue("token")
	data := struct{ Alarm, Contact, Done string }{}
	if r.Method == http.MethodPost {
		msg, who, _ := s.app.RespondInfo(tok)
		if err := s.app.Respond(tok); err != nil {
			if errors.Is(err, app.ErrBadSetting) {
				w.WriteHeader(http.StatusGone)
			} else {
				data.Done = "Couldn't acknowledge: " + err.Error()
			}
		} else {
			data.Done = "Acknowledged, responding: " + msg + " (" + who + "). Thank you."
		}
	} else {
		data.Alarm, data.Contact, _ = s.app.RespondInfo(tok)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	respondPage.Execute(w, data)
}

// interfaceAlarm is one alarm as the mine control room sees it.
type interfaceAlarm struct {
	ID       string    `json:"id"`
	Priority int       `json:"priority"` // 1 alarm, 2 warning
	Severity string    `json:"severity"`
	State    string    `json:"state"` // active_unacked, active_acked, cleared_unacked, shelved, suppressed
	Point    string    `json:"point,omitempty"`
	Bank     string    `json:"bank,omitempty"`
	Message  string    `json:"message"`
	Raised   time.Time `json:"raised_at"`
}

// mineInterface is the published "Norditech TBS mine interface" data set
// (PLAN.md §9, §19 layer 3): system health and every alarm with its state
// and priority, for the site PLC / control room. PoC: JSON over HTTP; the
// site PLC mapping comes later.
func (s *Server) mineInterface(w http.ResponseWriter, _ *http.Request) {
	st := s.app.State()
	now := time.Now().UTC()
	out := struct {
		Site    string           `json:"site"`
		Time    time.Time        `json:"time"`
		PLCOK   bool             `json:"plc_comms_ok"`
		InSync  bool             `json:"config_in_sync"`
		Alarms  []interfaceAlarm `json:"alarms"`
		Highest int              `json:"highest_priority"` // 0 none
		Unacked int              `json:"unacked"`
		// LastResort is the PLC's last-resort layer as the server sees it.
		// The site PLC also reads the PLC's own TBS_SiteIF, which keeps
		// working without the server.
		LastResort struct {
			AnyActive bool `json:"any_active"`
			Points    int  `json:"points"`
		} `json:"last_resort"`
	}{Site: st.Site, Time: now, PLCOK: st.PLC.CommsOK, InSync: st.Config.InSync, Alarms: []interfaceAlarm{}}
	out.LastResort.AnyActive, out.LastResort.Points = st.LastResort.AnyActive, st.LastResort.Points
	for _, a := range s.app.Alarms() {
		state := "cleared_unacked"
		switch {
		case a.Suppressed != "":
			state = "suppressed"
		case a.Shelved(now):
			state = "shelved"
		case a.Active && !a.Acked:
			state = "active_unacked"
		case a.Active:
			state = "active_acked"
		}
		p := interfacePriority(a.Severity)
		out.Alarms = append(out.Alarms, interfaceAlarm{ID: a.ID, Priority: p, Severity: string(a.Severity), State: state, Point: a.Point, Bank: a.Bank, Message: a.Message, Raised: a.RaisedAt})
		if state == "active_unacked" || state == "active_acked" {
			if out.Highest == 0 || p < out.Highest {
				out.Highest = p
			}
		}
		if !a.Acked && state != "suppressed" && state != "shelved" {
			out.Unacked++
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// interfacePriority is an alarm's priority in the mine interface data set:
// 1 critical (the PLC's last-resort limits), 2 alarm, 3 warning.
func interfacePriority(s alarms.Severity) int { return 4 - alarms.Rank(s) }
