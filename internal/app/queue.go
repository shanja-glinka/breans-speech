package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/shanja-glinka/breans-speech/internal/domain"
)

type digest [sha256.Size]byte

type flight struct {
	worker      Worker
	key         digest
	class       domain.Class
	input       *os.File
	options     domain.Options
	job         domain.Job
	subscribers map[string]*subscription
	ctx         context.Context
	stop        context.CancelFunc
	finishing   bool
}

type subscription struct {
	work   *flight
	done   chan struct{}
	detach func() bool
	err    error
}

// Failures of the result store itself cannot be published there. Retain
// only the diagnostic so a late waiter sees the same error as an early one.
type writeFailure struct {
	code    domain.Code
	expires time.Time
}

type queue struct {
	failures    map[string]writeFailure
	mu          sync.Mutex
	closed      bool
	active      int
	free        []Worker
	pending     []*flight
	flights     map[digest]*flight
	subscribers map[string]*subscription
	idle        sync.WaitGroup
	sweep       *time.Timer
	next        time.Time
}

func (q *queue) init(workers []Worker) {
	q.free = slices.Clone(workers)
	q.failures = make(map[string]writeFailure)
	q.flights = make(map[digest]*flight)
	q.subscribers = make(map[string]*subscription)
}

func (q *queue) load() (int, int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.pending), q.active
}

func fingerprint(ctx context.Context, file *os.File, o domain.Options) (digest, error) {
	var key digest
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return key, domain.Fail(domain.AudioUnreadable)
	}
	h := sha256.New()
	// Hash the options separately to keep the boundary unambiguous. The JSON
	// encoder sorts string keys, including engine defaults.
	data, err := json.Marshal(o)
	if err != nil {
		return key, domain.Fail(domain.RequestInvalid)
	}
	opts := sha256.Sum256(data)
	h.Write(opts[:])
	r := io.NewSectionReader(file, 0, info.Size())
	buf := make([]byte, domain.HashBlock)
	for {
		if ctx.Err() != nil {
			return key, domain.Fail(domain.Cancelled)
		}
		n, err := r.Read(buf)
		h.Write(buf[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			return key, domain.Fail(domain.AudioUnreadable)
		}
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		return key, domain.Fail(domain.AudioUnreadable)
	}
	copy(key[:], h.Sum(nil))
	return key, nil
}

// Transcribe takes ownership of input and returns a distinct subscription ID.
// Cancellation of the submitting context leaves only this subscription.
func (s *Service) Transcribe(ctx context.Context, input *os.File, o domain.Options) (string, error) {
	if input == nil {
		return "", domain.Fail(domain.AudioUnreadable)
	}
	return s.submit(ctx, input, o, true)
}

// Submit ties admission to the upload, then keeps the subscription across polls.
func (s *Service) Submit(ctx context.Context, input *os.File, o domain.Options) (string, error) {
	return s.submit(ctx, input, o, false)
}

func (s *Service) submit(ctx context.Context, input *os.File, o domain.Options, attached bool) (string, error) {
	owned := true
	defer func() {
		if owned {
			input.Close()
		}
	}()
	if err := o.Validate(); err != nil {
		return "", err
	}
	o = o.Snapshot()
	key, err := fingerprint(ctx, input, o)
	if err != nil {
		return "", err
	}
	q := &s.queue
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return "", domain.Fail(domain.ServiceUnavailable)
	}
	if ctx.Err() != nil {
		return "", domain.Fail(domain.Cancelled)
	}
	f := q.flights[key]
	if f == nil {
		if int64(len(q.pending)) >= s.config.QueueLimit.Max {
			return "", domain.Fail(domain.QueueFull)
		}
		class, _, _ := domain.Usage(o.Use)
		work, cancel := context.WithCancel(context.Background())
		f = &flight{key: key, class: class, input: input, options: o, ctx: work, stop: cancel, job: domain.Job{State: domain.Queued}, subscribers: make(map[string]*subscription)}
		owned = false
		q.flights[key] = f
		// Insert after equal-priority jobs so each class is FIFO.
		index := len(q.pending)
		for index > 0 && q.pending[index-1].class > class {
			index--
		}
		q.pending = slices.Insert(q.pending, index, f)
	}
	var token [16]byte
	rand.Read(token[:])
	id := hex.EncodeToString(token[:])
	sub := &subscription{work: f, done: make(chan struct{})}
	sub.detach = func() bool { return false }
	if attached {
		sub.detach = context.AfterFunc(ctx, func() { _ = s.Leave(id) })
	}
	q.subscribers[id], f.subscribers[id] = sub, sub
	s.startLocked()
	return id, nil
}

func (s *Service) startLocked() {
	q := &s.queue
	if q.closed || len(q.free) == 0 || len(q.pending) == 0 {
		return
	}
	f := q.pending[0]
	q.pending = slices.Delete(q.pending, 0, 1)
	// Reuse a warm process first. Each arrival or completion frees at most one slot.
	last := len(q.free) - 1
	f.worker = q.free[last]
	q.free = q.free[:last]
	q.active++
	q.idle.Add(1)
	go func() {
		defer q.idle.Done()
		transcript, err := s.process(f)
		f.input.Close()
		s.finish(f, transcript, err)
	}()
}

func (s *Service) finish(f *flight, t domain.Transcript, err error) {
	q := &s.queue
	q.mu.Lock()
	f.stop()
	f.finishing = true
	if q.flights[f.key] == f {
		delete(q.flights, f.key)
	}
	if err != nil {
		state := domain.Failed
		if domain.CodeOf(err) == domain.Cancelled {
			state = domain.JobCancelled
		}
		f.job.Error = domain.Fail(domain.CodeOf(err))
		err = f.job.Transition(state)
	} else {
		f.job.Transcript = &t
		f.job.ProcessedSeconds = t.ProcessedSeconds
		err = f.job.Transition(domain.Succeeded)
	}
	if err != nil {
		f.job = domain.Job{State: domain.Failed, Error: domain.Fail(domain.EngineFailed)}
	}
	expiry := s.config.Now().Add(domain.Retention)
	f.job.ExpiresAt = &expiry
	for _, sub := range f.subscribers {
		sub.detach()
	}
	q.mu.Unlock()

	// Do not block admission on a disk write. Once finishing, no caller can
	// change this subscriber set or receive a result before publication.
	for id, sub := range f.subscribers {
		j := f.job
		j.ID = id
		saveErr := s.config.Results.Save(j)
		q.mu.Lock()
		sub.err = saveErr
		if saveErr != nil {
			q.failures[id] = writeFailure{domain.CodeOf(saveErr), expiry}
		}
		delete(q.subscribers, id)
		close(sub.done)
		q.mu.Unlock()
	}
	q.mu.Lock()
	s.armLocked(expiry)
	q.free = append(q.free, f.worker)
	q.active--
	s.startLocked()
	q.mu.Unlock()
}

// Leave detaches one subscriber and stops unobserved work immediately.
func (s *Service) Leave(id string) error {
	q := &s.queue
	q.mu.Lock()
	defer q.mu.Unlock()
	sub := q.subscribers[id]
	if sub == nil {
		return domain.Fail(domain.JobNotFound)
	}
	f := sub.work
	if f.finishing {
		return nil
	}
	sub.detach()
	sub.err = domain.Fail(domain.Cancelled)
	delete(q.subscribers, id)
	delete(f.subscribers, id)
	close(sub.done)
	if len(f.subscribers) == 0 {
		f.stop()
		delete(q.flights, f.key)
		if f.worker == nil {
			i := slices.Index(q.pending, f)
			q.pending = slices.Delete(q.pending, i, i+1)
			f.input.Close()
		}
	}
	return nil
}

// Job returns a snapshot, including the number of jobs ahead of a queued caller.
func (s *Service) Job(id string) (domain.Job, error) {
	q := &s.queue
	q.mu.Lock()
	sub := q.subscribers[id]
	if sub == nil {
		q.mu.Unlock()
		return s.result(id)
	}
	f := sub.work
	if f.finishing {
		q.mu.Unlock()
		<-sub.done
		if sub.err != nil {
			return domain.Job{}, sub.err
		}
		return s.result(id)
	}
	j := f.job
	j.ID = id
	if f.worker == nil {
		j.Position = 1 + slices.Index(q.pending, f)
	}
	if j.Plan != nil {
		p := *j.Plan
		p.Reasons = slices.Clone(p.Reasons)
		p.Languages = slices.Clone(p.Languages)
		j.Plan = &p
	}
	q.mu.Unlock()
	return j, nil
}

// Wait blocks for this subscription. A timed-out poll leaves the job intact.
func (s *Service) Wait(ctx context.Context, id string) (domain.Job, error) {
	q := &s.queue
	q.mu.Lock()
	sub := q.subscribers[id]
	q.mu.Unlock()
	if sub != nil {
		select {
		case <-ctx.Done():
			return domain.Job{}, domain.Fail(domain.Cancelled)
		case <-sub.done:
			if sub.err != nil {
				return domain.Job{}, sub.err
			}
		}
	}
	return s.result(id)
}

func (s *Service) result(id string) (domain.Job, error) {
	q := &s.queue
	q.mu.Lock()
	failure, failed := q.failures[id]
	q.mu.Unlock()
	if failed {
		if !s.config.Now().Before(failure.expires) {
			return domain.Job{}, domain.Fail(domain.JobNotFound)
		}
		return domain.Job{}, domain.Fail(failure.code)
	}
	j, err := s.config.Results.Fetch(id)
	if err != nil {
		return domain.Job{}, err
	}
	if j.ExpiresAt == nil || !s.config.Now().Before(*j.ExpiresAt) {
		// The expiry timer owns deletion even when a reader arrives first.
		return domain.Job{}, domain.Fail(domain.JobNotFound)
	}
	return j, nil
}

// Confirm removes a delivered result without affecting other subscribers.
func (s *Service) Confirm(id string) error { return s.config.Results.Delete(id) }

// Close cancels pending work, then waits for the worker and file owners.
func (s *Service) Close() {
	q := &s.queue
	q.mu.Lock()
	q.closed = true
	if q.sweep != nil {
		q.sweep.Stop()
	}
	ids := make([]string, 0, len(q.subscribers))
	for id := range q.subscribers {
		ids = append(ids, id)
	}
	q.mu.Unlock()
	for _, id := range ids {
		_ = s.Leave(id)
	}
	q.idle.Wait()
	s.upgrades.close()
}

// A single timer covers both recovered jobs and new completions. A lookup
// always rechecks the deadline, even when the timer has not run yet.
func (s *Service) armLocked(next time.Time) {
	q := &s.queue
	if q.closed || next.IsZero() || (!q.next.IsZero() && !next.Before(q.next)) {
		return
	}
	if q.sweep != nil {
		q.sweep.Stop()
	}
	q.next = next
	q.sweep = time.AfterFunc(next.Sub(s.config.Now()), func() {
		q.mu.Lock()
		if q.closed || q.next != next {
			q.mu.Unlock()
			return
		}
		q.next = time.Time{}
		for id, failure := range q.failures {
			if !s.config.Now().Before(failure.expires) {
				delete(q.failures, id)
			}
		}
		q.mu.Unlock()
		now := s.config.Now()
		due, err := s.config.Results.Sweep(now)
		if err != nil {
			due = now.Add(domain.SweepRetry)
		}
		q.mu.Lock()
		defer q.mu.Unlock()
		for _, failure := range q.failures {
			if due.IsZero() || failure.expires.Before(due) {
				due = failure.expires
			}
		}
		s.armLocked(due)
	})
}
