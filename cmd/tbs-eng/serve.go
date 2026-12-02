package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/timallfrey/tbs-sim/internal/cfgpkg"
	"github.com/timallfrey/tbs-sim/internal/design"
	"github.com/timallfrey/tbs-sim/internal/eng"
	"github.com/timallfrey/tbs-sim/internal/pid"
	"github.com/timallfrey/tbs-sim/internal/sim/scenario"
)

// serve runs the Engineering Tool's web UI and its API. It is an internal
// Norditech tool: it listens on localhost by default and has no login.
func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:8092", "HTTP listen address (keep it local: the tool has no login)")
	specDir := fs.String("specs", "specs", "directory of specs (*.yaml)")
	scenDir := fs.String("scenarios", "scenarios", "directory of sim scenarios for the sim test")
	key := fs.String("key", cfgpkg.DevKeyPath(), "signing key for exported packages")
	web := fs.String("web", "web/dist-eng", "built Engineering Tool UI (empty = API only; make eng-web for the dev server)")
	fs.Parse(args)
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	t := &engAPI{specDir: *specDir, scenDir: *scenDir, keyPath: *key}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/designs", t.designs)
	mux.HandleFunc("GET /api/specs", t.specs)
	mux.HandleFunc("GET /api/specs/{name}", t.loadSpec)
	mux.HandleFunc("PUT /api/specs/{name}", t.saveSpec)
	mux.HandleFunc("POST /api/preview", t.preview)
	mux.HandleFunc("GET /api/scenarios", t.scenarios)
	mux.HandleFunc("POST /api/simtest", t.simtest)
	mux.HandleFunc("POST /api/export", t.export)
	if *web != "" {
		if _, err := os.Stat(filepath.Join(*web, "index.html")); err == nil {
			mux.Handle("GET /", http.FileServer(http.Dir(*web)))
			log.Info("serving the Engineering Tool UI", "dir", *web)
		} else {
			log.Info("no built UI; API only (make eng-build, or make eng-web for the dev server)", "dir", *web)
		}
	}
	log.Info("tbs-eng", "listen", *listen, "specs", *specDir, "key", *key)
	srv := &http.Server{Addr: *listen, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	return srv.ListenAndServe()
}

type engAPI struct {
	specDir, scenDir, keyPath string
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func (t *engAPI) designs(w http.ResponseWriter, _ *http.Request) {
	ds, err := design.All()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, ds)
}

var specName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

func (t *engAPI) specPath(name string) (string, error) {
	if !specName.MatchString(name) {
		return "", fmt.Errorf("bad spec name %q: lower-case letters, digits, - and _", name)
	}
	return filepath.Join(t.specDir, name+".yaml"), nil
}

func (t *engAPI) specs(w http.ResponseWriter, _ *http.Request) {
	files, _ := filepath.Glob(filepath.Join(t.specDir, "*.yaml"))
	names := []string{}
	for _, f := range files {
		names = append(names, strings.TrimSuffix(filepath.Base(f), ".yaml"))
	}
	writeJSON(w, http.StatusOK, names)
}

func (t *engAPI) loadSpec(w http.ResponseWriter, r *http.Request) {
	p, err := t.specPath(r.PathValue("name"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	b, err := os.ReadFile(p)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	s, err := eng.ParseSpec(b)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	writeJSON(w, http.StatusOK, s)
}

func readSpec(r *http.Request) (*eng.Spec, error) {
	var s eng.Spec
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("spec: %w", err)
	}
	return &s, nil
}

func (t *engAPI) saveSpec(w http.ResponseWriter, r *http.Request) {
	p, err := t.specPath(r.PathValue("name"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s, err := readSpec(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	b, err := s.Marshal()
	if err == nil {
		err = os.WriteFile(p, b, 0o644)
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"saved": p})
}

// previewResult is everything generated from a spec, or why it can't be.
type previewResult struct {
	Arrangement string       `json:"arrangement"`
	TotalPoints int          `json:"total_points"`
	Problems    []string     `json:"problems"`
	Warnings    []string     `json:"warnings"`
	Config      string       `json:"config,omitempty"`
	Sheets      []*pid.Sheet `json:"sheets,omitempty"`
	Outputs     *eng.Outputs `json:"outputs,omitempty"`
}

// preview regenerates everything from the spec being edited. Problems are
// part of the answer, not an error: the UI shows them while editing.
func (t *engAPI) preview(w http.ResponseWriter, r *http.Request) {
	s, err := readSpec(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	res := previewResult{Arrangement: s.Arrangement(), TotalPoints: s.TotalPoints(), Problems: []string{}, Warnings: []string{}}
	d, err := design.Get(s.Design)
	if err != nil {
		res.Problems = append(res.Problems, err.Error())
		writeJSON(w, http.StatusOK, res)
		return
	}
	o, err := eng.Build(s, d, tool, "preview", "", time.Now())
	if err != nil {
		var se *eng.SpecError
		if errors.As(err, &se) {
			for _, p := range se.Problems {
				res.Problems = append(res.Problems, p.String())
			}
		} else {
			res.Problems = append(res.Problems, err.Error())
		}
		writeJSON(w, http.StatusOK, res)
		return
	}
	cfg, _, _ := eng.Generate(s, d)
	sheets, _ := pid.Sheets(cfg)
	for _, p := range pid.Check(cfg, sheets) {
		if p.Warning {
			res.Warnings = append(res.Warnings, p.String())
		}
	}
	res.Config, res.Sheets, res.Outputs = string(o.ConfigYAML), sheets, o
	writeJSON(w, http.StatusOK, res)
}

func (t *engAPI) scenarios(w http.ResponseWriter, _ *http.Request) {
	files, _ := filepath.Glob(filepath.Join(t.scenDir, "*.yaml"))
	type item struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Duration    string `json:"duration"`
	}
	out := []item{}
	for _, f := range files {
		sc, err := scenario.Load(f)
		if err != nil {
			continue
		}
		out = append(out, item{strings.TrimSuffix(filepath.Base(f), ".yaml"), sc.Description, time.Duration(sc.Duration).String()})
	}
	writeJSON(w, http.StatusOK, out)
}

func (t *engAPI) simtest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Spec     eng.Spec `json:"spec"`
		Scenario string   `json:"scenario"`
		Duration string   `json:"duration"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4<<20)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	d, err := design.Get(body.Spec.Design)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	cfg, _, err := eng.Generate(&body.Spec, d)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	var sc *scenario.Scenario
	if body.Scenario != "" {
		if !specName.MatchString(body.Scenario) {
			writeErr(w, http.StatusBadRequest, errors.New("bad scenario name"))
			return
		}
		if sc, err = scenario.Load(filepath.Join(t.scenDir, body.Scenario+".yaml")); err != nil {
			writeErr(w, http.StatusUnprocessableEntity, err)
			return
		}
	}
	var dur time.Duration
	if body.Duration != "" {
		if dur, err = time.ParseDuration(body.Duration); err != nil || dur > 72*time.Hour {
			writeErr(w, http.StatusBadRequest, errors.New("duration: e.g. 4h, at most 72h"))
			return
		}
	}
	rep, err := eng.SimTest(cfg, sc, dur)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

// export signs a package from the spec and returns it as a download.
func (t *engAPI) export(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Spec eng.Spec `json:"spec"`
		Note string   `json:"note"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4<<20)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	d, err := design.Get(body.Spec.Design)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	key, err := cfgpkg.LoadPrivateKey(t.keyPath)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("%w (make dev-key)", err))
		return
	}
	o, err := eng.Build(&body.Spec, d, tool, whoAmI(), body.Note, time.Now())
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	pkg, err := o.Export(key)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	name := fmt.Sprintf("%s-v%d.tbspkg", o.Manifest.SiteID, o.Manifest.ConfigVersion)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Write(pkg)
}
