package process

import (
	"encoding/binary"
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// processPath returns the program file of a running process.
func processPath(processID uint32) (string, error) {
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, processID)
	if err != nil {
		return "", fmt.Errorf("open process %d: %w", processID, err)
	}
	defer windows.CloseHandle(process)

	buffer := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(buffer))
	if err := windows.QueryFullProcessImageName(process, 0, &buffer[0], &size); err != nil {
		return "", fmt.Errorf("read path of process %d: %w", processID, err)
	}
	return windows.UTF16ToString(buffer[:size]), nil
}

// readDevices returns the device behind each drive letter.
func readDevices() map[string]string {
	devices := make(map[string]string)
	letters, err := windows.GetLogicalDrives()
	if err != nil {
		return devices
	}
	buffer := make([]uint16, windows.MAX_PATH)
	for i := range 26 {
		if letters&(1<<i) == 0 {
			continue
		}
		drive := string(rune('A'+i)) + ":"
		name, err := windows.UTF16PtrFromString(drive)
		if err != nil {
			continue
		}
		if _, err := windows.QueryDosDevice(name, &buffer[0], uint32(len(buffer))); err != nil {
			continue
		}
		// The first string is the current device, older ones follow it.
		devices[drive] = windows.UTF16ToString(buffer)
	}
	return devices
}

// fileDescription returns the description in a program's version info, or an
// empty string when there is none.
func fileDescription(path string) string {
	const maxSize = 1 << 20
	size, err := windows.GetFileVersionInfoSize(path, nil)
	if err != nil || size == 0 || size > maxSize {
		return ""
	}
	info := make([]byte, size)
	if err := windows.GetFileVersionInfo(path, 0, size, unsafe.Pointer(&info[0])); err != nil {
		return ""
	}

	// Descriptions are stored per language. Try the ones the file lists, then US
	// English, which some files use without listing it.
	var languages []string
	if list, err := versionValue(info, `\VarFileInfo\Translation`, 1); err == nil {
		for ; len(list) >= 4; list = list[4:] {
			languages = append(languages, fmt.Sprintf("%04x%04x", binary.LittleEndian.Uint16(list), binary.LittleEndian.Uint16(list[2:])))
		}
	}
	languages = append(languages, "040904b0", "040904e4")

	for _, language := range languages {
		value, err := versionValue(info, `\StringFileInfo\`+language+`\FileDescription`, 2)
		if err != nil {
			continue
		}
		text := make([]uint16, len(value)/2)
		for i := range text {
			text[i] = binary.LittleEndian.Uint16(value[2*i:])
		}
		if description := windows.UTF16ToString(text); cleanDescription(description) != "" {
			return description
		}
	}
	return ""
}

// versionValue returns one value of a version info block. Windows reports its
// length in units of unitSize bytes.
func versionValue(info []byte, name string, unitSize int) ([]byte, error) {
	var value unsafe.Pointer
	var units uint32
	if err := windows.VerQueryValue(unsafe.Pointer(&info[0]), name, unsafe.Pointer(&value), &units); err != nil {
		return nil, err
	}
	// The length comes from the file, so a broken file can claim too much.
	start := uintptr(value) - uintptr(unsafe.Pointer(&info[0]))
	if start > uintptr(len(info)) {
		return nil, errors.New("value is outside the version info")
	}
	rest := info[start:]
	return rest[:min(len(rest), int(units)*unitSize)], nil
}
