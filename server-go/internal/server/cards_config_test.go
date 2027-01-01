package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/cards"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/settings"
	"github.com/yetone/alma/server-go/internal/store"
)

func TestCardsConfigSettingsPersistenceAndRelayIsolation(t *testing.T) {
	t.Setenv("ALMA_SHARE_SERVER_URL", "")
	db, err := store.Open(filepath.Join(t.TempDir(), "alma.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, err = db.Exec(`CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`)
	if err != nil {
		t.Fatal(err)
	}
	initial := `{"theme":"dark","mobileRelay":{"registrationKey":"hdr.pay.sig"},"cards":{"extraKeep":true}}`
	if _, err := db.Exec(`INSERT INTO app_settings (id, settings_data, created_at, updated_at) VALUES ('default', ?, '2026-12-28T00:00:00.000Z', '2026-12-28T00:00:00.000Z')`, initial); err != nil {
		t.Fatal(err)
	}

	s := &Server{
		Settings: &settings.Service{DB: func() *sql.DB { return db }},
	}
	svc := &cards.Service{
		DataDir:     t.TempDir(),
		ShareConfig: s.cardsShareConfig,
		ReadConfig:  s.cardsReadConfig,
		SaveConfig:  s.cardsSaveConfig,
	}
	defer svc.Close()

	reg := router.New("")
	svc.Register(reg)

	// Default: uses official share server with mobileRelay JWT fallback, while hasToken reflects custom shareToken (false).
	u, tok := s.cardsShareConfig(context.Background())
	if u != "" || tok != "hdr.pay.sig" {
		t.Fatalf("default ShareConfig = (%q, %q), want (\"\", \"hdr.pay.sig\")", u, tok)
	}
	rGet, err := routetest.Do(t, reg, http.MethodGet, "/api/cards/config", "")
	if err != nil || rGet.Code != 200 {
		t.Fatalf("GET config: err=%v code=%d", err, rGet.Code)
	}
	if strings.Contains(rGet.Body.String(), "hdr.pay.sig") {
		t.Fatalf("GET config leaked relay token: %s", rGet.Body.String())
	}
	var cfg cards.ShareConfigStatus
	_ = json.Unmarshal(rGet.Body.Bytes(), &cfg)
	if cfg.ShareServerURL != "" || cfg.DefaultShareServerURL != cards.DefaultShareServerURL || cfg.HasToken {
		t.Fatalf("default GET config = %+v", cfg)
	}

	// Custom server WITHOUT custom shareToken must NOT leak Alma Account mobileRelay JWT!
	rPut, err := routetest.Do(t, reg, http.MethodPut, "/api/cards/config", `{"shareServerUrl":"https://selfhost.example"}`)
	if err != nil || rPut.Code != 200 {
		t.Fatalf("PUT custom url: err=%v code=%d body=%s", err, rPut.Code, rPut.Body.String())
	}
	u, tok = s.cardsShareConfig(context.Background())
	if u != "https://selfhost.example" || tok != "" {
		t.Fatalf("custom ShareConfig without token = (%q, %q), must not send relay JWT", u, tok)
	}

	// Set custom token -> persisted safely without clobbering sibling keys.
	rPut2, err := routetest.Do(t, reg, http.MethodPut, "/api/cards/config", `{"shareToken":"custom_key_999"}`)
	if err != nil || rPut2.Code != 200 || strings.Contains(rPut2.Body.String(), "custom_key_999") {
		t.Fatalf("PUT custom token: err=%v code=%d body=%s", err, rPut2.Code, rPut2.Body.String())
	}
	u, tok = s.cardsShareConfig(context.Background())
	if u != "https://selfhost.example" || tok != "custom_key_999" {
		t.Fatalf("custom ShareConfig with token = (%q, %q)", u, tok)
	}

	// Verify sibling keys in settings and settings.cards survived intact.
	stored, err := s.Settings.Stored(context.Background())
	if err != nil || stored == nil {
		t.Fatalf("Settings.Stored: %v", err)
	}
	if stored.Val("theme") != "dark" {
		t.Fatalf("sibling top-level key clobbered: %s", jsonx.MarshalString(stored))
	}
	co, _ := jsonx.AsObject(stored.Val("cards"))
	if co == nil || co.Val("extraKeep") != true || co.Val("shareServerUrl") != "https://selfhost.example" || co.Val("shareToken") != "custom_key_999" {
		t.Fatalf("cards section unexpected: %s", jsonx.MarshalString(co))
	}

	// Clear token and reset server URL -> falls back cleanly to official server + relay JWT.
	rClear, err := routetest.Do(t, reg, http.MethodPut, "/api/cards/config", `{"shareServerUrl":"","clearToken":true}`)
	if err != nil || rClear.Code != 200 {
		t.Fatalf("PUT clear: err=%v code=%d body=%s", err, rClear.Code, rClear.Body.String())
	}
	_ = json.Unmarshal(rClear.Body.Bytes(), &cfg)
	if cfg.ShareServerURL != "" || cfg.DefaultShareServerURL != cards.DefaultShareServerURL || cfg.HasToken {
		t.Fatalf("after clear config = %+v", cfg)
	}
	u, tok = s.cardsShareConfig(context.Background())
	if u != "" || tok != "hdr.pay.sig" {
		t.Fatalf("restored ShareConfig = (%q, %q)", u, tok)
	}
}
