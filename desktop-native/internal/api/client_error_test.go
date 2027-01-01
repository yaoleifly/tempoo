package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestParseAPIErrorFormats(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "plain string error",
			body: `{"error":"Access denied"}`,
			want: "Access denied",
		},
		{
			name: "structured object error from remote proxy",
			body: `{"error":{"code":"host_unreachable","message":"The computer isn't connected to relay.alma.now."}}`,
			want: "The computer isn't connected to relay.alma.now.",
		},
		{
			name: "non-json text fallback",
			body: "  bad gateway  \n",
			want: "bad gateway",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			c := NewClient(srv.URL)
			_, err := c.HostUpdate(context.Background())
			var ae *Error
			if !errors.As(err, &ae) {
				t.Fatalf("expected *api.Error, got %v", err)
			}
			if ae.Status != http.StatusBadGateway || ae.Message != tc.want {
				t.Fatalf("got status=%d message=%q, want %d %q", ae.Status, ae.Message, http.StatusBadGateway, tc.want)
			}
		})
	}
}
