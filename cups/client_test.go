package cups

import (
	"bufio"
	"bytes"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"

	ipp "github.com/phin1x/go-ipp"
)

func TestCUPSRequestsUseLowercaseLanguageAndShareConnection(t *testing.T) {
	var connections atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request, err := ipp.NewRequestDecoder(bufio.NewReader(r.Body)).Decode(nil)
		if err != nil {
			t.Errorf("decode IPP request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if got := request.OperationAttributes[ipp.AttributeNaturalLanguage]; got != "en-us" {
			t.Errorf("IPP request language = %v, want en-us", got)
		}
		response := ipp.NewResponse(ipp.StatusOk, request.RequestId)
		if request.Operation == ipp.OperationGetJobAttributes {
			response.StatusCode = ipp.StatusErrorBadRequest
		} else {
			response.PrinterAttributes = []ipp.Attributes{{
				ipp.AttributePrinterName: {{Tag: ipp.TagName, Value: "test"}},
			}}
		}
		reply, err := response.Encode()
		if err != nil {
			t.Errorf("encode IPP response: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/ipp")
		_, _ = w.Write(reply)
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	server.Start()
	defer server.Close()

	host, rawPort, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(rawPort)
	if err != nil {
		t.Fatal(err)
	}

	var ippErr ipp.IPPError
	if _, err := NewCupsClient(host, port, "goprint", false).GetPrintJobDetails(1); !errors.As(err, &ippErr) || ippErr.Status != ipp.StatusErrorBadRequest {
		t.Fatalf("GetPrintJobDetails error = %v, want IPP bad request", err)
	}
	if _, err := NewCupsClient(host, port, "goprint", false).GetPrinterDetails("test"); err != nil {
		t.Fatalf("GetPrinterDetails: %v", err)
	}
	if got := connections.Load(); got != 1 {
		t.Errorf("accepted TCP connections = %d, want 1", got)
	}
}

func TestSubmitJobSendsCopiesCollateAndSidesToCUPS(t *testing.T) {
	type captured struct {
		opAttrs  map[string]any
		jobAttrs map[string]any
		body     []byte
	}

	var last captured
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var docBuf bytes.Buffer
		request, err := ipp.NewRequestDecoder(bufio.NewReader(r.Body)).Decode(&docBuf)
		if err != nil {
			t.Errorf("decode IPP request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		last = captured{
			opAttrs:  request.OperationAttributes,
			jobAttrs: request.JobAttributes,
			body:     docBuf.Bytes(),
		}

		response := ipp.NewResponse(ipp.StatusOk, request.RequestId)
		response.JobAttributes = []ipp.Attributes{{
			ipp.AttributeJobID: {{Tag: ipp.TagInteger, Value: 42}},
		}}
		reply, err := response.Encode()
		if err != nil {
			t.Errorf("encode IPP response: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/ipp")
		_, _ = w.Write(reply)
	}))
	defer server.Close()

	host, rawPort, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(rawPort)
	if err != nil {
		t.Fatal(err)
	}

	pdfPath := filepath.Join(t.TempDir(), "sample.pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.4\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	client := NewCupsClient(host, port, "goprint", false)

	cases := []struct {
		name         string
		opts         PrintOptions
		wantCopies   int
		wantHandling string
		wantSides    string
	}{
		{
			name:         "auto duplex collated multi-copy",
			opts:         PrintOptions{Copies: 3, Collate: true, Sides: "two-sided-long-edge", Title: "doc.pdf"},
			wantCopies:   3,
			wantHandling: handlingCollatedCopies,
			wantSides:    "two-sided-long-edge",
		},
		{
			name:         "auto duplex uncollated short-edge",
			opts:         PrintOptions{Copies: 2, Collate: false, Sides: "two-sided-short-edge", Title: "slides.pdf"},
			wantCopies:   2,
			wantHandling: handlingUncollatedCopies,
			wantSides:    "two-sided-short-edge",
		},
		{
			name:         "explicit one-sided single copy",
			opts:         PrintOptions{Copies: 1, Collate: true, Sides: "one-sided", Title: "single.pdf"},
			wantCopies:   1,
			wantHandling: "",
			wantSides:    "one-sided",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			jobID, err := client.SubmitJob("sast-duplex-printer", pdfPath, tc.opts)
			if err != nil {
				t.Fatalf("SubmitJob: %v", err)
			}
			if jobID != "42" {
				t.Fatalf("jobID = %q, want 42", jobID)
			}
			if _, exists := last.opAttrs[ipp.AttributeCopies]; exists {
				t.Fatalf("copies must not be sent in OperationAttributes, got %v", last.opAttrs[ipp.AttributeCopies])
			}
			if got := last.jobAttrs[ipp.AttributeCopies]; got != tc.wantCopies {
				t.Fatalf("copies = %v, want %d", got, tc.wantCopies)
			}
			if got := last.jobAttrs[ipp.AttributeSides]; got != tc.wantSides {
				t.Fatalf("sides = %v, want %q", got, tc.wantSides)
			}
			gotHandling, hasHandling := last.jobAttrs[attributeMultipleDocumentHandling]
			if tc.wantHandling == "" {
				if hasHandling {
					t.Fatalf("unexpected multiple-document-handling=%v for single copy", gotHandling)
				}
			} else if gotHandling != tc.wantHandling {
				t.Fatalf("multiple-document-handling = %v, want %q", gotHandling, tc.wantHandling)
			}
			if !bytes.Equal(last.body, []byte("%PDF-1.4\n")) {
				t.Fatalf("uploaded document body mismatch: %q", last.body)
			}
		})
	}
}
