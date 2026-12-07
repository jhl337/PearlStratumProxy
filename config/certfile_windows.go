package config

import (
	"errors"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows ignores POSIX permission bits. Apply a protected DACL at creation,
// before the first private-key byte is written, even in a shared installation.
func createPrivateKeyFile(path string) (*os.File, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;SY)(A;;FA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		return nil, err
	}
	var sa windows.SecurityAttributes
	sa.Length, sa.SecurityDescriptor = uint32(unsafe.Sizeof(sa)), sd
	dir, err := windows.UTF16PtrFromString(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	if err := windows.CreateDirectory(dir, &sa); err != nil && err != windows.ERROR_ALREADY_EXISTS {
		return nil, err
	}
	attrs, err := windows.GetFileAttributes(dir)
	if err != nil {
		return nil, err
	}
	if attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return nil, errors.New("私钥目录必须是实际目录")
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE|windows.READ_CONTROL, 0, &sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	// FAT and some network shares don't preserve ACLs. Fail closed there.
	actual, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err == nil {
		control, _, e := actual.Control()
		if e != nil || control&windows.SE_DACL_PROTECTED == 0 {
			err = errors.New("私钥目录需要支持 Windows 访问控制的文件系统")
		}
	}
	if err != nil {
		windows.CloseHandle(h)
		os.Remove(path)
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}
