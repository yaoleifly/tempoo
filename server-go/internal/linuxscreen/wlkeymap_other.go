//go:build !unix

package linuxscreen

import (
	"errors"
	"net"
)

func sendKeymap(net.Conn, string) error { return errors.New("The keymap needs a unix socket") }
