package api

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"goprint/config"

	"github.com/gin-gonic/gin"
	ipp "github.com/phin1x/go-ipp"
)

func TestListPrintersKeepsHealthyQueuesWhenOneFails(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request, err := ipp.NewRequestDecoder(bufio.NewReader(r.Body)).Decode(nil)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		response := ipp.NewResponse(ipp.StatusOk, request.RequestId)
		response.PrinterAttributes = []ipp.Attributes{{
			ipp.AttributePrinterName:  {{Tag: ipp.TagName, Value: "ready"}},
			ipp.AttributePrinterState: {{Tag: ipp.TagEnum, Value: int(ipp.PrinterStateIdle)}},
		}}
		packet, err := response.Encode()
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/ipp")
		_, _ = w.Write(packet)
	}))
	defer backend.Close()

	old := getConfig()
	SetConfig(&config.Config{Printers: []config.PrinterConfig{
		{ID: "broken", URI: "invalid", Visible: true},
		{ID: "ready", URI: fmt.Sprintf("ipp://%s/printers/ready", backend.Listener.Addr()), Visible: true},
	}})
	t.Cleanup(func() { SetConfig(old) })

	router := gin.New()
	router.GET("/printers", ListPrinters)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/printers", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", response.Code, response.Body)
	}
	var body struct {
		Printers []struct{ ID, Status string }
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Printers) != 2 ||
		body.Printers[0].ID != "broken" || body.Printers[0].Status != "unavailable" ||
		body.Printers[1].ID != "ready" || body.Printers[1].Status != "idle" {
		t.Fatalf("unexpected printer list: %+v", body.Printers)
	}
}
