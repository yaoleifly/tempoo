package server

import (
	"context"
	"database/sql"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/providers"
)

// almaHarness is the agent loop every provider but an ACP one runs in: this
// server's own. It is the name Legion gives it too.
const almaHarness = "Alma"

// stampBotRan puts what a bot's reply ran on into its botAuthor: the model's
// key and name, and the harness, the program that drives the model and has
// the tools. A room showed only who spoke, so which bot was Claude Code and
// which was Alma itself could not be told (X: @ycyc0421). It is kept with
// the reply, not looked up later: the bot may be moved to another model, or
// the provider renamed or deleted.
func stampBotRan(ctx context.Context, db *sql.DB, author *jsonx.Object, model string) {
	if db == nil || model == "" {
		return
	}
	model = qualifyBotModel(ctx, db, model)
	harness, name := botRan(ctx, db, model)
	author.Set("model", model)
	author.Set("modelName", name)
	author.Set("harness", harness)
}

// botRan names the harness and the model behind a "provider:model" key. An
// ACP provider is an agent of its own, by its name ("Claude Code (ACP)" is
// Claude Code). A provider not in the table (a plugin's, one deleted since)
// is Alma's loop with the model's id.
func botRan(ctx context.Context, db *sql.DB, key string) (harness, model string) {
	pid, id, ok := strings.Cut(key, ":")
	if !ok {
		return almaHarness, key
	}
	harness, model = almaHarness, providers.ModelDisplayName(nil, id)
	var name, typ, offered sql.NullString
	if db.QueryRowContext(ctx, `SELECT "name", "type", "available_models" FROM "providers" WHERE "id" = ?`, pid).Scan(&name, &typ, &offered) != nil {
		return harness, model
	}
	if typ.String == "acp" {
		harness = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(name.String), "(ACP)"))
		if harness == "" {
			harness = pid
		}
	}
	v, err := jsonx.Parse([]byte(offered.String))
	list, _ := v.([]any)
	if err != nil {
		return harness, model
	}
	for _, m := range list {
		if o, ok := jsonx.AsObject(m); ok && o != nil && o.Val("id") == id {
			return harness, providers.ModelDisplayName(o.Val("name"), id)
		}
	}
	return harness, model
}
