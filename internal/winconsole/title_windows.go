//go:build windows

package winconsole

import (
	"syscall"
	"unsafe"
)

var (
	kernel32            = syscall.NewLazyDLL("kernel32.dll")
	procSetConsoleTitle = kernel32.NewProc("SetConsoleTitleW")
)

// SetTitle updates the Windows console window title.
func SetTitle(title string) error {
	ptr, err := syscall.UTF16PtrFromString(title)
	if err != nil {
		return err
	}
	r1, _, callErr := procSetConsoleTitle.Call(uintptr(unsafe.Pointer(ptr)))
	if r1 == 0 {
		if callErr != nil && callErr != syscall.Errno(0) {
			return callErr
		}
		return syscall.EINVAL
	}
	return nil
}
