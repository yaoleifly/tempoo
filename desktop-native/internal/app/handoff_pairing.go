package app

// The project-handoff pairing link (shared/lib/remoteHandoff.ts) and the
// remembered hosts (electron/remoteHandoffHosts.ts): another desktop's
// end-to-end encrypted alma://connect link, remembered from Remote Access
// settings (handoff_settings.go) and opened in the main window's native
// chat (rc_open.go).

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// hoPairing is RemoteHandoffPairing.
type hoPairing struct {
	relayOrigin string
	code        string
	// direct is the host's LAN-direct tunnel socket when it answers from
	// here (RemoteHosts.DirectURL); the page dials it before the relay.
	direct string
}

var hoCodeRE = lazyre.New(`^[A-Za-z0-9_-]{43}$`)

func hoLoopback(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

// hoParsePairing is parseRemoteHandoffPairing: an alma://connect link
// with e2e=1, a 43-character key and an https relay (http only on
// loopback) without credentials, query or fragment. A pairing key grants
// access to the owner's running host, never a public share.
func hoParsePairing(link string) (hoPairing, bool) {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || u.Scheme != "alma" || u.Host != "connect" {
		return hoPairing{}, false
	}
	q := u.Query()
	if q.Get("e2e") != "1" {
		return hoPairing{}, false
	}
	code := q.Get("k")
	if !hoCodeRE.MatchString(code) {
		return hoPairing{}, false
	}
	o, err := url.Parse(q.Get("u"))
	if err != nil || o.Host == "" || o.Opaque != "" {
		return hoPairing{}, false
	}
	scheme := strings.ToLower(o.Scheme)
	host := strings.ToLower(o.Hostname())
	if scheme != "https" && !(scheme == "http" && hoLoopback(host)) {
		return hoPairing{}, false
	}
	if o.User != nil || o.RawQuery != "" || o.Fragment != "" {
		return hoPairing{}, false
	}
	// origin.href without its trailing slashes: lowercase host, no
	// default port.
	hostPort := strings.ToLower(o.Host)
	if p := o.Port(); (scheme == "https" && p == "443") || (scheme == "http" && p == "80") {
		hostPort = strings.TrimSuffix(hostPort, ":"+p)
	}
	origin := scheme + "://" + hostPort + o.EscapedPath()
	return hoPairing{relayOrigin: strings.TrimRight(origin, "/"), code: code}, true
}

// hoQueryEscape is URLSearchParams' encoding of one value.
func hoQueryEscape(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "~", "%7E")
}

// ---- Remembered hosts ----

const (
	hoMaxLabel = 60
	hoMaxHosts = 20
	// hoKeySecret is the keychain entry holding the AES key that seals the
	// remembered links. It is not an agent Secret: those go into shells.
	hoKeySecret = "remote-handoff-hosts-key"
	// hoHostsFile is the native app's list, apart from Electron's
	// remote-handoff-hosts.json, whose safeStorage seal it cannot open.
	hoHostsFile = "remote-handoff-hosts-native.json"
)

// hoHost is SavedRemoteHost (with the sealed link on disk).
type hoHost struct {
	ID           string  `json:"id"`
	Label        string  `json:"label"`
	RelayHost    string  `json:"relayHost"`
	SavedAt      string  `json:"savedAt"`
	LastOpenedAt *string `json:"lastOpenedAt"`
	Sealed       string  `json:"sealed,omitempty"`
}

// hoSealer is RemoteHostSealer.
type hoSealer interface {
	available() bool
	seal(text string) (string, error)
	unseal(sealed string) (string, error)
}

// hoStore is RemoteHostStore over a 0600 JSON file.
type hoStore struct {
	mu     sync.Mutex
	path   string
	sealer hoSealer
	now    func() time.Time
}

var (
	hoStoreOnce sync.Once
	hoStoreInst *hoStore
)

// hoHosts is the app's store, in PathUserData, sealed by the keychain.
func hoHosts() *hoStore {
	hoStoreOnce.Do(func() {
		dir, err := mygo.App.Path(mygo.PathUserData)
		if err != nil {
			dir = os.TempDir()
		}
		hoStoreInst = &hoStore{path: filepath.Join(dir, hoHostsFile), sealer: &hoKeychainSealer{}, now: time.Now}
		x3HandoffImport(hoStoreInst) // x3_handoff_import.go: Electron's remembered hosts, once
	})
	return hoStoreInst
}

func hoStamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

func (s *hoStore) canRemember() bool { return s.sealer.available() }

func (s *hoStore) load() []hoHost {
	b, err := os.ReadFile(s.path)
	if err != nil || len(b) == 0 {
		return nil
	}
	var raw []json.RawMessage
	if json.Unmarshal(b, &raw) != nil {
		// A corrupt file only loses the remembered list.
		return nil
	}
	out := make([]hoHost, 0, len(raw))
	for _, r := range raw {
		var h struct {
			ID, Label, Sealed *string
			RelayHost         string
			SavedAt           string
			LastOpenedAt      *string
		}
		if json.Unmarshal(r, &h) != nil || h.ID == nil || h.Sealed == nil || h.Label == nil {
			continue
		}
		out = append(out, hoHost{ID: *h.ID, Label: *h.Label, Sealed: *h.Sealed, RelayHost: h.RelayHost, SavedAt: h.SavedAt, LastOpenedAt: h.LastOpenedAt})
	}
	return out
}

func (s *hoStore) save(hosts []hoHost) error {
	if hosts == nil {
		hosts = []hoHost{}
	}
	b, err := json.Marshal(hosts)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(s.path, b, 0o600); err != nil {
		return err
	}
	return os.Chmod(s.path, 0o600)
}

// list is the saved hosts without their links, last opened (or saved)
// first.
func (s *hoStore) list() []hoHost {
	s.mu.Lock()
	defer s.mu.Unlock()
	hosts := s.load()
	for i := range hosts {
		hosts[i].Sealed = ""
	}
	key := func(h hoHost) string {
		if h.LastOpenedAt != nil {
			return *h.LastOpenedAt
		}
		return h.SavedAt
	}
	sort.SliceStable(hosts, func(i, j int) bool { return key(hosts[i]) > key(hosts[j]) })
	return hosts
}

// hoHostID is a saved host's id: its pairing key's, so the same computer
// behind another relay is the same entry.
func hoHostID(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])[:16]
}

// remember saves (or refreshes) a host; one pairing code is one entry.
func (s *hoStore) remember(link, label string) (hoHost, error) {
	p, ok := hoParsePairing(link)
	if !ok {
		return hoHost{}, errors.New("Not an end-to-end encrypted Alma pairing link.")
	}
	if !s.sealer.available() {
		return hoHost{}, errors.New("This computer has no OS-level encryption, so the host was not remembered.")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	id := hoHostID(p.code)
	relayHost := p.relayOrigin
	if u, err := url.Parse(p.relayOrigin); err == nil {
		relayHost = u.Host
	}
	hosts := s.load()
	var existing *hoHost
	for i := range hosts {
		if hosts[i].ID == id {
			existing = &hosts[i]
		}
	}
	clean := hoTruncate(strings.TrimSpace(label), hoMaxLabel)
	stamp := hoStamp(s.now())
	sealed, err := s.sealer.seal(strings.TrimSpace(link))
	if err != nil {
		return hoHost{}, err
	}
	e := hoHost{ID: id, Label: clean, RelayHost: relayHost, SavedAt: stamp, LastOpenedAt: &stamp, Sealed: sealed}
	if existing != nil {
		e.SavedAt = existing.SavedAt
		if e.Label == "" {
			e.Label = existing.Label
		}
	}
	if e.Label == "" {
		e.Label = relayHost
	}
	next := []hoHost{e}
	for _, h := range hosts {
		if h.ID != id {
			next = append(next, h)
		}
	}
	if len(next) > hoMaxHosts {
		next = next[:hoMaxHosts]
	}
	if err := s.save(next); err != nil {
		return hoHost{}, err
	}
	e.Sealed = ""
	return e, nil
}

// open is the pairing link of a saved host, marked as just opened.
func (s *hoStore) open(id string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	hosts := s.load()
	for i := range hosts {
		if hosts[i].ID != id {
			continue
		}
		link, err := s.sealer.unseal(hosts[i].Sealed)
		if err != nil {
			return "", err
		}
		stamp := hoStamp(s.now())
		hosts[i].LastOpenedAt = &stamp
		if err := s.save(hosts); err != nil {
			return "", err
		}
		return link, nil
	}
	return "", errors.New("This saved host no longer exists.")
}

func (s *hoStore) forget(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var next []hoHost
	for _, h := range s.load() {
		if h.ID != id {
			next = append(next, h)
		}
	}
	return s.save(next)
}

// hoTruncate is String.prototype.slice(0, n) by UTF-16 units, rounded
// down to whole runes.
func hoTruncate(s string, n int) string {
	units := 0
	for i, r := range s {
		w := 1
		if r > 0xFFFF {
			w = 2
		}
		if units+w > n {
			return s[:i]
		}
		units += w
	}
	return s
}

// hoKeychainSealer seals with AES-256-GCM under a key kept in the system
// credential store (mygo.Secrets), as safeStorage keys its encryption with
// the keychain. Without a credential store nothing is remembered, never a
// plaintext key on disk.
type hoKeychainSealer struct {
	mu    sync.Mutex
	key   []byte
	known bool
	ok    bool
}

func (k *hoKeychainSealer) aead(create bool) (cipher.AEAD, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.key == nil {
		b, err := ksSecrets().Get(hoKeySecret)
		switch {
		case err == nil:
			k.key, _ = base64.StdEncoding.DecodeString(string(b))
		case errors.Is(err, mygo.ErrSecretNotFound) && create:
			key := make([]byte, 32)
			if _, err := rand.Read(key); err != nil {
				return nil, err
			}
			if err := ksSecrets().Set(hoKeySecret, []byte(base64.StdEncoding.EncodeToString(key))); err != nil {
				return nil, err
			}
			k.key = key
		default:
			return nil, err
		}
		if len(k.key) != 32 {
			k.key = nil
			return nil, errors.New("the remembered hosts' key is damaged")
		}
	}
	blk, err := aes.NewCipher(k.key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(blk)
}

// available is safeStorage.isEncryptionAvailable: a credential store
// answers (with the key or "not found").
func (k *hoKeychainSealer) available() bool {
	k.mu.Lock()
	if k.known {
		ok := k.ok
		k.mu.Unlock()
		return ok
	}
	k.mu.Unlock()
	_, err := ksSecrets().Get(hoKeySecret)
	ok := err == nil || errors.Is(err, mygo.ErrSecretNotFound)
	k.mu.Lock()
	k.known, k.ok = true, ok
	k.mu.Unlock()
	return ok
}

func (k *hoKeychainSealer) seal(text string) (string, error) {
	g, err := k.aead(true)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, g.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(g.Seal(nonce, nonce, []byte(text), nil)), nil
}

func (k *hoKeychainSealer) unseal(sealed string) (string, error) {
	g, err := k.aead(false)
	if errors.Is(err, mygo.ErrSecretNotFound) {
		return "", errors.New("the system keyring no longer has the key of the saved computers; pair this computer again")
	}
	if err != nil {
		return "", err
	}
	b, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil || len(b) < g.NonceSize() {
		return "", errors.New("the remembered host could not be decrypted")
	}
	out, err := g.Open(nil, b[:g.NonceSize()], b[g.NonceSize():], nil)
	if err != nil {
		return "", errors.New("the remembered host could not be decrypted")
	}
	return string(out), nil
}
