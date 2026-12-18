package winsvc

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// folderAccess gives the folder, and everything created in it, to the system
// and administrators only.
const folderAccess = "O:BAG:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"

// ErrUntrustedFolder means someone without admin rights made the folder first.
var ErrUntrustedFolder = errors.New("folder was not created by the system or an administrator")

// SecureFolder creates a folder only the system and administrators can use.
//
// Any user may create folders in ProgramData. Someone could create ours first,
// keep control of it and plant a database or a link for the service to follow.
// An existing folder is therefore only used when the system or administrators
// own it and it is a real folder.
func SecureFolder(path string) error {
	return secureFolder(path, folderAccess, func(owner *windows.SID) bool {
		return owner.IsWellKnown(windows.WinLocalSystemSid) || owner.IsWellKnown(windows.WinBuiltinAdministratorsSid)
	})
}

func secureFolder(path, access string, trusted func(owner *windows.SID) bool) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return fmt.Errorf("folder %q: %w", path, err)
	}
	descriptor, err := windows.SecurityDescriptorFromString(access)
	if err != nil {
		return fmt.Errorf("access rules for %s: %w", path, err)
	}
	attributes := &windows.SecurityAttributes{SecurityDescriptor: descriptor}
	attributes.Length = uint32(unsafe.Sizeof(*attributes))
	err = windows.CreateDirectory(name, attributes)
	if err == nil {
		return nil
	}
	if !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return fmt.Errorf("create folder %s: %w", path, err)
	}

	// Check and fix through one handle, so that the folder cannot be swapped in
	// between. OPEN_REPARSE_POINT opens a link itself, not its target.
	handle, err := windows.CreateFile(name, windows.READ_CONTROL|windows.WRITE_DAC|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return fmt.Errorf("open folder %s: %w", path, err)
	}
	defer windows.CloseHandle(handle)

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return fmt.Errorf("inspect folder %s: %w", path, err)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return fmt.Errorf("%s: %w: it is a link or a file", path, ErrUntrustedFolder)
	}
	current, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("read owner of %s: %w", path, err)
	}
	owner, _, err := current.Owner()
	if err != nil {
		return fmt.Errorf("read owner of %s: %w", path, err)
	}
	if !trusted(owner) {
		return fmt.Errorf("%s: %w: it belongs to %s", path, ErrUntrustedFolder, owner)
	}

	rules, _, err := descriptor.DACL()
	if err != nil {
		return fmt.Errorf("access rules for %s: %w", path, err)
	}
	if err := windows.SetSecurityInfo(handle, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, rules, nil); err != nil {
		return fmt.Errorf("protect folder %s: %w", path, err)
	}
	return nil
}
