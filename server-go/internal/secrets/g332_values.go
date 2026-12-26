package secrets

// G332: the secrets table's values, sealed and opened in Go.
//
// electron/headless/safe-storage.ts seals a value with the key the native
// app keeps in the OS credential store and passes in ALMA_SAFE_STORAGE_KEY
// (a base64 32-byte key): "enc:" + base64("\0an1" | 12-byte nonce |
// AES-256-GCM ciphertext | 16-byte tag). Without the key a value is stored
// as "plain:" + base64(UTF-8). Go reads and writes both, so:
//
//   - a POST /api/secrets with a value (secretsService.set) is written here,
//     not deferred to Node;
//   - a Node-less turn's Bash gets the stored secrets as env vars and its
//     output is masked (shellManager's getEnvSecrets and redactChunk, in
//     turns/native_bash.go), where
//     before any stored secret handed every Bash call to Node;
//   - with the key, the boot seals "plain:" values here (SealPlain), not by
//     starting Node.
//
// What Go leaves to Node: a value Electron Alma's safeStorage sealed
// ("v10"/"v11", opened with keys only Node is given), and bytes that are not
// UTF-8. Kill switch ALMA_NODE_SECRET_VALUES=1.

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/store"
)

// ValuesInGo: G332 is on.
func ValuesInGo() bool { return os.Getenv("ALMA_NODE_SECRET_VALUES") != "1" }

const (
	plainPrefix = "plain:"
	encPrefix   = "enc:"
	sealNonce   = 12
	sealTag     = 16
)

// sealMagic is safe-storage.ts MAGIC, "\0an1".
var sealMagic = []byte{0x00, 0x61, 0x6e, 0x31}

// secretNameRe is SECRET_NAME_RE.
var secretNameRe = lazyre.New(`^[A-Z][A-Z0-9_]{0,63}$`)

// nameError is secretsService.validateName.
func nameError(name string) string {
	if !secretNameRe.MatchString(name) {
		return "Secret names must be env-var style: A-Z, digits and _ , starting with a letter (e.g. GH_TOKEN)."
	}
	if strings.HasPrefix(name, "ALMA_") {
		return "The ALMA_ prefix is reserved for Alma itself."
	}
	return ""
}

// nodeBase64 is Buffer.from(v, 'base64'): both alphabets, other characters
// skipped, the first '=' ends it, a lone trailing character dropped.
func nodeBase64(v string) []byte {
	b := make([]byte, 0, len(v))
	for i := 0; i < len(v); i++ {
		c := v[i]
		switch {
		case c == '=':
			i = len(v)
			continue
		case c == '-':
			c = '+'
		case c == '_':
			c = '/'
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '+', c == '/':
		default:
			continue
		}
		b = append(b, c)
	}
	if len(b)%4 == 1 {
		b = b[:len(b)-1]
	}
	out, err := base64.RawStdEncoding.DecodeString(string(b))
	if err != nil {
		return nil
	}
	return out
}

// Key is takeKey(env, ALMA_SAFE_STORAGE_KEY): the 32-byte key, nil when v
// is empty or not one.
func Key(v string) []byte {
	if v == "" {
		return nil
	}
	if k := nodeBase64(v); len(k) == 32 {
		return k
	}
	return nil
}

// errNodeOnly: the value is one Go does not open as Node would.
var errNodeOnly = errors.New("secrets: opened by Node")

// openSealed is decryptString with the key.
func openSealed(key, enc []byte) (string, error) {
	if len(enc) >= len(sealMagic) && string(enc[:len(sealMagic)]) == string(sealMagic) {
		if key == nil {
			return "", errors.New("safeStorage: the OS keychain key is not available")
		}
		body := enc[len(sealMagic):]
		if len(body) < sealNonce+sealTag {
			return "", errors.New("safeStorage: ciphertext too short")
		}
		block, err := aes.NewCipher(key)
		if err != nil {
			return "", err
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			return "", err
		}
		plain, err := gcm.Open(nil, body[:sealNonce], body[sealNonce:], nil)
		if err != nil {
			return "", err
		}
		if !utf8.Valid(plain) {
			return "", errNodeOnly
		}
		return string(plain), nil
	}
	if len(enc) >= 3 && (string(enc[:3]) == "v10" || string(enc[:3]) == "v11") {
		return "", errNodeOnly // Electron Alma's safeStorage
	}
	if !utf8.Valid(enc) {
		return "", errNodeOnly
	}
	return string(enc), nil
}

// openValue is secretsService.decrypt: the value, "" for Node's null
// (a failed open is logged there and the secret left out), errNodeOnly when
// only Node reads it as Node does.
func openValue(key []byte, stored string) (string, error) {
	switch {
	case strings.HasPrefix(stored, encPrefix):
		if key == nil {
			return "", nil
		}
		v, err := openSealed(key, nodeBase64(stored[len(encPrefix):]))
		if errors.Is(err, errNodeOnly) {
			return "", err
		}
		if err != nil {
			return "", nil
		}
		return v, nil
	case strings.HasPrefix(stored, plainPrefix):
		b := nodeBase64(stored[len(plainPrefix):])
		if !utf8.Valid(b) {
			return "", errNodeOnly
		}
		return string(b), nil
	}
	return "", nil
}

// OpenKey is provider-key-routes.ts openKey: a per-model API key's stored
// form ("enc:" sealed with key, "plain:", or the key itself) opened; ""
// when it cannot be. errNodeOnly when only Node reads it as Node does.
func OpenKey(key []byte, stored string) (string, error) {
	if strings.HasPrefix(stored, encPrefix) || strings.HasPrefix(stored, plainPrefix) {
		return openValue(key, stored)
	}
	return stored, nil
}

// IsNodeOnly reports an error of a value only Node opens.
func IsNodeOnly(err error) bool { return errors.Is(err, errNodeOnly) }

// sealValue is set()'s stored form: encryptValue (sealed, and checked to
// open to the same value), else the plain fallback.
func sealValue(key []byte, value string) (string, error) {
	if key != nil {
		block, err := aes.NewCipher(key)
		if err != nil {
			return "", err
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			return "", err
		}
		nonce := make([]byte, sealNonce)
		if _, err := rand.Read(nonce); err != nil {
			return "", err
		}
		out := append(append([]byte(nil), sealMagic...), nonce...)
		out = gcm.Seal(out, nonce, []byte(value), nil)
		sealed := encPrefix + base64.StdEncoding.EncodeToString(out)
		if v, err := openValue(key, sealed); err == nil && v == value {
			return sealed, nil
		}
	}
	return plainPrefix + base64.StdEncoding.EncodeToString([]byte(value)), nil
}

// Value is one entry of secretsService's decrypted-value cache.
type Value struct {
	Name  string
	Value string
	Env   bool
}

// Values is loadCache(): every secret that opens to a non-empty value, in
// the table's order. why is set when Go does not read the table as Node
// does (the caller leaves the secrets to Node).
func Values(db *sql.DB, key []byte) ([]Value, string) {
	if db == nil {
		return nil, "no database"
	}
	if ok, err := store.TableExists(db, "secrets"); err != nil || !ok {
		return nil, "no secrets table"
	}
	rows, err := db.Query(`SELECT "name", "encrypted_value", "env" FROM "secrets"`)
	if err != nil {
		return nil, "secrets: " + err.Error()
	}
	defer rows.Close()
	var out []Value
	for rows.Next() {
		var name, enc, env any
		if err := rows.Scan(&name, &enc, &env); err != nil {
			return nil, "secrets: " + err.Error()
		}
		n, ok1 := name.(string)
		e, ok2 := enc.(string)
		on, ok3 := truthyInt(env)
		if !ok1 || !ok2 || !ok3 {
			return nil, "a secret row Go does not read as Node does"
		}
		v, err := openValue(key, e)
		if err != nil {
			return nil, "a secret only Node opens"
		}
		if v != "" {
			out = append(out, Value{Name: n, Value: v, Env: on})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, "secrets: " + err.Error()
	}
	return out, ""
}

// SealPlain is encryptStoredSecrets() (migratePlain for each "plain:" row
// that opens to a value): with the keychain key, the plain values are
// sealed, so the boot no longer starts Node to do it. n is how many were
// sealed; an error leaves the rest to Node.
func SealPlain(ctx context.Context, db *sql.DB, key []byte) (int, error) {
	if key == nil {
		return 0, nil
	}
	if ok, err := store.TableExists(db, "secrets"); err != nil || !ok {
		return 0, err
	}
	rows, err := db.QueryContext(ctx, `SELECT "name", "encrypted_value" FROM "secrets" WHERE substr("encrypted_value", 1, 6) = 'plain:'`)
	if err != nil {
		return 0, err
	}
	type plainRow struct{ name, stored string }
	var todo []plainRow
	for rows.Next() {
		var name, enc any
		if err := rows.Scan(&name, &enc); err != nil {
			rows.Close()
			return 0, err
		}
		n, ok1 := name.(string)
		e, ok2 := enc.(string)
		if !ok1 || !ok2 {
			rows.Close()
			return 0, errNodeOnly
		}
		todo = append(todo, plainRow{n, e})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	for _, r := range todo {
		v, err := openValue(key, r.stored)
		if err != nil {
			return n, err
		}
		if v == "" {
			continue // not in loadCache's map: Node leaves it as it is
		}
		sealed, err := sealValue(key, v)
		if err != nil {
			return n, err
		}
		if !strings.HasPrefix(sealed, encPrefix) {
			return n, errNodeOnly
		}
		now := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
		if _, err := db.ExecContext(ctx, `UPDATE "secrets" SET "encrypted_value" = ?, "updated_at" = ? WHERE "secrets"."name" = ? AND "secrets"."encrypted_value" = ?`,
			sealed, now, r.name, r.stored); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
