package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/shanja-glinka/breans-speech/internal/domain"
	"github.com/shanja-glinka/breans-speech/internal/ports"
)

func TestStrictOptions(t *testing.T) {
	for _, raw := range []string{`{}{}`, `null`, `[]`, `{"max_seconds":0}`, `{"model":null}`, `{"use":"dictation","use":"recording"}`, `{"Profile":"fast"}`, `{"languages":[null]}`, `{"settings":{"a":1,"a":2}}`, `{"settings":{"a":null}}`, `{"ffmpeg_path":"/tmp/x"}`} {
		if domain.CodeOf(decodeOptions([]byte(raw), &domain.Options{})) != domain.RequestInvalid {
			t.Errorf("accepted %s", raw)
		}
	}
	o := domain.Options{Languages: []string{"en"}, Max: time.Second}
	if err := decodeOptions([]byte(`{"languages":[],"max_seconds":60}`), &o); err != nil || len(o.Languages) != 0 || o.Max != time.Second {
		t.Fatal("failed explicit auto or raised ceiling")
	}
}

func TestBoundedRequests(t *testing.T) {
	a := newAPI(t.TempDir(), ports.Instance{})
	for _, tc := range []struct{ method, path string }{
		{"POST", "/v1/jobs"}, {"POST", "/v1/audio/transcriptions"}, {"GET", "/v1/jobs/x?wait_ms=30001"}, {"GET", "/v1/jobs/x?wait_ms=-1"}, {"GET", "/v1/jobs/x?wait_ms=1&wait_ms=0"}, {"GET", "/v1/status?model=test"}, {"HEAD", "/v1/status"}, {"POST", "/extra"},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		if tc.method == "POST" {
			r.ContentLength = domain.BodyBytes + 1
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		var problem domain.Error
		want := 400
		if tc.path == "/v1/jobs" || tc.path == "/v1/audio/transcriptions" {
			want = 413
		}
		if w.Code != want || json.Unmarshal(w.Body.Bytes(), &problem) != nil || problem.Code != domain.RequestInvalid {
			t.Fatal(tc, w.Code)
		}
	}
	for _, field := range []string{"unknown", "options", "audio"} {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		writer.WriteField("audio", "recording")
		writer.WriteField(field, strings.Repeat("x", domain.ConfigBytes+1))
		writer.Close()
		r := httptest.NewRequest("POST", "/v1/jobs", &body)
		r.Header.Set("Content-Type", writer.FormDataContentType())
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != 400 {
			t.Fatalf("accepted %s", field)
		}
	}
}

func TestTCP(t *testing.T) {
	dir := t.TempDir()
	file := dir + "/token"
	if err := os.WriteFile(file, []byte("secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	for _, cfg := range []ports.ServeConfig{{TCP: "0.0.0.0:0", TokenFile: file}, {TCP: "127.0.0.1:0"}} {
		if l, _, err := tcp(cfg, h); err == nil {
			l.Close()
			t.Fatal("unsafe TCP configuration")
		}
	}
	l, guard, err := tcp(ports.ServeConfig{TCP: "127.0.0.1:0", TokenFile: file}, h)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for _, tc := range []struct {
		host, token string
		origin      bool
		want        int
	}{
		{l.Addr().String(), "secret", false, 204}, {"other.invalid", "secret", false, 403}, {l.Addr().String(), "secret", true, 403}, {l.Addr().String(), "wrong", false, 403},
	} {
		r := httptest.NewRequest("GET", "/v1/status", nil)
		r.Host = tc.host
		if tc.origin {
			r.Header.Set("Origin", "")
		}
		r.Header.Set("Authorization", "Bearer "+tc.token)
		w := httptest.NewRecorder()
		guard.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatal("TCP check", w.Code)
		}
	}
}

func TestInterruptedUpload(t *testing.T) {
	for _, disconnect := range []bool{false, true} {
		home := t.TempDir()
		a := newAPI(home, ports.Instance{})
		done := make(chan struct{})
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { defer close(done); a.ServeHTTP(w, r) })
		life := &lifetime{}
		server := life.server(context.Background(), handler)
		server.ReadTimeout = 150 * time.Millisecond
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		go server.Serve(l)
		func() {
			defer server.Close()
			c, err := net.Dial("tcp", l.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			c.SetDeadline(time.Now().Add(3 * time.Second))
			fmt.Fprint(c, "POST /v1/jobs HTTP/1.1\r\nHost: localhost\r\nContent-Type: multipart/form-data; boundary=b\r\nContent-Length: 500000\r\n\r\n--b\r\nContent-Disposition: form-data; name=\"audio\"; filename=\"file\"\r\n\r\n", strings.Repeat("x", 65536))
			if disconnect {
				c.Close()
			} else {
				data, err := io.ReadAll(c)
				if err != nil || !bytes.Contains(data, []byte("400 Bad Request")) {
					t.Fatal("slow body did not time out", err)
				}
			}
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("upload did not return")
			}
			if files, err := os.ReadDir(home); err != nil || len(files) != 0 {
				t.Fatal("partial audio retained")
			}
		}()
	}
}

func TestDiagnosticRoutes(t *testing.T) {
	checks := 0
	a := newAPI(t.TempDir(), ports.Instance{Diagnose: func(context.Context) []domain.Code {
		checks++
		if checks == 1 {
			return nil
		}
		return []domain.Code{domain.DecoderMissing, domain.ModelInvalid}
	}})
	for i := range 2 {
		w := httptest.NewRecorder()
		a.ServeHTTP(w, httptest.NewRequest("GET", "/v1/doctor", nil))
		var problems []domain.Error
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &problems) != nil || problems == nil || a.draining.Load() {
			t.Fatal("invalid doctor response")
		}
		if i == 0 && len(problems) != 0 || i == 1 && (len(problems) != 2 || problems[0] != *domain.Fail(domain.DecoderMissing) || problems[1] != *domain.Fail(domain.ModelInvalid)) {
			t.Fatal("incorrect problems")
		}
	}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, httptest.NewRequest("GET", "/v1/service/drain", nil))
	if w.Code != 400 || a.draining.Load() {
		t.Fatal("GET started drain")
	}
}

func TestInferenceOnly(t *testing.T) {
	a := newAPI(t.TempDir(), ports.Instance{})
	a.inferenceOnly = true
	for _, req := range []string{"POST /v1/service/drain", "POST /v1/%73ervice/drain", "PUT /v1/models/a/b", "DELETE /v1/models/a/b", "GET /v1/doctor", "GET /v1/settings"} {
		method, path, _ := strings.Cut(req, " ")
		w := httptest.NewRecorder()
		a.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		if w.Code != http.StatusForbidden || a.draining.Load() {
			t.Fatal(req, w.Code)
		}
	}
}
