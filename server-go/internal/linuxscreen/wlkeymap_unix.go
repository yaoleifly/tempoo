//go:build unix

package linuxscreen

import (
	"errors"
	"net"
	"os"
	"syscall"
)

// sendKeymap hands the compositor the keymap: an open file, passed along
// the socket.
func sendKeymap(c net.Conn, text string) error {
	u, ok := c.(*net.UnixConn)
	if !ok {
		return errors.New("The keymap needs a unix socket")
	}
	f, err := os.CreateTemp("", "alma-keymap-*")
	if err != nil {
		return err
	}
	defer f.Close()
	// Only the open file is needed; nothing stays behind.
	_ = os.Remove(f.Name())
	if _, err := f.WriteString(text + "\x00"); err != nil {
		return err
	}
	if _, _, err := u.WriteMsgUnix(keymapRequest(text), syscall.UnixRights(int(f.Fd())), nil); err != nil {
		return wireErr(err)
	}
	return nil
}
