package email

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

func TestIMAPIDBeforeSelect(t *testing.T) {
	for _, tc := range []struct{ name, caps, idReply string }{
		{"required", "IMAP4rev1 ID", "OK identified"},
		{"unsupported", "IMAP4rev1", ""},
		{"refused", "IMAP4rev1 ID", "NO disabled"},
		{"broken", "IMAP4rev1 ID", "BAD unknown command"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, server := net.Pipe()
			defer server.Close()
			server.SetDeadline(time.Now().Add(5 * time.Second))
			done := make(chan *mailError, 1)
			go func() {
				defer client.Close()
				ic, err := imapHandshake(client, imapConfig{Secure: true, User: mockUser, Pass: mockPass})
				if err == nil {
					defer ic.c.Close()
					_, err = ic.selectInbox()
				}
				done <- err
			}()

			// NetEase rejects SELECT unless the client has already identified itself.
			scan := bufio.NewScanner(server)
			expect := func(want, reply string) {
				t.Helper()
				if !scan.Scan() {
					t.Fatalf("waiting for %s: %v", want, scan.Err())
				}
				tag, cmd, _ := strings.Cut(scan.Text(), " ")
				if cmd != want {
					t.Fatalf("got %q, want %q", cmd, want)
				}
				fmt.Fprintf(server, "%s %s\r\n", tag, reply)
			}
			fmt.Fprint(server, "* OK ready\r\n")
			expect("CAPABILITY", "OK [CAPABILITY IMAP4rev1] ready")
			expect(fmt.Sprintf("LOGIN %q %q", mockUser, mockPass), "OK [CAPABILITY "+tc.caps+"] logged in")
			if tc.idReply != "" {
				expect(`ID ("name" "Alma")`, tc.idReply)
			}
			expect("SELECT INBOX", "OK selected")
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}
