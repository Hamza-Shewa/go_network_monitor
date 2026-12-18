package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"time"

	"golang.org/x/sys/windows"

	"usage_monitor/internal/app/traffic"
	"usage_monitor/internal/infra/etw"
	"usage_monitor/internal/infra/process"
	"usage_monitor/internal/infra/store"
	"usage_monitor/internal/infra/winsvc"
	"usage_monitor/internal/interfaces/pipeapi"
	"usage_monitor/internal/protocol"
)

// runBackend records traffic and answers on listener until ctx is cancelled.
// When either part fails, both stop and what was recorded is saved.
func runBackend(ctx context.Context, source traffic.FlowSource, names traffic.ProcessNames, history traffic.Store, listener net.Listener, ready func()) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	recorder, err := traffic.NewRecorder(ctx, source, names, history, time.Now)
	if err != nil {
		listener.Close()
		return err
	}
	served := make(chan error, 1)
	go func() {
		defer cancel()
		served <- pipeapi.Serve(ctx, listener, pipeapi.NewHandler(recorder))
	}()
	ready()
	err = recorder.Run(ctx)
	cancel()
	return errors.Join(err, <-served)
}

// recordHistory runs record on the history at path. When that history turns out to
// be damaged, at any time, it is set aside and recording goes on with a new one.
func recordHistory(ctx context.Context, path string, record func(*store.Store) error) error {
	err := withHistory(ctx, path, record)
	if !errors.Is(err, store.ErrDamaged) {
		return err
	}
	if err := setAside(path, err); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return nil
	}
	// Only once: when a new history is damaged right away, the disk is the
	// problem, and Windows restarts the service with growing pauses.
	return withHistory(ctx, path, record)
}

func withHistory(ctx context.Context, path string, record func(*store.Store) error) error {
	history, err := store.Open(ctx, path, time.Now)
	if err != nil {
		return err
	}
	return errors.Join(record(history), history.Close())
}

// setAside keeps a damaged history under another name.
func setAside(path string, damage error) error {
	aside := path + ".damaged-" + time.Now().UTC().Format("20060102-150405")
	log.Printf("history is damaged (%v); keeping it as %s and starting a new one", damage, aside)
	// The write-ahead files belong to the database and must move with it.
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Rename(path+suffix, aside+suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("set damaged history aside: %w", err)
		}
	}
	return nil
}

func runService() error {
	return winsvc.Run(func(ctx context.Context, ready func()) error {
		folder, err := winsvc.DataFolder()
		if err != nil {
			return err
		}
		// Before anything is read or written there.
		if err := winsvc.SecureFolder(folder); err != nil {
			return err
		}
		closeLog, err := logTo(folder + `\service.log`)
		if err != nil {
			return err
		}
		defer closeLog()
		log.Printf("service starting")

		err = recordHistory(ctx, folder+`\history.db`, func(history *store.Store) error {
			listener, err := pipeapi.Listen(protocol.PipeName)
			if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
				return fmt.Errorf("another program already uses the service's pipe: %w", err)
			}
			if err != nil {
				return err
			}
			names := process.NewNames()
			return runBackend(ctx, etw.NewSource(names), names, history, listener, ready)
		})
		if err != nil {
			log.Printf("service failed: %v", err)
			return err
		}
		log.Printf("service stopped")
		return nil
	})
}
