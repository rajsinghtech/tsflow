package services

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

// objectStoreTimeout bounds one listing, opening one object, and each wait
// for more of an object's body. Time spent parsing between reads does not
// count, so a large object that keeps arriving is never cut off.
var objectStoreTimeout = 2 * time.Minute

// errObjectTransfer marks a failure while an object's body was arriving.
// It says nothing about the content, so the object is retried.
var errObjectTransfer = errors.New("object download interrupted")

type timedBlobs struct {
	inner   blobClient
	timeout time.Duration
}

func (b timedBlobs) List(ctx context.Context, prefix string) ([]blobObject, error) {
	ctx, cancel := context.WithTimeout(ctx, b.timeout)
	defer cancel()
	return b.inner.List(ctx, prefix)
}

func (b timedBlobs) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	body := &timedBody{ctx: ctx, cancel: cancel, timeout: b.timeout, armed: true}
	body.timer = time.AfterFunc(b.timeout, body.expire)
	inner, err := b.inner.Open(ctx, key)
	body.disarm()
	if err != nil {
		cause := context.Cause(ctx)
		cancel(nil)
		if errors.Is(cause, errObjectTransfer) {
			return nil, cause
		}
		return nil, err
	}
	body.inner = inner
	return body, nil
}

type timedBody struct {
	inner   io.ReadCloser
	ctx     context.Context
	cancel  context.CancelCauseFunc
	timeout time.Duration

	mu    sync.Mutex
	timer *time.Timer
	armed bool
	// failed is the first transfer error. A decoder may report the bytes
	// before it as malformed content.
	failed error
}

func (t *timedBody) expire() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.armed {
		t.cancel(fmt.Errorf("%w: no data for %s", errObjectTransfer, t.timeout))
	}
}

func (t *timedBody) arm() {
	t.mu.Lock()
	t.armed = true
	t.timer.Reset(t.timeout)
	t.mu.Unlock()
}

func (t *timedBody) disarm() {
	t.mu.Lock()
	t.armed = false
	t.timer.Stop()
	t.mu.Unlock()
}

func (t *timedBody) Read(p []byte) (int, error) {
	t.arm()
	n, err := t.inner.Read(p)
	t.disarm()
	if err != nil && err != io.EOF {
		if cause := context.Cause(t.ctx); errors.Is(cause, errObjectTransfer) {
			err = cause
		} else if !errors.Is(err, errObjectGone) {
			err = fmt.Errorf("%w: %w", errObjectTransfer, err)
		}
		t.mu.Lock()
		if t.failed == nil {
			t.failed = err
		}
		t.mu.Unlock()
	}
	return n, err
}

// transferFailure replaces a decoding error with the transfer error that
// cut the body short, if there was one.
func transferFailure(ctx context.Context, body io.Reader, err error) error {
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if t, ok := body.(*timedBody); ok {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.failed != nil {
			return t.failed
		}
	}
	return err
}

func (t *timedBody) Close() error {
	err := t.inner.Close()
	t.cancel(nil)
	return err
}

// readFailure classifies an error from decoding an object's body.
func readFailure(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, errObjectTransfer) || errors.Is(err, errObjectGone) {
		return err
	}
	return objectContentError{err}
}
