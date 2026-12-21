package command

import (
	"path/filepath"
	"syscall"
	"unsafe"
)

// Git for Windows registers its actual install root in the user or machine
// registry. Portable distributions can be found through PATH.
func registeredGitBashDirectories() []string {
	var dirs []string
	for _, hive := range []syscall.Handle{syscall.HKEY_CURRENT_USER, syscall.HKEY_LOCAL_MACHINE} {
		for _, view := range []uint32{syscall.KEY_WOW64_64KEY, syscall.KEY_WOW64_32KEY} {
			if root := gitInstallRoot(hive, view); filepath.IsAbs(root) {
				dirs = append(dirs, filepath.Join(root, "bin"))
			}
		}
	}
	return dirs
}

func gitInstallRoot(hive syscall.Handle, view uint32) string {
	key := syscall.StringToUTF16Ptr(`Software\GitForWindows`)
	name := syscall.StringToUTF16Ptr("InstallPath")
	var handle syscall.Handle
	if err := syscall.RegOpenKeyEx(hive, key, 0, syscall.KEY_QUERY_VALUE|view, &handle); err != nil {
		return ""
	}
	defer syscall.RegCloseKey(handle)

	var size, kind uint32
	if err := syscall.RegQueryValueEx(handle, name, nil, &kind, nil, &size); err != nil ||
		kind != syscall.REG_SZ || size == 0 || size%2 != 0 || size > 64<<10 {
		return ""
	}
	value := make([]uint16, size/2)
	if err := syscall.RegQueryValueEx(handle, name, nil, &kind, (*byte)(unsafe.Pointer(&value[0])), &size); err != nil ||
		kind != syscall.REG_SZ || size%2 != 0 || size/2 > uint32(len(value)) {
		return ""
	}
	return syscall.UTF16ToString(value[:size/2])
}
