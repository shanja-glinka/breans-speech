package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/shanja-glinka/breans-speech/internal/domain"
	"github.com/shanja-glinka/breans-speech/internal/ports"
)

type api struct {
	home          string
	instance      ports.Instance
	draining      atomic.Bool
	active        atomic.Int64
	inferenceOnly bool
	mux           *http.ServeMux
}

type route struct {
	pattern string
	handle  func(*api, http.ResponseWriter, *http.Request) error
}

var routes = []route{
	{"GET /v1/status", (*api).status},
	{"GET /v1/doctor", (*api).doctor},
	{"POST /v1/service/drain", (*api).drain},
	{"POST /v1/audio/transcriptions", (*api).transcribe},
	{"POST /v1/jobs", (*api).submit},
	{"GET /v1/jobs/{id}", (*api).job},
	{"DELETE /v1/jobs/{id}", (*api).leave},
	{"POST /v1/jobs/{id}/confirm", (*api).confirm},
	{"GET /v1/models", (*api).models},
	{"PUT /v1/models/{id}/{variant}", (*api).pack},
	{"DELETE /v1/models/{id}/{variant}", (*api).pack},
	{"GET /v1/settings", (*api).settings},
}

func newAPI(home string, in ports.Instance) *api {
	a := &api{home: home, instance: in, mux: http.NewServeMux()}
	for _, route := range routes {
		a.mux.HandleFunc(route.pattern, func(w http.ResponseWriter, r *http.Request) {
			if err := route.handle(a, w, r); err != nil {
				problem(w, err)
			}
		})
	}
	return a
}

func (a *api) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.active.Add(1)
	defer a.active.Add(-1)
	w.Header().Set("Cache-Control", "no-store")
	_, pattern := a.mux.Handler(r)
	poll := pattern == "GET /v1/jobs/{id}"
	upload := pattern == "POST /v1/jobs" || pattern == "POST /v1/audio/transcriptions"
	// Match the router's canonical method and pattern, including escaped paths.
	if a.inferenceOnly && !upload && !poll && pattern != "GET /v1/status" && pattern != "DELETE /v1/jobs/{id}" && pattern != "POST /v1/jobs/{id}/confirm" {
		problem(w, domain.Fail(domain.PolicyDenied))
		return
	}
	if upload && r.ContentLength > domain.BodyBytes {
		respond(w, http.StatusRequestEntityTooLarge, domain.Fail(domain.RequestInvalid))
		return
	}
	if pattern == "" || !strings.HasPrefix(pattern, r.Method+" ") || (!poll && r.URL.RawQuery != "") || (!upload && r.ContentLength != 0) {
		problem(w, domain.Fail(domain.RequestInvalid))
		return
	}
	// Keep recovery available without accepting changes under an obsolete policy.
	if a.draining.Load() && (upload || r.Method == "PUT" || pattern == "DELETE /v1/models/{id}/{variant}" || pattern == "GET /v1/settings") {
		problem(w, domain.Fail(domain.ServiceUnavailable))
		return
	}
	a.mux.ServeHTTP(w, r)
}

func statusCode(code domain.Code) int {
	switch code {
	case domain.VersionConflict:
		return http.StatusConflict
	case domain.HomeUnsafe, domain.PolicyDenied, domain.PathNotAllowed:
		return http.StatusForbidden
	case domain.JobNotFound, domain.FileNotFound, domain.ModelUnknown:
		return http.StatusNotFound
	case domain.QueueFull:
		return http.StatusTooManyRequests
	case domain.AudioUnreadable, domain.LanguageUnsupported, domain.ModelNotInstalled, domain.DecoderMissing, domain.MemoryLimit:
		return http.StatusUnprocessableEntity
	case domain.DiskFull:
		return http.StatusInsufficientStorage
	case domain.ModelInvalid, domain.EngineFailed, domain.PackCorrupt:
		return http.StatusInternalServerError
	case domain.DownloadFailed:
		return http.StatusBadGateway
	case domain.ServiceUnavailable:
		return http.StatusServiceUnavailable
	case domain.Cancelled:
		return http.StatusRequestTimeout
	default:
		return http.StatusBadRequest
	}
}

func problem(w http.ResponseWriter, err error) bool {
	code := domain.CodeOf(err)
	return respond(w, statusCode(code), domain.Fail(code))
}

func respond(w http.ResponseWriter, status int, v any) bool {
	controller := http.NewResponseController(w)
	_ = controller.SetWriteDeadline(time.Now().Add(domain.WriteTimeout))
	if v == nil {
		w.WriteHeader(status)
		return true
	}
	var data []byte
	var err error
	if s, ok := v.(string); ok {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		data = []byte(s)
	} else {
		w.Header().Set("Content-Type", "application/json")
		data, err = json.Marshal(v)
		if err != nil {
			return false
		}
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(status)
	n, err := w.Write(data)
	return err == nil && n == len(data) && controller.Flush() == nil
}

func (a *api) status(w http.ResponseWriter, r *http.Request) error {
	return a.snapshot(w, r, http.StatusOK)
}

func (a *api) drain(w http.ResponseWriter, r *http.Request) error {
	a.draining.Store(true)
	a.instance.Service.StopUpgrades()
	return a.snapshot(w, r, http.StatusAccepted)
}

func (a *api) snapshot(w http.ResponseWriter, r *http.Request, code int) error {
	status, err := a.instance.Service.Status(r.Context())
	if err != nil {
		return err
	}
	status.PendingResults, err = a.instance.Pending()
	if err != nil {
		return err
	}
	status.Draining = a.draining.Load()
	if status.Draining {
		status.Ready = false
		w.Header().Set("Connection", "close")
	}
	respond(w, code, status)
	return nil
}

func (a *api) doctor(w http.ResponseWriter, r *http.Request) error {
	problems := []domain.Error{}
	for _, code := range a.instance.Diagnose(r.Context()) {
		problems = append(problems, *domain.Fail(code))
	}
	respond(w, http.StatusOK, problems)
	return nil
}

func (a *api) models(w http.ResponseWriter, r *http.Request) error {
	status, err := a.instance.Service.Status(r.Context())
	if err != nil {
		return err
	}
	respond(w, http.StatusOK, status.Models)
	return nil
}

func (a *api) settings(w http.ResponseWriter, _ *http.Request) error {
	respond(w, http.StatusOK, a.instance.Settings)
	return nil
}

func (a *api) pack(w http.ResponseWriter, r *http.Request) error {
	key := domain.Key{Model: r.PathValue("id"), Variant: r.PathValue("variant")}
	if r.Method == "PUT" {
		_, err := a.instance.Service.InstallPack(r.Context(), domain.Options{Model: key.Model, Variant: key.Variant})
		if err != nil {
			return err
		}
		respond(w, http.StatusAccepted, nil)
	} else {
		if err := a.instance.Service.RemovePack(r.Context(), key); err != nil {
			return err
		}
		respond(w, http.StatusNoContent, nil)
	}
	return nil
}

func (a *api) submit(w http.ResponseWriter, r *http.Request) error {
	u, err := a.upload(w, r, false)
	if err != nil {
		return err
	}
	s := a.instance.Service
	id, err := s.Submit(r.Context(), u.file, u.options)
	if err != nil {
		return err
	}
	j, err := s.Job(id)
	if err != nil {
		return err
	}
	if !respond(w, http.StatusAccepted, j) {
		_ = s.Leave(id)
	}
	return nil
}

func (a *api) job(w http.ResponseWriter, r *http.Request) error {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q) > 1 || len(q) == 1 && len(q["wait_ms"]) != 1 {
		return domain.Fail(domain.RequestInvalid)
	}
	var wait int64
	if len(q) > 0 {
		wait, err = strconv.ParseInt(q.Get("wait_ms"), 10, 64)
		if err != nil || wait < 0 || wait > domain.PollMax.Milliseconds() {
			return domain.Fail(domain.RequestInvalid)
		}
	}
	s, id := a.instance.Service, r.PathValue("id")
	var j domain.Job
	if wait > 0 {
		ctx, cancel := context.WithTimeout(r.Context(), time.Duration(wait)*time.Millisecond)
		defer cancel()
		j, err = s.Wait(ctx, id)
		if ctx.Err() == context.DeadlineExceeded && domain.CodeOf(err) == domain.Cancelled {
			j, err = s.Job(id)
		}
	} else {
		j, err = s.Job(id)
	}
	if err != nil {
		return err
	}
	respond(w, http.StatusOK, j)
	return nil
}

func (a *api) leave(w http.ResponseWriter, r *http.Request) error {
	if err := a.instance.Service.Leave(r.PathValue("id")); err != nil {
		return err
	}
	respond(w, http.StatusNoContent, nil)
	return nil
}

func (a *api) confirm(w http.ResponseWriter, r *http.Request) error {
	if err := a.instance.Service.Confirm(r.PathValue("id")); err != nil {
		return err
	}
	respond(w, http.StatusNoContent, nil)
	return nil
}

func (a *api) transcribe(w http.ResponseWriter, r *http.Request) error {
	u, err := a.upload(w, r, true)
	if err != nil {
		return err
	}
	s := a.instance.Service
	id, err := s.Transcribe(r.Context(), u.file, u.options)
	if err != nil {
		return err
	}
	j, err := s.Wait(r.Context(), id)
	if err != nil {
		return err
	}
	var sent bool
	if j.Error != nil {
		sent = problem(w, j.Error)
	} else {
		t := j.Transcript
		if t == nil {
			return domain.Fail(domain.EngineFailed)
		}
		w.Header().Set("Breans-Truncated", strconv.FormatBool(t.Truncated))
		w.Header().Set("Breans-Processed-Seconds", fmt.Sprint(t.ProcessedSeconds))
		var body any = t
		switch u.format {
		case "text":
			body = t.Text
		case "json":
			body = map[string]string{"text": t.Text}
		}
		sent = respond(w, http.StatusOK, body)
	}
	// A failed write must leave the durable result available until expiry.
	if sent {
		_ = s.Confirm(id)
	}
	return nil
}
