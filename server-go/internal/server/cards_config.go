package server

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/yetone/alma/server-go/internal/cards"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

func (s *Server) cardsShareConfig(ctx context.Context) (string, string) {
	if s.Settings == nil {
		return "", ""
	}
	st, err := s.Settings.Stored(ctx)
	if err != nil || st == nil {
		return "", ""
	}
	var serverURL, token string
	if co, ok := jsonx.AsObject(st.Val("cards")); ok {
		serverURL, _ = co.Val("shareServerUrl").(string)
		token, _ = co.Val("shareToken").(string)
	}
	cleanURL := strings.TrimRight(strings.TrimSpace(serverURL), "/")
	effectiveURL := strings.TrimRight(strings.TrimSpace(os.Getenv("ALMA_SHARE_SERVER_URL")), "/")
	if effectiveURL == "" {
		effectiveURL = cleanURL
	}
	// Fall back to Alma Account JWT stored under mobileRelay ONLY when
	// targeting the official share service (never send it to a custom server).
	if strings.TrimSpace(token) == "" && (effectiveURL == "" || effectiveURL == cards.DefaultShareServerURL) {
		if mr, ok := jsonx.AsObject(st.Val("mobileRelay")); ok {
			if rk, ok := mr.Val("registrationKey").(string); ok && strings.Count(strings.TrimSpace(rk), ".") == 2 {
				token = strings.TrimSpace(rk)
			} else if rks, ok := jsonx.AsObject(mr.Val("registrationKeys")); ok {
				if official, ok := rks.Val("https://relay.alma.now").(string); ok && strings.Count(strings.TrimSpace(official), ".") == 2 {
					token = strings.TrimSpace(official)
				}
			}
		}
	}
	return cleanURL, token
}

func (s *Server) cardsReadConfig(ctx context.Context) (string, bool, error) {
	if s.Settings == nil {
		return "", false, nil
	}
	st, err := s.Settings.Stored(ctx)
	if err != nil {
		return "", false, err
	}
	if st == nil {
		return "", false, nil
	}
	var serverURL, token string
	if co, ok := jsonx.AsObject(st.Val("cards")); ok {
		serverURL, _ = co.Val("shareServerUrl").(string)
		token, _ = co.Val("shareToken").(string)
	}
	return strings.TrimRight(strings.TrimSpace(serverURL), "/"), strings.TrimSpace(token) != "", nil
}

func (s *Server) cardsSaveConfig(ctx context.Context, upd cards.ShareConfigUpdate) (string, bool, error) {
	if s.Settings == nil {
		return "", false, errors.New("settings service unavailable")
	}
	var outURL string
	var hasTok bool
	saved, err := s.Settings.Mutate(ctx, func(cur *jsonx.Object) error {
		var co *jsonx.Object
		if existing, ok := jsonx.AsObject(cur.Val("cards")); ok {
			co = existing.Clone()
		} else {
			co = jsonx.NewObject()
		}
		if upd.ShareServerURL != nil {
			if *upd.ShareServerURL == "" {
				co.Delete("shareServerUrl")
			} else {
				co.Set("shareServerUrl", *upd.ShareServerURL)
			}
		}
		if upd.ClearToken {
			co.Delete("shareToken")
		} else if upd.ShareToken != nil && *upd.ShareToken != "" {
			co.Set("shareToken", *upd.ShareToken)
		}
		cur.Set("cards", co)
		outURL, _ = co.Val("shareServerUrl").(string)
		tok, _ := co.Val("shareToken").(string)
		hasTok = strings.TrimSpace(tok) != ""
		return nil
	})
	if err != nil {
		return "", false, err
	}
	if saved != nil {
		s.Settings.Broadcast("settings_updated", saved)
	}
	return strings.TrimRight(strings.TrimSpace(outURL), "/"), hasTok, nil
}
