package server

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/providers"
)

// prewarmMonkGateway opens and keeps warm an HTTP/2 + TLS 1.3 connection to
// any enabled monk.party provider configured in SQLite so the first chat turn
// skips the ~50ms DNS + TCP + TLS handshake. Opt out with TEMPOO_NO_PREWARM=1.
func (s *Server) prewarmMonkGateway() {
	if os.Getenv("TEMPOO_NO_PREWARM") == "1" || s == nil {
		return
	}
	go func() {
		db := s.DB()
		if db == nil {
			return
		}
		rows, err := db.Query(`SELECT base_url FROM providers WHERE enabled = 1 AND base_url LIKE '%monk.party%' LIMIT 2`)
		if err != nil {
			return
		}
		var origins []string
		seen := map[string]bool{}
		for rows.Next() {
			var raw string
			if rows.Scan(&raw) != nil {
				continue
			}
			u, err := url.Parse(strings.TrimSpace(raw))
			if err != nil || u.Scheme == "" || u.Host == "" {
				continue
			}
			host := strings.ToLower(u.Hostname())
			if host != "monk.party" && !strings.HasSuffix(host, ".monk.party") {
				continue
			}
			origin := u.Scheme + "://" + u.Host
			if !seen[origin] {
				seen[origin] = true
				origins = append(origins, origin)
			}
		}
		rows.Close()
		if len(origins) == 0 {
			return
		}
		client := providers.GlobalClient(s.DB)
		for _, origin := range origins {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			req, err := http.NewRequestWithContext(ctx, http.MethodHead, origin+"/v1/models", nil)
			if err == nil {
				req.Header.Set("X-Monk-Agent", "tempoo")
				if resp, rerr := client.Do(req); rerr == nil {
					_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
					_ = resp.Body.Close()
				}
			}
			cancel()
		}
	}()
}
