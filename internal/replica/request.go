package replica

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/consensus"
	"github.com/KilimcininKorOglu/oba/internal/wire"
)

// retryPause is the pause before a request is sent again.
const retryPause = 50 * time.Millisecond

var (
	errSecondWrite    = errors.New("replica: a request can write only once")
	errUnknownService = errors.New("replica: unknown kind of request")
)

// Writer orders a change. A Store is one for the work of the server itself.
type Writer interface {
	// Write changes the entry or the value with this name. Build checks the
	// change against the present data and returns the operation. No other write of
	// the same name comes between build and the result.
	Write(ctx context.Context, name string, build func() (Operation, error)) error

	// WriteTree is a Write that can change every entry, such as a move.
	WriteTree(ctx context.Context, build func() (Operation, error)) error
}

// Service makes the changes of one kind. A change is data until it reaches the
// leader, which checks it against data that shows every confirmed change.
type Service struct {
	// Run makes the change with at most one write. The same change can come a
	// second time when its answer got lost. Its write has no second effect then.
	Run func(ctx context.Context, w Writer, change []byte) error

	// Errors are the errors that callers of Submit look for. An error keeps its
	// identity on the way between two servers only when it is one of them. The
	// first match counts, so a narrow error comes before a wide one.
	Errors []error
}

// Handle sets the service for a kind of change. All servers need the same ones.
func (s *Store) Handle(kind string, service Service) {
	s.servicesMu.Lock()
	defer s.servicesMu.Unlock()
	s.services[kind] = service
}

// AcceptRequests lets the other servers use the services. Call it when all of them
// are ready: before the access rules are loaded, a service would refuse what they
// allow. Until then the others try again.
func (s *Store) AcceptRequests() { s.accepting.Store(true) }

func (s *Store) service(kind string) (Service, error) {
	s.servicesMu.RLock()
	defer s.servicesMu.RUnlock()
	service, known := s.services[kind]
	if !known {
		return Service{}, fmt.Errorf("%w: %q", errUnknownService, kind)
	}
	return service, nil
}

// request is a change on its way to the leader.
type request struct {
	id     RequestID
	kind   string
	change []byte
}

func newRequestID() (RequestID, error) {
	var id RequestID
	_, err := rand.Read(id[:])
	return id, err
}

// Submit has a change made by the leader, wherever it is, and waits until this
// server shows it. It returns the reply of the operation, see Answered. It tries
// again until ctx ends or no leader took the change for ten seconds.
func (s *Store) Submit(ctx context.Context, kind string, change []byte) ([]byte, error) {
	service, err := s.service(kind)
	if err != nil {
		return nil, err
	}
	id, err := newRequestID()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, leaderTimeout)
	defer cancel()
	unknown := false
	for {
		reply, err := s.try(ctx, service, request{id: id, kind: kind, change: change})
		unknown = unknown || errors.Is(err, ErrUnknown)
		if !errors.Is(err, ErrUnknown) && !errors.Is(err, ErrUnavailable) {
			return reply, err
		}
		if s.pause(ctx) {
			continue
		}
		if unknown && !errors.Is(err, ErrUnknown) {
			return nil, fmt.Errorf("%w: an earlier attempt got no answer", ErrUnknown)
		}
		return nil, err
	}
}

// pause returns false when another attempt makes no sense.
func (s *Store) pause(ctx context.Context) bool {
	select {
	case <-time.After(retryPause):
		return true
	case <-ctx.Done():
	case <-s.node.Done():
	}
	return false
}

// try has the present leader make the change.
func (s *Store) try(ctx context.Context, service Service, r request) ([]byte, error) {
	status := s.Status()
	leader, known := status.Members.Find(status.Leader)
	switch {
	case status.Ready:
		done, err := s.run(ctx, service, r)
		return done.reply, err
	case !known || leader.ID == status.ID || leader.Addr == "" || s.network == nil:
		return nil, ErrUnavailable
	}
	return s.forward(ctx, service, leader, r)
}

// run makes the change on this server.
func (s *Store) run(ctx context.Context, service Service, r request) (outcome, error) {
	w := &requestWriter{store: s, id: r.id}
	err := service.Run(ctx, w, r.change)
	w.done.index = max(w.done.index, s.node.Status().Applied)
	return w.done, err
}

// requestWriter gives the write of a request the ID of the request.
type requestWriter struct {
	store *Store
	id    RequestID
	used  bool
	done  outcome
}

func (w *requestWriter) Write(_ context.Context, name string, build func() (Operation, error)) error {
	return w.write(func() func() { return w.store.locks.one(name) }, build)
}

func (w *requestWriter) WriteTree(_ context.Context, build func() (Operation, error)) error {
	return w.write(w.store.locks.all, build)
}

func (w *requestWriter) write(lock func() func(), build func() (Operation, error)) (err error) {
	if w.used {
		return errSecondWrite
	}
	w.used = true
	w.done, err = w.store.order(w.id, lock(), func() (uint64, error) {
		if status := w.store.node.Status(); status.Ready {
			return status.Term, nil
		}
		return 0, ErrUnavailable
	}, build)
	return err
}

// forward sends the request to the leader and waits until this server shows the
// result.
func (s *Store) forward(ctx context.Context, service Service, leader consensus.Member, r request) ([]byte, error) {
	call, cancel := context.WithCancel(ctx)
	defer cancel()
	go s.watchLeader(call, cancel, leader.ID)
	answer, sent, err := s.network.Request(call, leader, encodeRequest(r))
	switch {
	case err != nil && sent:
		return nil, fmt.Errorf("%w: %w", ErrUnknown, err)
	case err != nil:
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	done, result := decodeAnswer(answer, service.Errors)
	if err := s.node.WaitApplied(ctx, done.index); err != nil {
		// The change is confirmed. This server shows it later.
		s.logger.Warn("this server is behind the cluster", "index", done.index, "error", err)
	}
	return done.reply, result
}

// watchLeader ends a call when another server leads, so that the request does not
// wait for a server that is gone.
func (s *Store) watchLeader(ctx context.Context, cancel context.CancelFunc, leader uint64) {
	ticker := time.NewTicker(retryPause)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if s.Status().Leader != leader {
				cancel()
				return
			}
		}
	}
}

// answer handles the request of another server. It never sends it further.
func (s *Store) answer(ctx context.Context, _ uint64, data []byte) []byte {
	r, err := decodeRequest(data)
	if err != nil {
		return encodeAnswer(outcome{}, err, nil)
	}
	if r.kind == helloKind {
		return encodeAnswer(outcome{}, s.identity.Adopt(string(r.change)), nil)
	}
	if answerer, known := s.answerer(r.kind); known {
		return encodeReply(answerer(ctx, r.change))
	}
	if !s.accepting.Load() || !s.Status().Ready {
		return encodeAnswer(outcome{}, ErrUnavailable, nil)
	}
	service, err := s.service(r.kind)
	if err != nil {
		return encodeAnswer(outcome{}, err, nil)
	}
	done, err := s.run(ctx, service, r)
	return encodeAnswer(done, err, service.Errors)
}

func encodeRequest(r request) []byte {
	var w wire.Writer
	w.Bytes(r.id[:])
	w.String(r.kind)
	w.Bytes(r.change)
	return w.Data()
}

func decodeRequest(data []byte) (request, error) {
	reader := wire.NewReader(data)
	id := reader.Bytes()
	r := request{kind: reader.String(), change: reader.Bytes()}
	if err := reader.Done(); err != nil {
		return request{}, err
	}
	if len(id) != len(r.id) {
		return request{}, wire.ErrMalformed
	}
	copy(r.id[:], id)
	return r, nil
}

// remoteError is an error of another server. It keeps the text and is the error
// that the service names.
type remoteError struct {
	text string
	is   error
}

func (e *remoteError) Error() string { return e.text }
func (e *remoteError) Unwrap() error { return e.is }

// encodeAnswer names an error by its text, because a number would change its
// meaning when a version adds an error.
func encodeAnswer(done outcome, err error, known []error) []byte {
	var w wire.Writer
	w.Uint(done.index)
	w.Bool(err != nil)
	if err == nil {
		w.Bytes(done.reply)
		return w.Data()
	}
	name := ""
	for _, candidate := range withOwn(known) {
		if errors.Is(err, candidate) {
			name = candidate.Error()
			break
		}
	}
	w.String(name)
	w.String(err.Error())
	step, isStep := errors.AsType[*StepError](err)
	w.Bool(isStep)
	if isStep {
		w.Count(step.Step)
	}
	return w.Data()
}

func withOwn(known []error) []error { return append([]error{ErrUnknown, ErrUnavailable}, known...) }

func decodeAnswer(data []byte, known []error) (outcome, error) {
	r := wire.NewReader(data)
	done := outcome{index: r.Uint()}
	if !r.Bool() {
		done.reply = r.Bytes()
		if err := r.Done(); err != nil {
			return outcome{}, fmt.Errorf("%w: %w", ErrUnknown, err)
		}
		return done, nil
	}
	name, text := r.String(), r.String()
	isStep, step := r.Bool(), uint64(0)
	if isStep {
		step = r.Uint()
	}
	if err := r.Done(); err != nil {
		return outcome{}, fmt.Errorf("%w: %w", ErrUnknown, err)
	}
	result := namedError(name, text, known)
	if isStep {
		result = &StepError{Step: int(step), Err: result} // #nosec G115 -- the sender wrote an int
	}
	return done, result
}

// namedError returns the known error with the name, and a new one when there is
// none.
func namedError(name, text string, known []error) error {
	for _, candidate := range withOwn(known) {
		if candidate.Error() == name {
			return &remoteError{text: text, is: candidate}
		}
	}
	return errors.New(text)
}
