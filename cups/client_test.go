package cups

import (
	"bufio"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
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
