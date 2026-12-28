//go:build windows

package realpath

import (
	"strings"

	"golang.org/x/sys/windows"
)

// volumeNameDOS is GetFinalPathNameByHandle's VOLUME_NAME_DOS (0).
const volumeNameDOS = 0

// Native is fs.realpathSync.native on Windows, as libuv's
// fs__realpath_handle has it: the final path of an opened handle
// (GetFinalPathNameByHandle with the DOS volume name, links and junctions
// followed, the on-disk case), its \\?\ prefix dropped and \\?\UNC\
// turned back into \\.
func Native(p string) (string, error) {
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 512)
	for {
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), volumeNameDOS)
		if err != nil {
			return "", err
		}
		if int(n) < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]uint16, n+1)
	}
	s := windows.UTF16ToString(buf)
	switch {
	case strings.HasPrefix(s, `\\?\UNC\`):
		return `\\` + s[len(`\\?\UNC\`):], nil
	case strings.HasPrefix(s, `\\?\`):
		return s[len(`\\?\`):], nil
	}
	return s, nil
}
