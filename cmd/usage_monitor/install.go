package main

import (
	"errors"
	"fmt"
	"log"
	"os"

	"golang.org/x/sys/windows"

	"usage_monitor/internal/infra/winsvc"
)

const messageTitle = "Usage Monitor"

// runElevated starts this program again with admin rights. Windows asks the
// user first.
func runElevated(mode string) {
	if err := startElevated(mode); err != nil && !errors.Is(err, windows.ERROR_CANCELLED) {
		log.Printf("%s with admin rights: %v", mode, err)
		showMessage(fmt.Sprintf("Could not start the %s: %v", mode, err), windows.MB_ICONERROR)
	}
}

func startElevated(mode string) error {
	program, err := os.Executable()
	if err != nil {
		return err
	}
	verb, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	file, err := windows.UTF16PtrFromString(program)
	if err != nil {
		return err
	}
	arguments, err := windows.UTF16PtrFromString(mode)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verb, file, arguments, nil, windows.SW_SHOWNORMAL)
}

func isElevated() bool { return windows.GetCurrentProcessToken().IsElevated() }

func runInstall() error {
	if !isElevated() {
		return startElevated("install")
	}
	if err := winsvc.Install(); err != nil {
		showMessage(fmt.Sprintf("The background service could not be installed.\n\n%v", err), windows.MB_ICONERROR)
		return err
	}
	showMessage("The background service is installed and recording.\n\nFor the first 10 minutes, apps that use the network are noted without a pop-up. After that, each new app raises one.", windows.MB_ICONINFORMATION)
	return nil
}

func runUninstall() error {
	if !isElevated() {
		return startElevated("uninstall")
	}
	const yes, no = 6, 7
	answer := showMessage("The background service will be removed.\n\nAlso delete the recorded history? This cannot be undone.", windows.MB_YESNOCANCEL|windows.MB_ICONQUESTION|windows.MB_DEFBUTTON2)
	if answer != yes && answer != no {
		return nil
	}
	if err := winsvc.Uninstall(answer == yes); err != nil {
		showMessage(fmt.Sprintf("The background service could not be removed completely.\n\n%v", err), windows.MB_ICONERROR)
		return err
	}
	showMessage("The background service is removed.", windows.MB_ICONINFORMATION)
	return nil
}

func showMessage(text string, style uint32) int32 {
	body, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return 0
	}
	title, err := windows.UTF16PtrFromString(messageTitle)
	if err != nil {
		return 0
	}
	answer, _ := windows.MessageBox(0, body, title, style|windows.MB_SETFOREGROUND)
	return answer
}
