package api

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"goprint/cups"

	ipp "github.com/phin1x/go-ipp"
)

func TestSlowPrinterDoesNotBlockAnotherPrinter(t *testing.T) {
	firstRequest := make(chan struct{})
	releaseFirst := make(chan struct{})
	var unblock sync.Once
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req, err := ipp.NewRequestDecoder(bufio.NewReader(r.Body)).Decode(io.Discard)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/slow") {
			close(firstRequest)
			<-releaseFirst
		}
		resp := ipp.NewResponse(ipp.StatusOk, req.RequestId)
		resp.JobAttributes = []ipp.Attributes{{ipp.AttributeJobID: {{Tag: ipp.TagInteger, Value: 23}}}}
		packet, err := resp.Encode()
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/ipp")
		_, _ = w.Write(packet)
	}))
	defer backend.Close()
	defer unblock.Do(func() { close(releaseFirst) })

	host, port, _, _, err := parsePrinterURI("ipp://" + backend.Listener.Addr().String() + "/printers/slow")
	if err != nil {
		t.Fatal(err)
	}
	client := cups.NewCupsClient(host, port, "go-test", false)
	file := filepath.Join(t.TempDir(), "print.pdf")
	if err := createBlankPDF(file, 1); err != nil {
		t.Fatal(err)
	}

	finish := make(chan error, 1)
	go func() {
		_, err := submitToPrinter(context.Background(), client, "slow", file, cups.PrintOptions{Copies: 1})
		finish <- err
	}()
	select {
	case <-firstRequest:
	case err := <-finish:
		t.Fatalf("first job finished unexpectedly: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("slow printer was never reached")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if id, err := submitToPrinter(ctx, client, "fast", file, cups.PrintOptions{Copies: 1}); err != nil || id != "23" {
		t.Fatalf("fast printer returned %q, %v", id, err)
	}
	short, cancelShort := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancelShort()
	if _, err := submitToPrinter(short, client, "slow", file, cups.PrintOptions{Copies: 1}); err == nil {
		t.Fatal("second job entered a busy printer queue")
	}

	unblock.Do(func() { close(releaseFirst) })
	if err := <-finish; err != nil {
		t.Fatal(err)
	}
}
