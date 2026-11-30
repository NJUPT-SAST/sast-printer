package submitqueue

import (
	"context"
	"fmt"
	"time"
)

const DefaultWaitTimeout = 60 * time.Second

type Queue chan struct{}

func New() Queue {
	q := make(Queue, 1)
	q <- struct{}{}
	return q
}

func (q Queue) Acquire(ctx context.Context, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = DefaultWaitTimeout
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	select {
	case <-waitCtx.Done():
		if waitCtx.Err() == context.DeadlineExceeded {
			return fmt.Errorf("print submit queue wait timeout after %s", timeout)
		}
		return waitCtx.Err()
	case <-q:
		if err := waitCtx.Err(); err != nil {
			q.Release()
			return err
		}
		return nil
	}
}

func (q Queue) Release() {
	q <- struct{}{}
}
