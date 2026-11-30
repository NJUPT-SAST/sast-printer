package api

import (
	"context"
	"strings"
	"sync"
	"time"

	"goprint/api/submitqueue"
)

var printQueue = submitqueue.New()
var previewQueue = submitqueue.New()

func printQueueWaitTimeout() time.Duration {
	cfg := getConfig()
	if cfg == nil {
		return submitqueue.DefaultWaitTimeout
	}
	timeout, err := time.ParseDuration(strings.TrimSpace(cfg.Printing.QueueWaitTimeout))
	if err != nil || timeout <= 0 {
		return submitqueue.DefaultWaitTimeout
	}
	return timeout
}

func acquirePrintSubmitQueue(ctx context.Context) error {
	return printQueue.Acquire(ctx, printQueueWaitTimeout())
}

func releasePrintSubmitQueue() {
	printQueue.Release()
}

func acquirePreviewQueue(ctx context.Context) (func(), error) {
	if err := previewQueue.Acquire(ctx, printQueueWaitTimeout()); err != nil {
		return nil, err
	}
	return sync.OnceFunc(previewQueue.Release), nil
}
