// Run with go run testdata/https_fixture.go <CA file>.
package main

import (
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
)

func main() {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS.ServerName != "example.com" || r.Method != http.MethodGet || r.URL.Path != "/" {
			http.Error(w, "unexpected guest request", http.StatusBadRequest)
			return
		}
		if body, err := io.ReadAll(r.Body); err != nil || len(body) != 0 && string(body) != "ping" {
			http.Error(w, "unexpected guest request body", http.StatusBadRequest)
			return
		}
		w.Header().Set("Trailer", "X-Trace")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, "pong")
		w.Header().Set("X-Trace", "ready")
	}))
	defer server.Close()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(os.Args[1], ca, 0600); err != nil {
		panic(err)
	}
	fmt.Println(server.Listener.Addr())
	<-make(chan struct{})
}
