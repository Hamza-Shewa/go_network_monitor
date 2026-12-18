package process

import "testing"

func TestDrivePath(t *testing.T) {
	m := &deviceMap{read: func() map[string]string {
		return map[string]string{
			"C:": `\Device\HarddiskVolume3`,
			"D:": `\Device\HarddiskVolume30`,
			"Y:": `\Device\HarddiskVolume3`,
			"S:": `\??\C:\work`,
		}
	}}
	tests := []struct{ name, in, want string }{
		{"normal", `\Device\HarddiskVolume3\Windows\x.exe`, `C:\Windows\x.exe`},
		{"longer device name", `\Device\HarddiskVolume30\x.exe`, `D:\x.exe`},
		{"other case", `\DEVICE\harddiskvolume3\X.exe`, `C:\X.exe`},
		{"unknown device", `\Device\HarddiskVolume9\x.exe`, `\Device\HarddiskVolume9\x.exe`},
		{"network share", `\Device\Mup\server\x.exe`, `\Device\Mup\server\x.exe`},
		{"already a drive path", `C:\x.exe`, `C:\x.exe`},
		{"no file", `\Device\HarddiskVolume3`, `\Device\HarddiskVolume3`},
		{"no device", `\Device\\x.exe`, `\Device\\x.exe`},
		{"not a path", `Registry`, `Registry`},
		{"empty", ``, ``},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := m.drivePath(tt.in); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDevicesAreReadAgainForANewDrive(t *testing.T) {
	reads := 0
	devices := map[string]string{"C:": `\Device\HarddiskVolume3`}
	m := &deviceMap{read: func() map[string]string { reads++; return devices }}
	for range 3 {
		m.drivePath(`\Device\HarddiskVolume3\x.exe`)
	}
	if reads != 1 {
		t.Fatalf("%d reads for a known drive, want 1", reads)
	}

	devices = map[string]string{"C:": `\Device\HarddiskVolume3`, "F:": `\Device\HarddiskVolume9`}
	if got := m.drivePath(`\Device\HarddiskVolume9\x.exe`); got != `F:\x.exe` {
		t.Fatalf("got %q for a drive plugged in later", got)
	}
}
