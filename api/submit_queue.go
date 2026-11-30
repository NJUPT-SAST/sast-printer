package api

import (
	"context"
	"net"
	"strconv"

	"goprint/cups"
	"strings"
	"sync"
	"time"

	"goprint/api/submitqueue"
)

var printPreparationQueue = submitqueue.NewLimited(2)
var feishuExportQueue = submitqueue.NewLimited(2)
var previewQueue = submitqueue.New()
var printerSubmitQueues sync.Map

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

func acquireQueue(ctx context.Context, queue submitqueue.Queue) (func(), error) {
	if err := queue.Acquire(ctx, printQueueWaitTimeout()); err != nil {
		return nil, err
	}
	return sync.OnceFunc(queue.Release), nil
}

func acquirePreviewQueue(ctx context.Context) (func(), error) {
	return acquireQueue(ctx, previewQueue)
}

func submitToPrinter(ctx context.Context, client *cups.CupsClient, printer string, path string, opts cups.PrintOptions) (string, error) {
	key := net.JoinHostPort(strings.ToLower(client.Host), strconv.Itoa(client.Port)) + "/" + strings.ToLower(printer)
	queue, ok := printerSubmitQueues.Load(key)
	if !ok {
		queue, _ = printerSubmitQueues.LoadOrStore(key, submitqueue.New())
	}
	release, err := acquireQueue(ctx, queue.(submitqueue.Queue))
	if err != nil {
		return "", err
	}
	defer release()

	// Once submission starts, retain the CUPS response even if the browser disconnects.
	return client.SubmitJob(printer, path, opts)
}
