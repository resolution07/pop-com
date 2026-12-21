package main

import (
	"errors"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"

	"pop-com/internal/opcom"
	"pop-com/internal/server"
)

func envString(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
		log.Printf("ignoring invalid %s=%q", key, v)
	}
	return def
}

func main() {
	addr := envString("POPCOM_ADDR", ":8080")
	portPath := envString("POPCOM_PORT", "/dev/ttyUSB0")
	baud := envInt("POPCOM_BAUD", opcom.DefaultBaudRate)

	svc := server.NewService(portPath, baud)
	if err := svc.Open(); err != nil {
		log.Printf("open %s: %v (will retry on demand)", portPath, err)
	} else {
		log.Printf("port %s opened at %d baud", portPath, baud)
	}

	httpSrv := &http.Server{
		Addr:              addr,
		Handler:           server.New(svc).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Printf("pop-com web listening on http://localhost%s", addr)
	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
