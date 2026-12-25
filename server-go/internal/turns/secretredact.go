package turns

// G256: secretRedaction.ts's masks, written in Go.
//
// A tool result that held a credential went to Node to be cleaned (the
// masks name a reference token in Node's process-local store), which woke
// an idle Node for every config file or env dump a turn read. Go now masks
// it itself, as redactSecrets does, and keeps the references in its own
// store (secretRefs: the same sha256 ids, the same bound of 500, oldest
// first out). A later tool argument holding a token still goes to Node
// (nativeInputNeedsNode); Node asks here for an id it did not issue
// (secretRedaction.ts adoptGoSecretRefs):
//
//	POST SecretRefsPath {"ids":["0123456789"]} -> {"values":{"0123456789":"…"}}
//
// What Go cannot write as Node does (a fold of ſ or K, a mask through a
// surrogate pair) still goes to Node. Kill switch ALMA_NODE_SECRET_REDACT=1.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// SecretRefsPath is Node's way to the references Go issued.
const SecretRefsPath = "/__alma_go/secret-refs"

func secretRedactInGo() bool { return os.Getenv("ALMA_NODE_SECRET_REDACT") != "1" }

// secretRefLimit is SECRET_REF_LIMIT.
const secretRefLimit = 500

var secretRefs = struct {
	sync.Mutex
	m     map[string]string
	order []string
}{m: map[string]string{}}

// secretRefFor is secretRefFor: the id is the value's, so a value seen twice
// keeps one token.
func secretRefFor(value string) string {
	sum := sha256.Sum256([]byte(value))
	id := hex.EncodeToString(sum[:])[:10]
	secretRefs.Lock()
	defer secretRefs.Unlock()
	if _, ok := secretRefs.m[id]; !ok {
		if len(secretRefs.m) >= secretRefLimit && len(secretRefs.order) > 0 {
			delete(secretRefs.m, secretRefs.order[0])
			secretRefs.order = secretRefs.order[1:]
		}
		secretRefs.m[id] = value
		secretRefs.order = append(secretRefs.order, id)
	}
	return id
}

// credentialKeeps are CREDENTIAL_PATTERNS' keep, in credentialPatterns' order.
var credentialKeeps = []int{11, 4, 7, 8, 3, 5, 4, 3, 6, 4, 4, 6}

var bearerSecretRe = lazyre.New(`(?i)\b(authorization[` + jsSpace + `]*[:=][` + jsSpace + `]*["']?(?:bearer|token)[` + jsSpace + `]+)([^` + jsSpace + `"',}]{8,})`)

// maskSecret is mask: !ok where the kept prefix would split a surrogate
// pair (Node writes the lone half).
func maskSecret(value string, keep int) (string, bool) {
	u := utf16.Encode([]rune(value))
	if keep > len(u) {
		keep = len(u)
	}
	if keep > 0 && keep < len(u) && u[keep-1] >= 0xd800 && u[keep-1] < 0xdc00 {
		return "", false
	}
	return string(utf16.Decode(u[:keep])) + "…[redacted " + strconv.Itoa(len(u)) + " chars; write {{alma-secret:" + secretRefFor(value) + "}} in a tool argument to use the real value]", true
}

// replaceSubmatches is String#replace with a /g regex and a replacer that
// reads the groups.
func replaceSubmatches(re *lazyre.Regexp, s string, fn func(g []string) string) string {
	locs := re.FindAllStringSubmatchIndex(s, -1)
	if locs == nil {
		return s
	}
	var b strings.Builder
	last := 0
	for _, loc := range locs {
		b.WriteString(s[last:loc[0]])
		g := make([]string, len(loc)/2)
		for i := range g {
			if loc[2*i] >= 0 {
				g[i] = s[loc[2*i]:loc[2*i+1]]
			}
		}
		b.WriteString(fn(g))
		last = loc[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

// redactSegment is redactSegment; !ok: Go cannot write Node's.
func redactSegment(text string) (string, bool) {
	if text == "" {
		return text, true
	}
	ok := true
	masked := func(v string, keep int) string {
		m, good := maskSecret(v, keep)
		if !good {
			ok = false
			return v
		}
		return m
	}
	out := text
	for i, re := range credentialPatterns {
		keep := credentialKeeps[i]
		out = re.ReplaceAllStringFunc(out, func(m string) string { return masked(m, keep) })
	}
	out = replaceSubmatches(bearerSecretRe, out, func(g []string) string { return g[1] + masked(g[2], 4) })
	out = replaceSubmatches(keyedSecretRe, out, func(g []string) string {
		if strings.Contains(g[2], "…[redacted") || !looksLikeCredentialValue(g[2]) {
			return g[1] + g[2]
		}
		return g[1] + masked(g[2], 3)
	})
	return out, ok
}

// redactSecretText is redactSecrets: the parts outside long base64 runs.
func redactSecretText(text string) (string, bool) {
	if text == "" {
		return text, true
	}
	if asciiFold(text) {
		return text, false
	}
	var b strings.Builder
	last := 0
	for _, loc := range base64BlobRe.FindAllStringIndex(text, -1) {
		seg, ok := redactSegment(text[last:loc[0]])
		if !ok {
			return text, false
		}
		b.WriteString(seg)
		b.WriteString(text[loc[0]:loc[1]])
		last = loc[1]
	}
	if last == 0 {
		return redactSegment(text)
	}
	seg, ok := redactSegment(text[last:])
	if !ok {
		return text, false
	}
	b.WriteString(seg)
	return b.String(), true
}

// redactSecrets is redactInPlace: v with every secret masked, the image
// payloads skipped; Node takes the result where Go cannot write a mask.
func (c *resultCleaner) redactSecrets(v any) any {
	if !secretRedactInGo() {
		c.checkSecrets(v)
		return v
	}
	if c.fallback {
		return v
	}
	switch x := v.(type) {
	case string:
		if astralSecretRisk(x) {
			c.fallback = true
			return x
		}
		if !containsSecret(x) {
			return x
		}
		out, ok := redactSecretText(x)
		if !ok {
			c.fallback = true
			return x
		}
		return out
	case []any:
		var out []any
		for i, e := range x {
			ne := c.redactSecrets(e)
			if out == nil && !sameValue(ne, e) {
				out = make([]any, len(x))
				copy(out, x[:i])
			}
			if out != nil {
				out[i] = ne
			}
		}
		if out == nil {
			return x
		}
		return out
	case *jsjson.Object:
		if x == nil {
			return x
		}
		typ, _ := x.Get("type")
		data, _ := x.Get("data")
		_, dataStr := data.(string)
		var out *jsjson.Object
		keys := x.Keys()
		for i, k := range keys {
			nv, _ := x.Get(k)
			if k == "image_base64" || k == "thumbBase64" || (k == "data" && typ == "image" && dataStr) {
				if out != nil {
					out.Set(k, nv)
				}
				continue
			}
			rv := c.redactSecrets(nv)
			if out == nil && !sameValue(rv, nv) {
				out = jsjson.NewObject()
				for _, pk := range keys[:i] {
					pv, _ := x.Get(pk)
					out.Set(pk, pv)
				}
			}
			if out != nil {
				out.Set(k, rv)
			}
		}
		if out == nil {
			return x
		}
		return out
	}
	return v
}

// astralSecretRisk: a keyed or bearer value whose length JS counts in UTF-16
// units, which an astral character makes differ from Go's runes: Node
// decides.
func astralSecretRisk(s string) bool {
	astral := false
	for _, r := range s {
		if r > 0xffff {
			astral = true
			break
		}
	}
	if !astral {
		return false
	}
	var b strings.Builder
	for _, r := range s {
		if r > 0xffff {
			b.WriteString("\ue000\ue000")
		} else {
			b.WriteRune(r)
		}
	}
	e := b.String()
	for _, re := range []*lazyre.Regexp{keyedSecretRe, bearerSecretRe} {
		for _, m := range re.FindAllString(e, -1) {
			if strings.ContainsRune(m, 0xe000) {
				return true
			}
		}
	}
	return false
}

// sameValue: redactSecrets gave v back untouched.
func sameValue(a, b any) bool {
	switch x := a.(type) {
	case string:
		y, ok := b.(string)
		return ok && x == y
	case []any:
		y, ok := b.([]any)
		return ok && len(x) == len(y) && (len(x) == 0 || &x[0] == &y[0])
	case *jsjson.Object:
		y, ok := b.(*jsjson.Object)
		return ok && x == y
	}
	return true
}

// ServeSecretRefs is SecretRefsPath: the values of the ids Go issued.
func ServeSecretRefs(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []string `json:"ids"`
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "bad request"})
		return
	}
	values := map[string]string{}
	secretRefs.Lock()
	for _, id := range req.IDs {
		if v, ok := secretRefs.m[id]; ok {
			values[id] = v
		}
	}
	secretRefs.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]any{"values": values})
}

// G257: a tool argument naming a reference Go issued runs in Go. Node put
// the value back (toolHooks restoreSecretRefsInInput, after its hooks, for
// SECRET_REF_TOOLS only), so every such call went to Node, waking it. Go
// now restores what its own store holds; an id it did not issue (one Node's
// cleaning gave) still goes to Node, which may hold it.

// secretRefTools are SECRET_REF_TOOLS: the tools whose arguments are restored.
var secretRefTools = map[string]bool{"Bash": true, "Edit": true, "MultiEdit": true, "Write": true, "NotebookEdit": true, "run_script": true}

var (
	// secretMaskRe is MASK_RE: the whole mask pasted back.
	secretMaskRe = lazyre.New(`[^` + jsSpace + `"'` + "`" + `]*…\[redacted \d+ chars; write \{\{alma-secret:([0-9a-f]{10})\}\} in a tool argument to use the real value\]`)
	// secretTokenRe is SECRET_REF_RE.
	secretTokenRe = lazyre.New(`\{\{alma-secret:([0-9a-f]{10})\}\}`)
)

func secretRefValue(id string) (string, bool) {
	secretRefs.Lock()
	defer secretRefs.Unlock()
	v, ok := secretRefs.m[id]
	return v, ok
}

// restoreSecretText is restoreSecretRefs; !ok: an id Go does not hold.
func restoreSecretText(s string) (string, bool) {
	if !strings.Contains(s, "alma-secret:") {
		return s, true
	}
	ok := true
	look := func(g []string) string {
		v, found := secretRefValue(g[1])
		if !found {
			ok = false
			return g[0]
		}
		return v
	}
	out := replaceSubmatches(secretMaskRe, s, look)
	out = replaceSubmatches(secretTokenRe, out, look)
	return out, ok
}

// nativeInputFor is the input a tool Go runs gets: as Node's hooks would
// hand it over, references restored for SECRET_REF_TOOLS. !ok: Node's (a
// lone surrogate Go's decoding replaced, an id Go did not issue, the kill
// switch).
func nativeInputFor(name string, in any) (any, bool) {
	if !nativeInputNeedsNode(in) {
		return in, true
	}
	if !secretRedactInGo() {
		return in, false
	}
	return restoreSecretInput(in, secretRefTools[name])
}

func restoreSecretInput(v any, restore bool) (any, bool) {
	switch x := v.(type) {
	case string:
		if strings.ContainsRune(x, utf8.RuneError) {
			return x, false
		}
		if !restore {
			return x, true
		}
		return restoreSecretText(x)
	case []any:
		var out []any
		for i, e := range x {
			ne, ok := restoreSecretInput(e, restore)
			if !ok {
				return v, false
			}
			if out == nil && !sameValue(ne, e) {
				out = make([]any, len(x))
				copy(out, x[:i])
			}
			if out != nil {
				out[i] = ne
			}
		}
		if out == nil {
			return x, true
		}
		return out, true
	case *jsjson.Object:
		if x == nil {
			return x, true
		}
		var out *jsjson.Object
		keys := x.Keys()
		for i, k := range keys {
			if strings.ContainsRune(k, utf8.RuneError) {
				return v, false
			}
			e, _ := x.Get(k)
			ne, ok := restoreSecretInput(e, restore)
			if !ok {
				return v, false
			}
			if out == nil && !sameValue(ne, e) {
				out = jsjson.NewObject()
				for _, pk := range keys[:i] {
					pv, _ := x.Get(pk)
					out.Set(pk, pv)
				}
			}
			if out != nil {
				out.Set(k, ne)
			}
		}
		if out == nil {
			return x, true
		}
		return out, true
	}
	return v, true
}
