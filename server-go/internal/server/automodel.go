package server

// G27 slice 5: resolveAutomatedTurnModel (electron/server.ts, Node
// 65da901a6) and pickAutomatedTurnModel (electron/automated-turn-model.ts)
// for a turn nobody picked a model for, read while Node is idle: the
// thread's model, chat.defaultModel, the recent threads' models, the first
// enabled model; "usable" is enabled (a database provider's enabled model)
// and inside the project's model boundary. A plugin may register a
// provider whose models Node would list too: that pick is Node's.

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"strings"

	"github.com/yetone/alma/server-go/internal/botlane"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/settings"
)

// autoModelInputs are pickAutomatedTurnModel's inputs, read.
type autoModelInputs struct {
	threadModel, defaultModel any // as read (nil: absent)
	recent                    func() ([]string, error)
	enabled                   []string
	resolveUnprefixed         func(id string) (string, error)
	allowed                   []string // the boundary's list (nil: any)
	// unlisted says a model outside enabled may still answer: nobody switched
	// it off and its provider is on, only the list lacks it (nil: never).
	unlisted func(model string) (bool, error)
}

// pickAutoModel is pickAutomatedTurnModel. model "" = null; why != "":
// a read failed.
func pickAutoModel(in autoModelInputs) (model, source, why string) {
	set := map[string]bool{}
	for _, m := range in.enabled {
		set[m] = true
	}
	isAllowed := func(m string) bool {
		if len(in.allowed) == 0 {
			return true
		}
		for _, a := range in.allowed {
			if a == m {
				return true
			}
		}
		return false
	}
	usable := func(m string) bool { return m != "" && set[m] && isAllowed(m) }
	textModel := func(m string) bool { return !settings.IsImageOnlyModelName(m[strings.Index(m, ":")+1:]) }
	normalize := func(raw any) (string, string) {
		s, ok := raw.(string)
		if !ok {
			return "", ""
		}
		t := jsonx.TrimJS(s)
		if t == "" {
			return "", ""
		}
		if strings.Contains(t, ":") {
			return t, ""
		}
		r, err := in.resolveUnprefixed(t)
		if err != nil {
			return "", "unprefixed model: " + err.Error()
		}
		return r, ""
	}
	// A chat keeps the model it was given until that one is known to be gone.
	unlisted := func(m string) (bool, string) {
		if m == "" || set[m] || in.unlisted == nil || !isAllowed(m) {
			return false, ""
		}
		ok, err := in.unlisted(m)
		if err != nil {
			return false, "unlisted model: " + err.Error()
		}
		return ok, ""
	}
	thread, why := normalize(in.threadModel)
	if why != "" {
		return "", "", why
	}
	if usable(thread) {
		return thread, "thread", ""
	}
	if ok, why := unlisted(thread); ok || why != "" {
		return thread, "thread-unlisted", why
	}
	def, why := normalize(in.defaultModel)
	if why != "" {
		return "", "", why
	}
	if usable(def) {
		return def, "default", ""
	}
	if ok, why := unlisted(def); ok || why != "" {
		return def, "default-unlisted", why
	}
	recent, err := in.recent()
	if err != nil {
		return "", "", "recent thread models: " + err.Error()
	}
	for _, raw := range recent {
		r, why := normalize(raw)
		if why != "" {
			return "", "", why
		}
		if usable(r) && textModel(r) {
			return r, "recent-thread", ""
		}
	}
	for _, m := range in.enabled {
		if usable(m) && textModel(m) {
			return m, "first-enabled", ""
		}
	}
	// thread ?? def ?? threadModel?.trim() ?? defaultModel?.trim()
	fallback := thread
	if fallback == "" {
		fallback = def
	}
	if fallback == "" {
		for _, v := range []any{in.threadModel, in.defaultModel} {
			if s, ok := v.(string); ok {
				fallback = jsonx.TrimJS(s)
				break
			}
		}
	}
	if fallback != "" && isAllowed(fallback) {
		return fallback, "unverified", ""
	}
	return "", "", ""
}

// automatedTurnModel is resolveAutomatedTurnModel(threadId, logTag,
// preferred) on Go's reads; why != "": Node picks (a value or a read this
// port leaves to it).
func (s *Server) automatedTurnModel(ctx context.Context, db *sql.DB, threadID, logTag, preferred string, threadModel any) (string, string) {
	model, _, why := s.automatedTurnPick(ctx, db, threadID, logTag, preferred, threadModel)
	return model, why
}

// automatedTurnPick is automatedTurnModel, and whether the model only stands
// in for the chat's own: the turn runs on it, the chat is not moved to it
// (setStandIn).
func (s *Server) automatedTurnPick(ctx context.Context, db *sql.DB, threadID, logTag, preferred string, threadModel any) (model string, standIn bool, why string) {
	if s.Settings == nil || s.Workspaces == nil {
		return "", false, "no settings or workspaces service"
	}
	in := autoModelInputs{threadModel: threadModel}
	if preferred != "" {
		in.threadModel = preferred
	}
	switch in.threadModel.(type) {
	case nil, string:
	default:
		return "", false, "thread model not a string"
	}
	// JSON.parse(settingsRow.settingsData)?.chat?.defaultModel; a failed
	// read is undefined.
	if st, err := s.Settings.Stored(ctx); err == nil && st != nil {
		if chat, ok := st.Val("chat").(*jsonx.Object); ok {
			in.defaultModel = chat.Val("defaultModel")
		}
	}
	switch in.defaultModel.(type) {
	case nil, string:
	default:
		return "", false, "chat.defaultModel not a string"
	}
	enabled, why := enabledModelStrings(ctx, db)
	if why != "" {
		return "", false, why
	}
	plugins, read := s.pluginModelList(ctx)
	in.enabled = append(enabled, plugins...)
	in.unlisted = func(m string) (bool, error) {
		if strings.HasPrefix(m, "plugin:") {
			return !read, nil // the list was read: the model is not on offer
		}
		return modelMayAnswer(ctx, db, m)
	}
	in.resolveUnprefixed = func(id string) (string, error) { return resolveUnprefixedModel(ctx, db, id) }
	in.recent = func() ([]string, error) { return recentThreadModels(ctx, db, threadID, 5) }
	if _, allowed, err := s.Workspaces.ModelsBoundary(ctx, threadID); err != nil {
		return "", false, "model boundary: " + err.Error()
	} else {
		in.allowed = allowed
	}
	model, source, why := pickAutoModel(in)
	switch {
	case why != "":
		return "", false, why
	case model == "" || source == "thread":
		return model, false, ""
	case source == "thread-unlisted":
		log.Printf("[%s] thread %s: %s is in no model list right now; kept", logTag, threadID, model)
		return model, false, ""
	}
	log.Printf("[%s] thread %s has no usable model; using %s (%s)", logTag, threadID, model, source)
	own, _ := threadModel.(string)
	own = jsonx.TrimJS(own)
	return model, own != "" && own != model, ""
}

// chatTurnModel is the model a turn that goes on with the chat runs on (a
// late steer's, a goal's next one): the last turn may have run on a stand-in,
// and the chat's own still cannot answer. "": the caller keeps what it read.
func (s *Server) chatTurnModel(ctx context.Context, threadID string) (model string, standIn bool) {
	db := s.DB()
	if db == nil {
		return "", false
	}
	row, ok := readThreadSendRow(ctx, db, threadID)
	if !ok || row == nil {
		return "", false
	}
	model, standIn, why := s.automatedTurnPick(ctx, db, threadID, "FollowUp", "", row.model)
	if why != "" {
		return "", false
	}
	return model, standIn
}

// setStandIn marks a generate_response's data: its model answers this turn
// only, the chat keeps the one it was given (Node: standInModel).
func setStandIn(data *jsonx.Object, standIn bool) {
	if standIn {
		data.Set("standInModel", true)
	}
}

// modelMayAnswer says whether a database provider's model that is not among
// the enabled ones may still answer. A provider that is gone or off cannot,
// and a model it offers that is not enabled was switched off by its person.
// One it does not even offer is a list that came back short (a gateway that
// was starting, a sign-in that lapsed for a moment): nobody chose that.
func modelMayAnswer(ctx context.Context, db *sql.DB, model string) (bool, error) {
	pid, mid, ok := strings.Cut(model, ":")
	if !ok || pid == "" || mid == "" {
		return false, nil
	}
	var on sql.NullInt64
	var offered sql.NullString
	err := db.QueryRowContext(ctx, `SELECT "enabled", "available_models" FROM "providers" WHERE "id" = ?`, pid).Scan(&on, &offered)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if on.Int64 == 0 {
		return false, nil
	}
	v, err := jsonx.Parse([]byte(offered.String))
	if err != nil {
		return true, nil // no list at all
	}
	list, _ := v.([]any)
	for _, m := range list {
		if modelEntryID(m) == mid {
			return false, nil
		}
	}
	return true, nil
}

// modelEntryID is a model list entry's id: the string itself or {id}.
func modelEntryID(m any) string {
	if o, ok := m.(*jsonx.Object); ok {
		m = o.Val("id")
	}
	id, _ := m.(string)
	return id
}

// enabledModelStrings is listEnabledModelStrings' database half: each
// enabled provider (newest first), its enabled models as provider:model.
func enabledModelStrings(ctx context.Context, db *sql.DB) ([]string, string) {
	rows, err := db.QueryContext(ctx, `SELECT "id", "enabled", "models" FROM "providers" ORDER BY "created_at" DESC`)
	if err != nil {
		return nil, "providers: " + err.Error()
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		var enabled sql.NullInt64
		var models sql.NullString
		if err := rows.Scan(&id, &enabled, &models); err != nil {
			return nil, "providers: " + err.Error()
		}
		if !enabled.Valid || enabled.Int64 == 0 {
			continue
		}
		if !models.Valid {
			continue // (provider.models || [])
		}
		v, err := jsonx.Parse([]byte(models.String))
		if err != nil {
			return nil, "provider models not JSON"
		}
		list, _ := v.([]any)
		if v != nil && list == nil {
			return nil, "provider models not an array"
		}
		for _, m := range list {
			if mid := modelEntryID(m); mid != "" {
				out = append(out, id+":"+mid)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, "providers: " + err.Error()
	}
	return out, ""
}

// pluginModelList is listEnabledModelStrings' plugin half: each signed-in
// (or no-auth) plugin provider's enabled models as provider:model, from the
// same list GET /api/models shows. Node only warns when it cannot list them,
// so a failed read is none, not a refusal; read says which it was.
func (s *Server) pluginModelList(ctx context.Context) (models []string, read bool) {
	if s.Bridge == nil {
		return nil, false
	}
	list, err := s.Bridge.PluginModels(ctx)
	if err != nil {
		log.Printf("[Models] listing plugin provider models failed: %v", err)
		return nil, false
	}
	var out []string
	for _, e := range list {
		o, ok := e.(*jsonx.Object)
		if !ok {
			continue
		}
		pid, _ := o.Val("providerId").(string)
		mid, _ := o.Val("id").(string)
		if pid != "" && mid != "" {
			out = append(out, pid+":"+mid)
		}
	}
	return out, true
}

// resolveUnprefixedModel is Node's resolveUnprefixedModel ("" = null).
func resolveUnprefixedModel(ctx context.Context, db *sql.DB, modelID string) (string, error) {
	var id string
	err := db.QueryRowContext(ctx, `SELECT id FROM providers
		WHERE enabled = 1 AND api_key != '' AND api_key != 'dummy'
		AND (models LIKE ? OR available_models LIKE ?)
		LIMIT 1`, "%"+modelID+"%", "%"+modelID+"%").Scan(&id)
	switch {
	case err == sql.ErrNoRows:
		return "", nil
	case err != nil:
		return "", err
	}
	return id + ":" + modelID, nil
}

// recentThreadModels is getRecentThreadModels(exclude, limit).
func recentThreadModels(ctx context.Context, db *sql.DB, exclude string, limit int) ([]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT model, MAX(updated_at) AS last_used FROM chat_threads
		WHERE model IS NOT NULL AND model != '' AND id != ? AND prompt_app_id IS NULL
		  AND COALESCE(CASE WHEN json_valid(metadata) THEN json_extract(metadata, '$.teamChannel') END, 0) != 1
		  AND `+botlane.NotLane("")+`
		GROUP BY model ORDER BY last_used DESC LIMIT ?`, exclude, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var m string
		var last any
		if err := rows.Scan(&m, &last); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
