package pipeapi

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/Microsoft/go-winio"
)

// pipeAccess lets the system and administrators do anything, and users signed
// in at this PC read and write. Logons over the network are refused.
//
// 0x12019b is read and write without FILE_CREATE_PIPE_INSTANCE (0x4). With that
// right a user could add a server of their own to this pipe and answer in the
// service's name.
const pipeAccess = "D:P(D;;GA;;;NU)(A;;GA;;;SY)(A;;GA;;;BA)(A;;0x12019b;;;IU)"

// Listen creates the pipe. It fails when the pipe already exists.
func Listen(name string) (net.Listener, error) {
	listener, err := winio.ListenPipe(name, &winio.PipeConfig{SecurityDescriptor: pipeAccess})
	if err != nil {
		return nil, fmt.Errorf("create pipe %s: %w", name, err)
	}
	return listener, nil
}

// Serve answers until ctx is cancelled, then finishes running requests.
func Serve(ctx context.Context, listener net.Listener, handler http.Handler) error {
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       time.Minute,
		// An app ID is a path and can be long, and URL encoding triples it.
		MaxHeaderBytes: 128 << 10,
	}
	served := make(chan error, 1)
	go func() { served <- server.Serve(limit(listener, maxConnections)) }()

	select {
	case err := <-served:
		return fmt.Errorf("serve pipe: %w", err)
	case <-ctx.Done():
	}
	stopping, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := server.Shutdown(stopping); err != nil {
		server.Close()
	}
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve pipe: %w", err)
	}
	return nil
}
