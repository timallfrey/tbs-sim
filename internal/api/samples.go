package api

import (
	"encoding/base64"
	"errors"
	"html/template"
	"io"
	"net/http"
	"strings"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"github.com/timallfrey/tbs-sim/internal/app"
	"github.com/timallfrey/tbs-sim/internal/historian"
)

// Bag/GC samples and lab results (PLAN.md §9, M6).

func writeSampleError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, historian.ErrNotFound):
		writeError(w, http.StatusNotFound, "no such sample")
	case errors.Is(err, app.ErrSample), errors.Is(err, app.ErrBadCommand):
		writeError(w, http.StatusUnprocessableEntity, strings.TrimPrefix(err.Error(), "sample: "))
	case errors.Is(err, app.ErrNoAck):
		writeError(w, http.StatusGatewayTimeout, "no acknowledgement from the PLC: the route may not have been set")
	default:
		writeError(w, http.StatusBadGateway, err.Error())
	}
}

func (s *Server) sampleList(w http.ResponseWriter, r *http.Request) {
	ls, err := s.app.Store().SamplesList(r.Context(), r.URL.Query().Get("point"), "", 200)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if ls == nil {
		ls = []historian.Sample{}
	}
	writeJSON(w, http.StatusOK, ls)
}

func (s *Server) sampleRequest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Kind  string `json:"kind"`
		Point string `json:"point"`
		Note  string `json:"note"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Kind == "" {
		body.Kind = historian.SampleBag
	}
	smp, err := s.app.RequestSample(r.Context(), userOf(r), body.Kind, body.Point, body.Note)
	if err != nil {
		writeSampleError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, smp)
}

func (s *Server) sampleDetail(w http.ResponseWriter, r *http.Request) {
	d, err := s.app.SampleDetail(r.Context(), r.PathValue("id"))
	if err != nil {
		writeSampleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) sampleFill(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Note string `json:"note"`
	}
	if !decode(w, r, &body) {
		return
	}
	smp, err := s.app.FillSample(r.Context(), userOf(r), r.PathValue("id"), body.Note)
	if err != nil {
		writeSampleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, smp)
}

func (s *Server) sampleCancel(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Reason string `json:"reason"`
	}
	if !decode(w, r, &body) {
		return
	}
	if err := s.app.CancelSample(r.Context(), userOf(r), r.PathValue("id"), body.Reason); err != nil {
		writeSampleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"result": "cancelled"})
}

func (s *Server) sampleEndRoute(w http.ResponseWriter, r *http.Request) {
	if err := s.app.EndSampleRoute(r.Context(), userOf(r), r.PathValue("id")); err != nil {
		writeSampleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"result": "route ended"})
}

func (s *Server) sampleResult(w http.ResponseWriter, r *http.Request) {
	var e app.LabEntry
	if !decode(w, r, &e) {
		return
	}
	e.SampleID = r.PathValue("id")
	v, err := s.app.AddLabResult(r.Context(), userOf(r), e)
	if err != nil {
		writeSampleError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, v)
}

// labImport takes a CSV body; ?file= names it for the record, ?tz= is the
// zone for local times in it (default Australia/Brisbane: sites are in
// Australia; RFC 3339 times carry their own offset).
func (s *Server) labImport(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, err.Error())
		return
	}
	tz := r.URL.Query().Get("tz")
	if tz == "" {
		tz = "Australia/Brisbane"
	}
	zone, err := time.LoadLocation(tz)
	if err != nil {
		writeError(w, http.StatusBadRequest, "tz: "+err.Error())
		return
	}
	rows, err := s.app.ImportLabCSV(r.Context(), userOf(r), r.URL.Query().Get("file"), data, zone)
	if err != nil {
		writeSampleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

func (s *Server) pointLab(w http.ResponseWriter, r *http.Request) {
	if s.app.Config().Point(r.PathValue("id")) == nil {
		writeError(w, http.StatusNotFound, "unknown point")
		return
	}
	rs, err := s.app.PointLab(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rs)
}

var labelPage = template.Must(template.New("label").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>{{.ID}}</title>
<style>
 body{font-family:system-ui,sans-serif;margin:0;padding:12px;color:#000;background:#fff}
 .label{width:90mm;border:1px solid #000;padding:4mm;display:grid;grid-template-columns:32mm 1fr;gap:3mm}
 .id{font:700 16pt ui-monospace,monospace;grid-column:1/3}
 img{width:32mm;height:32mm;image-rendering:pixelated}
 dl{margin:0;display:grid;grid-template-columns:auto 1fr;gap:1mm 3mm;font-size:9pt}
 dt{color:#444} dd{margin:0}
 .sig{grid-column:1/3;font-size:9pt;border-top:1px dashed #000;padding-top:2mm}
 .sig div{display:flex;gap:2mm;margin-top:3mm}.sig span{flex:1;border-bottom:1px solid #000}
 @media print{.noprint{display:none}}
</style></head><body>
<p class="noprint"><button onclick="print()">Print label</button></p>
<div class="label">
 <div class="id">{{.ID}}</div>
 <img alt="QR code {{.ID}}" src="data:image/png;base64,{{.QR}}">
 <dl>
  <dt>Site</dt><dd>{{.Site}}</dd>
  <dt>Point</dt><dd>{{.Point}} {{.PointName}}</dd>
  <dt>Kind</dt><dd>{{.Kind}}</dd>
  <dt>Filled</dt><dd>{{.Filled}}</dd>
  <dt>By</dt><dd>{{.By}}</dd>
 </dl>
 <div class="sig">Chain of custody
  <div>Received by<span></span>Date<span></span></div>
  <div>Analysed by<span></span>Lab ID<span></span></div>
 </div>
</div></body></html>`))

// sampleLabel is a printable chain-of-custody label: the sample ID in text
// and as a QR code (TBS|site|ID|point|fill time), the point, fill time
// (site local time) and who filled it, and lines for the lab to sign.
func (s *Server) sampleLabel(w http.ResponseWriter, r *http.Request) {
	d, err := s.app.SampleDetail(r.Context(), r.PathValue("id"))
	if err != nil {
		writeSampleError(w, err)
		return
	}
	site := s.app.Config().Site
	filled, fillISO := "not filled yet", ""
	if d.FilledAt != nil {
		loc, _ := time.LoadLocation("Australia/Brisbane")
		filled = d.FilledAt.In(loc).Format("2006-01-02 15:04 MST")
		fillISO = d.FilledAt.UTC().Format(time.RFC3339)
	}
	png, err := qrcode.Encode(strings.Join([]string{"TBS", site.ID, d.ID, d.PointID, fillISO}, "|"), qrcode.Medium, 256)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	labelPage.Execute(w, map[string]string{
		"ID": d.ID, "QR": base64.StdEncoding.EncodeToString(png), "Site": site.Name, "Point": d.PointID, "PointName": d.PointName,
		"Kind": map[string]string{historian.SampleBag: "Bag sample", historian.SampleGC: "Direct GC"}[d.Kind], "Filled": filled, "By": d.FilledBy,
	})
}
