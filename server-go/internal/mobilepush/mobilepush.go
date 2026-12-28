// Package mobilepush is the Go port of the phone push registration routes
// (electron/server.ts over electron/mobile-push.ts):
// GET/POST /api/mobile/push-devices and DELETE /api/mobile/push-devices/:token.
//
// The Go server writes mobile_push_devices rows as MobilePushService does.
// Node writes them too (dead-token cleanup, revokePairedPhone, and requests
// Go deferred), so a register here runs in one IMMEDIATE transaction, and
// Node's register and revokePairedPhone run in one too
// (mobilePushTransaction): neither can see the other's half-done write.
//
// The revoked list (mobile_revoked_devices) stays Node's: revokePairedPhone
// is its only writer and drops Node's cache afterwards. Go reads the table
// inside the register transaction, so it is never staler than that cache.
//
// Push readiness (Node answers 503 / an empty list until its init created
// the service) and pushCapable (a live relay tunnel) come from Node's
// POST /__alma_go/mobile-push.
//
// Defers (before any write), where Node's answer is not reproduced:
//   - no bridge, a bridge error, or a push service that is not ready yet;
//   - a body that is not a plain utf-8 JSON object, or one with a
//     lone-surrogate escape;
//   - a deviceName/appVersion whose clamp would cut a surrogate pair;
//   - stored rows that are not text (better-sqlite3 would hand Node a
//     number), or a stored token that is not ASCII (slice(0, 8) counts
//     UTF-16 units);
//   - a DELETE token that is not ASCII (JS toLowerCase).
package mobilepush

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strings"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/dbrow"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the kill-switch name.
const Group = "mobile"

// Status is what Node's bridge answers.
type Status struct {
	Ready       bool
	PushCapable bool

	// Blocked says why PushCapable is false when it isn't Remote Access
	// being off: "relay", the relay has no push keys.
	Blocked string
}

func (st Status) set(res *jsonx.Object) {
	res.Set("pushCapable", st.PushCapable)
	if st.Blocked != "" {
		res.Set("pushBlocked", st.Blocked)
	}
}

// Service serves the routes.
type Service struct {
	DB func() *sql.DB
	// Status is POST /__alma_go/mobile-push.
	Status func(ctx context.Context) (Status, error)
	// Now is the clock (tests); nil is dbrow.Now.
	Now func() string
}

// Register adds the group's routes.
func (s *Service) Register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/mobile/push-devices", Group, false, s.list)
	r.Handle(http.MethodPost, "/api/mobile/push-devices", Group, true, s.register)
	r.Handle(http.MethodDelete, "/api/mobile/push-devices/:token", Group, false, s.unregister)
}

var errDefer = httpx.ErrDefer

// ready is the bridge call plus the DB; any failure defers.
func (s *Service) ready(ctx context.Context) (*sql.DB, Status, error) {
	if s == nil || s.DB == nil || s.Status == nil {
		return nil, Status{}, errDefer
	}
	db := s.DB()
	if db == nil {
		return nil, Status{}, errDefer
	}
	st, err := s.Status(ctx)
	if err != nil || !st.Ready {
		return nil, Status{}, errDefer
	}
	return db, st, nil
}

func (s *Service) now() string {
	if s.Now != nil {
		return s.Now()
	}
	return dbrow.Now()
}

var (
	apnsRe     = lazyre.New(`^[0-9a-f]{64,200}$`)
	fcmChars   = lazyre.New(`^[A-Za-z0-9_:-]*$`)
	deviceIDRe = lazyre.New(`^[A-Za-z0-9-]{8,64}$`)
	// loneSurrogate finds a \uD800-\uDFFF escape: JSON.parse keeps a lone
	// surrogate that Go strings cannot hold.
	loneSurrogate = lazyre.New(`(?i)\\u[d][89a-f][0-9a-f]{2}`)
)

// fcmToken is isValidFcmToken: /^[A-Za-z0-9_:-]{100,4096}$/ (Go's regexp
// caps repeat counts at 1000).
func fcmToken(t string) bool {
	return len(t) >= 100 && len(t) <= 4096 && fcmChars.MatchString(t)
}

// device is one mobile_push_devices row as listMobilePushDevices maps it.
type device struct {
	token, platform, environment string
	deviceID, deviceName         *string
	appVersion                   *string
	createdAt, updatedAt         string
	// notify is what the phone asked to be told (prefs.go); nil: everything, at once.
	notify *Prefs
}

func text(v any) (*string, bool) {
	switch x := v.(type) {
	case nil:
		return nil, true
	case string:
		return &x, true
	}
	return nil, false
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// devices is listMobilePushDevices.
func devices(ctx context.Context, q querier) ([]device, error) {
	rows, err := q.QueryContext(ctx, `SELECT token, platform, environment, device_id, device_name, app_version, created_at, updated_at, notify_prefs FROM mobile_push_devices ORDER BY created_at`)
	if err != nil && strings.Contains(err.Error(), "notify_prefs") {
		// A database the migration hasn't reached yet (schema.go adds it).
		rows, err = q.QueryContext(ctx, `SELECT token, platform, environment, device_id, device_name, app_version, created_at, updated_at, NULL FROM mobile_push_devices ORDER BY created_at`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []device
	for rows.Next() {
		var c [9]any
		if err := rows.Scan(&c[0], &c[1], &c[2], &c[3], &c[4], &c[5], &c[6], &c[7], &c[8]); err != nil {
			return nil, err
		}
		var p [9]*string
		for i, v := range c {
			s, ok := text(v)
			if !ok {
				return nil, errDefer
			}
			p[i] = s
		}
		// NOT NULL columns; a null would map differently in Node.
		if p[0] == nil || p[6] == nil || p[7] == nil {
			return nil, errDefer
		}
		env := "production"
		if p[2] != nil && *p[2] == "development" {
			env = "development"
		}
		out = append(out, device{token: *p[0], platform: storedPlatform(p[1], *p[0]), environment: env, deviceID: p[3], deviceName: p[4], appVersion: p[5], createdAt: *p[6], updatedAt: *p[7], notify: readPrefs(p[8])})
	}
	return out, rows.Err()
}

// storedPlatform is storedPushPlatform: the row's platform column, except
// that a row marked 'ios' whose token can only be an FCM token is Android.
func storedPlatform(platform *string, token string) string {
	if platform != nil && *platform == "android" {
		return "android"
	}
	if !apnsRe.MatchString(token) && fcmToken(token) {
		return "android"
	}
	return "ios"
}

func strOrNull(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func (s *Service) list(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, st, err := s.ready(r.Context())
	if err != nil {
		return err
	}
	all, err := devices(r.Context(), db)
	if err != nil {
		return errDefer
	}
	out := make([]any, 0, len(all))
	for _, d := range all {
		if !isASCII(d.token) {
			return errDefer
		}
		tok := d.token
		if len(tok) > 8 {
			tok = tok[:8]
		}
		o := jsonx.NewObject()
		o.Set("token", tok)
		o.Set("platform", d.platform)
		o.Set("environment", d.environment)
		o.Set("deviceId", strOrNull(d.deviceID))
		o.Set("deviceName", strOrNull(d.deviceName))
		o.Set("appVersion", strOrNull(d.appVersion))
		o.Set("createdAt", d.createdAt)
		o.Set("updatedAt", d.updatedAt)
		out = append(out, o)
	}
	res := jsonx.NewObject()
	res.Set("devices", out)
	st.set(res)
	httpx.JSON(w, r, http.StatusOK, res)
	return nil
}

// clamp is mobile-push.ts clamp(): whitespace runs collapse to one space,
// trimmed, cut to max UTF-16 units with an ellipsis. ok is false when the
// cut would split a surrogate pair.
func clamp(text string, max int) (string, bool) {
	var b strings.Builder
	space := false
	for _, r := range text {
		if jsonx.IsJSSpace(r) {
			if !space {
				b.WriteByte(' ')
			}
			space = true
			continue
		}
		space = false
		b.WriteRune(r)
	}
	t := jsonx.TrimJS(b.String())
	u := utf16.Encode([]rune(t))
	if len(u) <= max {
		return t, true
	}
	cut := u[:max-1]
	if utf16.IsSurrogate(rune(cut[len(cut)-1])) && cut[len(cut)-1] < 0xdc00 {
		return "", false
	}
	return strings.TrimRightFunc(string(utf16.Decode(cut)), jsonx.IsJSSpace) + "…", true
}

// optText is `typeof v === 'string' ? clamp(v, max) || null : fallback`.
func optText(b *jsonx.Object, key string, max int, fallback *string) (*string, bool) {
	v, ok := b.Val(key).(string)
	if !ok {
		return fallback, true
	}
	c, ok := clamp(v, max)
	if !ok {
		return nil, false
	}
	if c == "" {
		return nil, true
	}
	return &c, true
}

// lessJS is a < b under Array.prototype.sort's default (UTF-16 order).
func lessJS(a, b string) bool {
	if isASCII(a) && isASCII(b) {
		return a < b
	}
	ua, ub := utf16.Encode([]rune(a)), utf16.Encode([]rune(b))
	for i := 0; i < len(ua) && i < len(ub); i++ {
		if ua[i] != ub[i] {
			return ua[i] < ub[i]
		}
	}
	return len(ua) < len(ub)
}

func eq(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

var errRevoked = errors.New("device_revoked")

func (s *Service) register(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	db, st, err := s.ready(r.Context())
	if err != nil {
		return err
	}
	in, ok := httpx.JSONBody(r, body, over)
	if !ok || loneSurrogate.Match(body) {
		return errDefer
	}
	// registerDevice's checks, in order; each throws a 400.
	pv, hasPlatform := in.Get("platform")
	if hasPlatform && pv != "ios" && pv != "android" {
		httpx.Error(w, r, http.StatusBadRequest, "Unsupported platform")
		return nil
	}
	platform := "ios"
	if pv == "android" {
		platform = "android"
	}
	token, _ := in.Val("token").(string)
	if (platform == "ios" && !apnsRe.MatchString(token)) || (platform == "android" && !fcmToken(token)) {
		httpx.Error(w, r, http.StatusBadRequest, "Invalid device token")
		return nil
	}
	// req.body?.deviceId ?? req.headers['x-alma-device']
	var rawID any
	if v, ok := in.Get("deviceId"); ok && v != nil {
		rawID = v
	} else if hv := r.Header.Values("X-Alma-Device"); len(hv) > 0 {
		rawID = strings.Join(hv, ", ")
	}
	var deviceID *string
	if id, ok := rawID.(string); ok && deviceIDRe.MatchString(id) {
		deviceID = &id
	}
	env := "production"
	if in.Val("environment") == "development" {
		env = "development"
	}
	now := s.now()

	var dev device
	err = func() error {
		tx, err := db.BeginTx(r.Context(), nil) // _txlock=immediate
		if err != nil {
			return errDefer
		}
		defer tx.Rollback() //nolint:errcheck
		keys := []any{"token:" + token}
		if deviceID != nil {
			keys = append(keys, "device:"+*deviceID)
		}
		var one int
		q := `SELECT 1 FROM mobile_revoked_devices WHERE key = ?`
		if len(keys) == 2 {
			q += ` OR key = ?`
		}
		switch err := tx.QueryRowContext(r.Context(), q, keys...).Scan(&one); {
		case err == nil:
			return errRevoked
		case !errors.Is(err, sql.ErrNoRows):
			return errDefer
		}
		all, err := devices(r.Context(), tx)
		if err != nil {
			return errDefer
		}
		var existing *device
		for i := range all {
			if all[i].token == token {
				existing = &all[i]
				break
			}
		}
		var fbName, fbVersion, fbID *string
		if existing != nil {
			fbName, fbVersion, fbID = existing.deviceName, existing.appVersion, existing.deviceID
		}
		name, ok := optText(in, "deviceName", 80, fbName)
		if !ok {
			return errDefer
		}
		version, ok := optText(in, "appVersion", 40, fbVersion)
		if !ok {
			return errDefer
		}
		var superseded []device
		if deviceID != nil {
			for _, d := range all {
				if d.token != token && (eq(d.deviceID, deviceID) ||
					(d.deviceID == nil && (existing == nil || existing.deviceID == nil) && name != nil && eq(d.deviceName, name))) {
					superseded = append(superseded, d)
				}
			}
		}
		createdAt := now
		first := true
		for _, d := range append(func() []device {
			if existing != nil {
				return []device{*existing}
			}
			return nil
		}(), superseded...) {
			if first || lessJS(d.createdAt, createdAt) {
				createdAt, first = d.createdAt, false
			}
		}
		if deviceID == nil {
			deviceID = fbID
		}
		// A build that sends no prefs keeps what an earlier one chose.
		prefs := ParsePrefs(in.Val("notify"))
		if prefs == nil && existing != nil {
			prefs = existing.notify
		}
		for _, d := range superseded {
			if prefs == nil && d.notify != nil {
				prefs = d.notify
			}
		}
		dev = device{token: token, platform: platform, environment: env, deviceID: deviceID, deviceName: name, appVersion: version, createdAt: createdAt, updatedAt: now, notify: prefs}
		for _, d := range superseded {
			if _, err := tx.ExecContext(r.Context(), `DELETE FROM mobile_push_devices WHERE token = ?`, d.token); err != nil {
				return errDefer
			}
		}
		if _, err := tx.ExecContext(r.Context(), `INSERT INTO mobile_push_devices (token, platform, environment, device_id, device_name, app_version, created_at, updated_at, notify_prefs)
                 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
                 ON CONFLICT(token) DO UPDATE SET platform = excluded.platform, environment = excluded.environment,
                   device_id = excluded.device_id, device_name = excluded.device_name, app_version = excluded.app_version,
                   created_at = excluded.created_at, updated_at = excluded.updated_at, notify_prefs = excluded.notify_prefs`,
			dev.token, dev.platform, dev.environment, strOrNull(dev.deviceID), strOrNull(dev.deviceName), strOrNull(dev.appVersion), dev.createdAt, dev.updatedAt, writePrefs(dev.notify)); err != nil {
			return errDefer
		}
		if err := tx.Commit(); err != nil {
			return errDefer
		}
		return nil
	}()
	if errors.Is(err, errRevoked) {
		httpx.Error(w, r, http.StatusForbidden, "device_revoked")
		return nil
	}
	if err != nil {
		return err
	}
	appVersion := "null"
	if dev.appVersion != nil {
		appVersion = "'" + *dev.appVersion + "'"
	}
	log.Printf("[MobilePush] Device registered { environment: '%s', appVersion: %s }", dev.environment, appVersion)
	// pushCapable is read after the write, as in Node; a bridge error keeps
	// the value read before it.
	if after, err := s.Status(r.Context()); err == nil {
		st = after
	}
	res := jsonx.NewObject()
	res.Set("ok", true)
	res.Set("environment", dev.environment)
	st.set(res)
	httpx.JSON(w, r, http.StatusOK, res)
	return nil
}

// normaliseToken is mobile-push.ts normaliseToken for an ASCII string.
func normaliseToken(t string) string {
	if l := strings.ToLower(t); apnsRe.MatchString(l) {
		return l
	}
	if fcmToken(t) {
		return t
	}
	return ""
}

func (s *Service) unregister(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, _, err := s.ready(r.Context())
	if err != nil {
		return err
	}
	raw := router.Param(r, "token")
	if !isASCII(raw) {
		return errDefer
	}
	removed := false
	if t := normaliseToken(raw); t != "" {
		res, err := db.ExecContext(r.Context(), `DELETE FROM mobile_push_devices WHERE token = ?`, t)
		if err != nil {
			return errDefer
		}
		n, err := res.RowsAffected()
		if err != nil {
			return errDefer
		}
		removed = n > 0
	}
	res := jsonx.NewObject()
	res.Set("ok", true)
	res.Set("removed", removed)
	httpx.JSON(w, r, http.StatusOK, res)
	return nil
}
