//go:build unix

package linuxscreen

import (
	"encoding/binary"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The keyboard over a real socket: what a compositor reads, the keymap's
// open file among it.
func TestVirtualKeyboard(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "alma-wl") // a socket's path must be short
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "wayland-1")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan string, 64)
	keymap := make(chan string, 1)
	gone := make(chan struct{})
	var server *net.UnixConn
	go func() {
		defer close(gone)
		c, err := ln.AcceptUnix()
		if err != nil {
			return
		}
		server = c
		buf, oob := make([]byte, 4096), make([]byte, 128)
		var in []byte
		var fd = -1
		for {
			n, m, _, _, err := c.ReadMsgUnix(buf, oob)
			if err != nil || n == 0 {
				return
			}
			if m > 0 {
				if msgs, err := syscall.ParseSocketControlMessage(oob[:m]); err == nil && len(msgs) == 1 {
					if fds, err := syscall.ParseUnixRights(&msgs[0]); err == nil && len(fds) == 1 {
						fd = fds[0]
					}
				}
			}
			in = append(in, buf[:n]...)
			for len(in) >= 8 {
				word := binary.LittleEndian.Uint32(in[4:])
				size := int(word >> 16)
				if len(in) < size {
					break
				}
				e := event{binary.LittleEndian.Uint32(in), word & 0xffff, append([]byte(nil), in[8:size]...)}
				in = in[size:]
				parts := []string{itoa(e.object) + "." + itoa(e.opcode)}
				for i := 0; i+4 <= len(e.body); i += 4 {
					parts = append(parts, itoa(binary.LittleEndian.Uint32(e.body[i:])))
				}
				got <- strings.Join(parts, " ")
				switch {
				case e.object == wlDisplay && e.opcode == displaySync:
					id := binary.LittleEndian.Uint32(e.body)
					if id == wlCallback {
						for _, g := range []global{{3, "wl_seat", 9}, {4, "wl_seat", 9}, {8, keyboardManager, 1}} {
							c.Write(wireMessage(wlRegistry, 0, wu(g.name), ws(g.iface), wu(g.version)))
						}
					}
					c.Write(wireMessage(id, 0, wu(1)))
				case e.object == keyboardID && e.opcode == keyboardKeymap:
					// As the compositor maps it: from the start, size bytes.
					f := os.NewFile(uintptr(fd), "keymap")
					b := make([]byte, binary.LittleEndian.Uint32(e.body[4:]))
					if _, err := io.ReadFull(io.NewSectionReader(f, 0, int64(len(b))), b); err != nil {
						b = []byte(err.Error())
					}
					f.Close()
					keymap <- string(b)
				}
			}
		}
	}()

	at := time.UnixMilli(1234)
	k, err := (&Wayland{Now: func() time.Time { return at }}).ConnectKeyboard(path)
	if err != nil {
		t.Fatal(err)
	}
	next := func() string {
		t.Helper()
		select {
		case s := <-got:
			return s
		case <-time.After(2 * time.Second):
			t.Fatal("no request")
		}
		return ""
	}
	want := func(lines ...string) {
		t.Helper()
		for _, w := range lines {
			if g := next(); !strings.HasPrefix(g, w) {
				t.Fatalf("got %q, want %q", g, w)
			}
		}
	}
	want("1.1 2", "1.0 3", "2.0 3 8 ", "2.0 8 32 ", "5.0 4 6", "6.0 1 "+itoa(uint32(len(usKeymap)+1)), "1.0 7")
	if text := <-keymap; text != usKeymap+"\x00" {
		t.Fatalf("%q", text)
	}
	if err := k.Press(17, 64); err != nil {
		t.Fatal(err)
	}
	want("6.2 64 0 0 0", "6.1 1234 17 1", "6.1 1234 17 0", "6.2 0 0 0 0")
	if err := k.Press(30, 0); err != nil {
		t.Fatal(err)
	}
	want("6.1 1234 30 1", "6.1 1234 30 0")

	// The compositor goes away.
	server.Close()
	for end := time.Now().Add(2 * time.Second); !k.Closed(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("still open")
		}
	}
	if err := k.Press(30, 0); err == nil {
		t.Fatal("a key into nothing")
	}
	<-gone
}
