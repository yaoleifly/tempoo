package bots

import (
	"context"
	"database/sql"
	"strings"
	"testing"
)

func TestLocalizedTemplateTranslatesKnownLanguages(t *testing.T) {
	var designer BotTemplate
	for _, tpl := range defaultTemplates {
		if tpl.ID == "designer" {
			designer = tpl
			break
		}
	}
	if designer.ID == "" {
		t.Fatal("no designer template")
	}

	zh := localizedTemplate(designer, "zh-CN")
	if zh.Name != "设计师" {
		t.Fatalf("zh name = %q, want 设计师", zh.Name)
	}
	if !strings.Contains(zh.Description, "视觉方向") {
		t.Fatalf("zh description not translated: %q", zh.Description)
	}
	if !strings.Contains(zh.Soul, "## 我是谁") || !strings.Contains(zh.Soul, "跟随用户使用的语言") {
		t.Fatalf("zh soul not translated:\n%s", zh.Soul)
	}
	if !strings.Contains(zh.Soul, "设计师") {
		t.Fatalf("zh soul should be titled with the localized name:\n%s", zh.Soul)
	}

	ja := localizedTemplate(designer, "ja")
	if ja.Name != "デザイナー" {
		t.Fatalf("ja name = %q, want デザイナー", ja.Name)
	}
	if !strings.Contains(ja.Soul, "## 私は誰か") {
		t.Fatalf("ja soul not translated:\n%s", ja.Soul)
	}

	ru := localizedTemplate(designer, "ru-RU")
	if ru.Name != "Дизайнер" {
		t.Fatalf("ru name = %q, want Дизайнер", ru.Name)
	}
	if !strings.Contains(ru.Soul, "## Кто я") {
		t.Fatalf("ru soul not translated:\n%s", ru.Soul)
	}

	// English, auto and system keep the authored copy.
	for _, lang := range []string{"", "auto", "system", "en", "en-US", "fr"} {
		if got := localizedTemplate(designer, lang); got.Name != designer.Name || got.Description != designer.Description || got.Soul != designer.Soul {
			t.Fatalf("language %q should keep the authored copy, got %q", lang, got.Name)
		}
	}
}

// TestCreateBotFromTemplateUsesUILanguage is the regression: on a Chinese UI,
// creating a bot from a template must not yield an English bot.
func TestCreateBotFromTemplateUsesUILanguage(t *testing.T) {
	ctx := context.Background()
	db, dir := openTestDB(t)

	// Settings live in app_settings; the Registry reads general.language from
	// there when no explicit reader is installed.
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS app_settings (
		id TEXT PRIMARY KEY,
		settings_data TEXT NOT NULL DEFAULT '{}'
	)`); err != nil {
		t.Fatalf("create app_settings: %v", err)
	}
	if _, err := db.Exec(`INSERT OR REPLACE INTO app_settings (id, settings_data) VALUES ('default', ?)`,
		`{"general":{"language":"zh-CN"}}`); err != nil {
		t.Fatalf("seed settings: %v", err)
	}

	reg := NewRegistry(func() *sql.DB { return db }, dir)
	if _, err := reg.EnsureDefaultBot(ctx, ""); err != nil {
		t.Fatalf("EnsureDefaultBot: %v", err)
	}

	bot, err := reg.CreateBotFromTemplate(ctx, "designer", CreateBotInput{})
	if err != nil {
		t.Fatalf("CreateBotFromTemplate: %v", err)
	}
	if bot.Name != "设计师" {
		t.Fatalf("bot name = %q, want 设计师 (created on a Chinese UI)", bot.Name)
	}
	if !strings.Contains(bot.Description, "视觉方向") {
		t.Fatalf("bot description not localized: %q", bot.Description)
	}
	if !strings.Contains(reg.ReadSoul(bot), "## 我是谁") {
		t.Fatalf("bot SOUL not localized:\n%s", reg.ReadSoul(bot))
	}
	// Slug stays stable across languages so the @handle does not shift.
	if bot.Slug != "designer" {
		t.Fatalf("slug = %q, want designer", bot.Slug)
	}
}

// TestCreateBotFromTemplateOverridesWinCheck: an explicit override still beats
// the localized copy.
func TestCreateBotFromTemplateOverridesWinCheck(t *testing.T) {
	ctx := context.Background()
	db, dir := openTestDB(t)
	reg := NewRegistry(func() *sql.DB { return db }, dir)
	reg.SetUILanguage(func(context.Context) string { return "zh" })
	if _, err := reg.EnsureDefaultBot(ctx, ""); err != nil {
		t.Fatalf("EnsureDefaultBot: %v", err)
	}

	bot, err := reg.CreateBotFromTemplate(ctx, "developer", CreateBotInput{Name: "我的助手", Description: "自定义描述"})
	if err != nil {
		t.Fatalf("CreateBotFromTemplate: %v", err)
	}
	if bot.Name != "我的助手" {
		t.Fatalf("override name lost: %q", bot.Name)
	}
	if bot.Description != "自定义描述" {
		t.Fatalf("override description lost: %q", bot.Description)
	}
	// SOUL still comes from the localized template (no override given).
	if !strings.Contains(reg.ReadSoul(bot), "## 我是谁") {
		t.Fatalf("localized SOUL missing:\n%s", reg.ReadSoul(bot))
	}
}

// TestCreateBotFromTemplateEnglishDefault: without a language setting the
// authored English copy is used, so non-Chinese users are unaffected.
func TestCreateBotFromTemplateEnglishDefault(t *testing.T) {
	ctx := context.Background()
	db, dir := openTestDB(t)
	reg := NewRegistry(func() *sql.DB { return db }, dir)
	if _, err := reg.EnsureDefaultBot(ctx, ""); err != nil {
		t.Fatalf("EnsureDefaultBot: %v", err)
	}

	bot, err := reg.CreateBotFromTemplate(ctx, "designer", CreateBotInput{})
	if err != nil {
		t.Fatalf("CreateBotFromTemplate: %v", err)
	}
	if bot.Name != "Designer" {
		t.Fatalf("bot name = %q, want Designer", bot.Name)
	}
	if !strings.Contains(reg.ReadSoul(bot), "## Who I Am") {
		t.Fatalf("English SOUL expected:\n%s", reg.ReadSoul(bot))
	}
}
