package traffic

import "testing"

func TestAppFromPath(t *testing.T) {
	tests := []struct {
		path, name string
		id         AppID
	}{
		{`C:\Program Files\App\Tool.EXE`, "Tool", `c:\program files\app\tool.exe`},
		{`C:\x\run.com`, "run.com", `c:\x\run.com`},
		{`.exe`, ".exe", ".exe"},
		{"", "Unknown", UnknownApp},
	}
	for _, tt := range tests {
		if got := AppFromPath(tt.path); got.Name != tt.name || got.ID != tt.id || got.Path != tt.path {
			t.Errorf("AppFromPath(%q) = %+v, want name %q and id %q", tt.path, got, tt.name, tt.id)
		}
	}
	if AppFromPath(`C:\A.exe`).ID != AppFromPath(`c:\a.EXE`).ID {
		t.Error("two spellings of one path are different apps")
	}
}
