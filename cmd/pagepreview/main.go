// Command pagepreview shows the page of the main window with made-up data, in a
// normal browser or in the real window. It is a development tool and is never
// shipped.
//
//	go run ./cmd/pagepreview
//	go run ./cmd/pagepreview -window -state problem -tab apps
package main

import (
	"context"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"usage_monitor/internal/interfaces/windows/window"
)

//go:embed preview.js
var transport string

func main() {
	address := flag.String("addr", "127.0.0.1:8321", "address of the preview server; must be on this computer")
	inWindow := flag.Bool("window", false, "open the real window instead of a server")
	state := flag.String("state", stateNormal, "state for -window; in a browser use ?state=")
	tab := flag.String("tab", "", "first tab for -window; in a browser use ?tab=")
	closeAfter := flag.Duration("for", 0, "stop by itself after this time")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if *closeAfter > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *closeAfter)
		defer cancel()
	}

	var err error
	if *inWindow {
		err = showWindow(ctx, *state, *tab)
	} else {
		err = serve(ctx, *address)
	}
	if err != nil {
		log.Fatal(err)
	}
}

func showWindow(ctx context.Context, state, tab string) error {
	service, err := newFakeService(state, time.Now)
	if err != nil {
		return err
	}
	return window.Run(ctx, window.Options{
		API:            service,
		System:         service.System,
		SystemInterval: time.Second,
		StartTab:       tab,
		DataDir:        filepath.Join(os.TempDir(), "usage_monitor_preview"),
		Debug:          true,
	})
}

func serve(ctx context.Context, address string) error {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	if ip := listener.Addr().(*net.TCPAddr).IP; !ip.IsLoopback() {
		listener.Close()
		return fmt.Errorf("%s can be reached from other computers; use 127.0.0.1", address)
	}
	server := &http.Server{Handler: newHandler(), ReadHeaderTimeout: 5 * time.Second}
	stop := context.AfterFunc(ctx, func() { server.Close() })
	defer stop()

	base := "http://" + listener.Addr().String()
	for _, state := range states {
		fmt.Printf("%s/?tab=graph&state=%s\n", base, state)
	}
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func newHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		page, err := window.PreviewPage(r.URL.Query().Get("tab"), transport)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		io.WriteString(w, page)
	})
	mux.HandleFunc("POST /bridge", func(w http.ResponseWriter, r *http.Request) {
		service, err := newFakeService(r.URL.Query().Get("state"), time.Now)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		answer, ok := window.NewBridge(service, service.System, time.Second).Handle(r.Context(), string(body))
		if !ok {
			http.Error(w, "not a request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, answer)
	})
	return mux
}
