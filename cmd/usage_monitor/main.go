// Command usage_monitor shows live network and system usage in the Windows
// notification area, and which apps use the network.
//
// Without arguments it runs the tray. The other modes are started by the tray
// or by Windows:
//
//	usage_monitor window [-tab graph|apps|alerts|system] [-demo]
//	usage_monitor service
//	usage_monitor install
//	usage_monitor uninstall
//	usage_monitor demo       the tray with made-up traffic, for trying it out
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"

	"usage_monitor/internal/infra/logfile"
	"usage_monitor/internal/infra/winsvc"
)

const (
	maxLogBytes = 1 << 20
	// exitExplained tells the tray that the user already knows what went wrong.
	exitExplained = 3
)

// explainedError was already shown to the user.
type explainedError struct{ error }

func (e explainedError) Unwrap() error { return e.error }

func main() {
	useSystemLibrariesOnly()
	mode, args := "tray", []string(nil)
	if len(os.Args) > 1 {
		mode, args = os.Args[1], os.Args[2:]
	}
	if err := run(mode, args); err != nil {
		log.Printf("%s: %v", mode, err)
		if errors.As(err, new(explainedError)) {
			os.Exit(exitExplained)
		}
		os.Exit(1)
	}
}

// useSystemLibrariesOnly stops Windows from looking for libraries next to the
// program, in the current folder and in PATH. Anyone could put one there, such as
// in Downloads, and it would run as this program.
func useSystemLibrariesOnly() {
	if err := windows.SetDefaultDllDirectories(windows.LOAD_LIBRARY_SEARCH_SYSTEM32); err != nil {
		log.Printf("limit where libraries come from: %v", err)
	}
}

func run(mode string, args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if mode != "window" && len(args) > 0 {
		return fmt.Errorf("unexpected argument %q", args[0])
	}
	switch mode {
	case "tray":
		defer logToUserFile("usage_monitor.log")()
		return logged(trayOrWindow(ctx, false, func(ctx context.Context) error { return runTray(ctx, false) }))
	case "demo":
		defer logToUserFile("demo.log")()
		return logged(trayOrWindow(ctx, true, runDemo))
	case "window":
		flags := flag.NewFlagSet("window", flag.ContinueOnError)
		tab := flags.String("tab", "graph", "graph, apps, alerts or system")
		demo := flags.Bool("demo", false, "show the demo's traffic")
		if err := flags.Parse(args); err != nil {
			return err
		}
		defer logToUserFile("window.log")()
		return logged(showWindow(ctx, *tab, *demo))
	case winsvc.ServiceCommand:
		return runService()
	case "install":
		return runInstall()
	case "uninstall":
		return runUninstall()
	}
	return fmt.Errorf("unknown mode %q", mode)
}

// logged writes an error to the log file before that file is closed.
func logged(err error) error {
	if err != nil {
		log.Printf("failed: %v", err)
	}
	return err
}

func userFolder() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("find the folder for app data: %w", err)
	}
	return filepath.Join(dir, "usage_monitor"), nil
}

// logToUserFile also writes the log to a file, because the released app has no
// console. Without a usable folder the log only goes to stderr.
func logToUserFile(name string) (closeLog func()) {
	folder, err := userFolder()
	if err != nil {
		log.Printf("no log file: %v", err)
		return func() {}
	}
	closeLog, err = logTo(filepath.Join(folder, name))
	if err != nil {
		log.Printf("no log file: %v", err)
		return func() {}
	}
	return closeLog
}

func logTo(path string) (closeLog func(), err error) {
	file, err := logfile.Open(path, maxLogBytes)
	if err != nil {
		return nil, err
	}
	// The file comes first: without a console, writing to stderr fails.
	log.SetOutput(io.MultiWriter(file, os.Stderr))
	return func() {
		log.SetOutput(os.Stderr)
		if err := file.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			log.Printf("close log file: %v", err)
		}
	}, nil
}
