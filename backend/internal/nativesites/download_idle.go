package nativesites

import (
	"context"
	"errors"
	"io"
	"time"
)

var ErrMediaIdleTimeout = errors.New("image download stalled without body progress")

// mediaIdleBody monitors reads from the actual HTTP response, before sniffing
// or buffering. Cancellation of its request unblocks the transport's Read.
type mediaIdleBody struct {
	io.ReadCloser
	ctx    context.Context
	cancel context.CancelCauseFunc
	idle   time.Duration

	deadline time.Time
	timer    *time.Timer
	fired    chan struct{}
}

func (b *mediaIdleBody) Read(p []byte) (int, error) {
	if cause := context.Cause(b.ctx); cause != nil {
		return 0, cause
	}
	if b.timer == nil {
		b.deadline = time.Now().Add(b.idle)
		b.fired = make(chan struct{})
		b.timer = time.AfterFunc(b.idle, func() {
			b.cancel(ErrMediaIdleTimeout)
			close(b.fired)
		})
	} else {
		remaining := time.Until(b.deadline)
		if remaining <= 0 {
			b.cancel(ErrMediaIdleTimeout)
			return 0, context.Cause(b.ctx)
		}
		b.timer.Reset(remaining)
	}
	n, err := b.ReadCloser.Read(p)
	if !b.timer.Stop() {
		// Do not reuse the timer or return before an already-fired callback
		// delivers the cancellation cause.
		<-b.fired
	}
	if cause := context.Cause(b.ctx); cause != nil {
		return 0, cause
	}
	if n > 0 {
		b.deadline = time.Now().Add(b.idle)
	}
	return n, err
}

func (b *mediaIdleBody) Close() error {
	b.cancel(nil)
	return b.ReadCloser.Close()
}
