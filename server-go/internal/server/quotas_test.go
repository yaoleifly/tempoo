package server

import "testing"

// Quota left hidden in Settings is read by nobody; anything else hidden, or
// nothing at all, leaves it on.
func TestQuotasHidden(t *testing.T) {
	db, dir := openBotsServerTestDB(t)
	s := &Server{cfg: Config{DataDir: dir}}
	if s.quotasHidden() {
		t.Error("hidden before the database is there")
	}
	s.db = db
	for _, c := range []struct {
		settings string
		want     bool
	}{
		{`{}`, false},
		{`{"general":{}}`, false},
		{`{"general":{"hiddenFeatures":["trash"]}}`, false},
		{`{"general":{"hiddenFeatures":["trash","quota"]}}`, true},
		{`{"general":{"hiddenFeatures":"quota"}}`, false},
	} {
		if _, err := db.Exec(`INSERT OR REPLACE INTO app_settings (id, settings_data, created_at, updated_at) VALUES ('default', ?, '2026-12-30T00:00:00.000Z', '2026-12-30T00:00:00.000Z')`, c.settings); err != nil {
			t.Fatal(err)
		}
		if got := s.quotasHidden(); got != c.want {
			t.Errorf("%s: hidden %v, want %v", c.settings, got, c.want)
		}
	}
}
