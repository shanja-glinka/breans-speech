package client

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/shanja-glinka/breans-speech/internal/domain"
)

// Client is safe for concurrent jobs. Close it to release idle connections.
type Client struct {
	http    *http.Client
	managed bool
}

// Close releases pooled connections without stopping other clients' work.
func (c *Client) Close() { c.http.CloseIdleConnections() }

func fail(code domain.Code) *Error {
	e := domain.Fail(code)
	return &Error{string(e.Code), e.Message, e.Action, e.Retryable}
}

func (c *Client) do(ctx context.Context, method, path string, body io.Reader, contentType string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost/v1/"+path, body)
	if err != nil {
		return fail(domain.RequestInvalid)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.http.Do(req)
	// Reopen a broken managed tunnel only for safe reads. A lost POST
	// response can mean a job already exists on the other side.
	if c.managed && method == http.MethodGet {
		for delay := domain.ReconnectDelay; err != nil && delay <= domain.MaxReconnectDelay; delay *= 2 {
			select {
			case <-ctx.Done():
				return fail(domain.Cancelled)
			case <-time.After(delay):
			}
			resp, err = c.http.Do(req.Clone(ctx))
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return fail(domain.Cancelled)
		}
		return fail(domain.ServiceUnavailable)
	}
	defer resp.Body.Close()
	dec := json.NewDecoder(io.LimitReader(resp.Body, domain.MaxResultBytes+1))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var problem Error
		if dec.Decode(&problem) != nil || problem.Code == "" {
			return fail(domain.ServiceUnavailable)
		}
		return &problem
	}
	if dst != nil && dec.Decode(dst) != nil {
		return fail(domain.ServiceUnavailable)
	}
	return nil
}

// Status returns the current service version, queue and model inventory.
func (c *Client) Status(ctx context.Context) (Status, error) {
	var s Status
	err := c.do(ctx, "GET", "status", nil, "", &s)
	return s, err
}

// Drain stops admission while existing subscriptions remain available for delivery.
func (c *Client) Drain(ctx context.Context) (Status, error) {
	var s Status
	err := c.do(ctx, "POST", "service/drain", nil, "", &s)
	return s, err
}

// Settings returns the effective values and their sources.
func (c *Client) Settings(ctx context.Context) ([]Setting, error) {
	var values []Setting
	err := c.do(ctx, "GET", "settings", nil, "", &values)
	return values, err
}

// Models lists variants visible to transcription requests.
func (c *Client) Models(ctx context.Context) ([]Model, error) {
	var models []Model
	err := c.do(ctx, "GET", "models", nil, "", &models)
	return models, err
}

// Install requests a specific pinned variant.
func (c *Client) Install(ctx context.Context, model, variant string) error {
	return c.pack(ctx, "PUT", model, variant)
}

// Remove uninstalls one variant without deleting shared assets.
func (c *Client) Remove(ctx context.Context, model, variant string) error {
	return c.pack(ctx, "DELETE", model, variant)
}

func validPart(s string) bool { return s != "" && s != "." && s != ".." && !strings.Contains(s, "/") }

func (c *Client) pack(ctx context.Context, method, model, variant string) error {
	if !validPart(model) || !validPart(variant) {
		return fail(domain.RequestInvalid)
	}
	err := c.do(ctx, method, "models/"+url.PathEscape(model)+"/"+url.PathEscape(variant), nil, "", nil)
	return err
}

// Submit streams audio into a new subscription. The caller owns the reader.
// Cancellation after admission requires Cancel with the returned ID.
func (c *Client) Submit(ctx context.Context, audio io.Reader, o Request) (Job, error) {
	var j Job
	data, err := json.Marshal(o)
	if err != nil || audio == nil || len(data) > domain.ConfigBytes {
		return j, fail(domain.RequestInvalid)
	}
	// Split the multipart envelope around the reader to avoid buffering audio
	// or leaving a pipe writer behind on early rejection.
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	if writer.WriteField("options", string(data)) != nil {
		return j, fail(domain.RequestInvalid)
	}
	if _, err = writer.CreateFormFile("audio", "recording"); err != nil {
		return j, fail(domain.RequestInvalid)
	}
	split := buf.Len()
	if writer.Close() != nil {
		return j, fail(domain.RequestInvalid)
	}
	body := io.MultiReader(bytes.NewReader(buf.Bytes()[:split]), audio, bytes.NewReader(buf.Bytes()[split:]))
	err = c.do(ctx, "POST", "jobs", body, writer.FormDataContentType(), &j)
	return j, err
}

// Job polls a subscription for up to wait. Zero returns the current snapshot.
func (c *Client) Job(ctx context.Context, id string, wait time.Duration) (Job, error) {
	var j Job
	if !validPart(id) || wait < 0 || wait > domain.PollMax {
		return j, fail(domain.RequestInvalid)
	}
	err := c.do(ctx, "GET", "jobs/"+url.PathEscape(id)+"?wait_ms="+strconv.FormatInt(wait.Milliseconds(), 10), nil, "", &j)
	return j, err
}

// Cancel leaves this subscription. Other subscribers keep their work.
func (c *Client) Cancel(ctx context.Context, id string) error {
	if !validPart(id) {
		return fail(domain.RequestInvalid)
	}
	err := c.do(ctx, "DELETE", "jobs/"+url.PathEscape(id), nil, "", nil)
	return err
}

// Confirm deletes a delivered result for one subscriber.
func (c *Client) Confirm(ctx context.Context, id string) error {
	if !validPart(id) {
		return fail(domain.RequestInvalid)
	}
	err := c.do(ctx, "POST", "jobs/"+url.PathEscape(id)+"/confirm", nil, "", nil)
	return err
}

// Transcribe waits for a final job and calls progress with each snapshot.
// Confirm the returned ID after saving the transcript. A failed job is
// returned alongside its typed error so failures can also be confirmed.
func (c *Client) Transcribe(ctx context.Context, audio io.Reader, o Request, progress func(Job)) (Job, error) {
	j, err := c.Submit(ctx, audio, o)
	if err != nil {
		return j, err
	}
	for {
		if progress != nil {
			progress(j)
		}
		if j.Error != nil {
			return j, j.Error
		}
		if j.Transcript != nil {
			return j, nil
		}
		next, e := c.Job(ctx, j.ID, domain.ProgressPoll)
		if e != nil {
			if ctx.Err() != nil {
				clean, cancel := context.WithTimeout(context.Background(), domain.ShutdownTimeout)
				defer cancel()
				_ = c.Cancel(clean, j.ID)
			}
			return j, e
		}
		j = next
	}
}

// Doctor asks the service to check its configured workers and decoder.
func (c *Client) Doctor(ctx context.Context) (Status, []Error, error) {
	s, err := c.Status(ctx)
	if err != nil {
		return s, nil, err
	}
	var problems []Error
	err = c.do(ctx, "GET", "doctor", nil, "", &problems)
	return s, problems, err
}
