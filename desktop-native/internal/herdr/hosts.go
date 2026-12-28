package herdr

import (
	"sync"
	"time"
)

// Route is how a tunnel reaches a remembered computer: "direct" (the LAN,
// or its Tailscale address: see TunnelStatus.Tailnet) or "relay".
type Route string

// The tunnel states (HostTunnelStatus.state).
const (
	TunnelIdle       = "idle"
	TunnelConnecting = "connecting"
	TunnelReady      = "ready"
	TunnelClosed     = "closed"
	TunnelError      = "error"
)

// TunnelStatus is the tunnel to a remembered computer.
type TunnelStatus struct {
	State string `json:"state"`
	Route Route  `json:"route"`
	// Tailnet: the direct road runs to the computer's Tailscale address,
	// not across the local network.
	Tailnet bool `json:"tailnet,omitempty"`
	// VPN: that address is on another virtual network of the user's
	// (EasyTier, ZeroTier, WireGuard); Tailnet is set too.
	VPN       bool   `json:"vpn,omitempty"`
	Error     string `json:"error,omitempty"`
	Switching bool   `json:"switching"`
	// Repair: the computer replaced this pairing code; pair again.
	Repair bool `json:"repair,omitempty"`
}

// Host is a computer whose herdr this window can drive.
type Host struct {
	ID    string
	Label string
	// Remote is false for this computer.
	Remote bool
	// Status is the tunnel's, nil for this computer or until it is known.
	Status *TunnelStatus
}

// HostsState is the registry's state (HostsState). Never mutated once
// published.
type HostsState struct {
	Ready bool
	Hosts []Host
	// CanRemember: remembering computers needs the system keychain.
	CanRemember bool
	Selected    string
}

// RemoteHost is a remembered computer as the host store lists it.
type RemoteHost struct {
	ID    string
	Label string
}

// Remote is the native side of the Electron main process's herdr-remote
// IPC (window.almaHerdrRemote). nil when the app has none: then only this
// computer is listed.
type Remote interface {
	// Info is the per-launch token, keychain availability and the hosts.
	Info() (token string, canRemember bool, hosts []RemoteHost, err error)
	// Status is the host's tunnel now.
	Status(id string) (TunnelStatus, error)
	// Connect dials now; the answer comes through Registry.TakeStatus.
	Connect(id string) error
	// Reconnect starts the tunnel over from nothing.
	Reconnect(id string) error
}

const (
	selectedKey = "alma.herdr.host"
	// A computer that was asleep is redialled within a minute of waking:
	// five minutes apart (Discord: pseudoyu) left it away long after it
	// was back.
	healFirst = 30 * time.Second
	healMax   = 60 * time.Second
)

type healEntry struct {
	timer *time.Timer
	delay time.Duration
}

// Registry is the computers whose herdr this window can drive: this one,
// and the ones remembered from a pairing link. Each has one Store for the
// life of the window, started the first time something asks for it
// (hosts.ts).
type Registry struct {
	base   string
	remote Remote
	prefs  Prefs

	mu      sync.Mutex
	st      HostsState
	subs    map[int]func()
	nsub    int
	token   string
	stores  map[string]*Store
	acts    map[string]*Activity
	redials map[string]map[int]func()
	heal    map[string]*healEntry
	loading bool
	actMu   sync.Mutex
}

// NewRegistry returns the registry for the local server at base
// (http://127.0.0.1:port). remote and prefs may be nil.
func NewRegistry(base string, remote Remote, prefs Prefs) *Registry {
	sel := ""
	if prefs != nil {
		prefs.Get(selectedKey, &sel)
	}
	if sel == "" {
		sel = LocalHostID
	}
	return &Registry{
		base: base, remote: remote, prefs: prefs,
		st:   HostsState{Selected: sel},
		subs: map[int]func(){}, stores: map[string]*Store{}, acts: map[string]*Activity{},
		redials: map[string]map[int]func(){}, heal: map[string]*healEntry{},
	}
}

// State is the current state.
func (r *Registry) State() HostsState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.st
}

// Subscribe calls fn after every change and loads the hosts the first time.
func (r *Registry) Subscribe(fn func()) (unsubscribe func()) {
	r.mu.Lock()
	id := r.nsub
	r.nsub++
	r.subs[id] = fn
	r.mu.Unlock()
	r.Load()
	return func() {
		r.mu.Lock()
		delete(r.subs, id)
		r.mu.Unlock()
	}
}

func (r *Registry) set(f func(st *HostsState)) {
	r.mu.Lock()
	f(&r.st)
	fns := make([]func(), 0, len(r.subs))
	for _, fn := range r.subs {
		fns = append(fns, fn)
	}
	r.mu.Unlock()
	notify(fns)
}

// OnRedial calls fn whenever the host's tunnel comes back or moves between
// the relay and the LAN.
func (r *Registry) OnRedial(id string, fn func()) (unsubscribe func()) {
	r.mu.Lock()
	set := r.redials[id]
	if set == nil {
		set = map[int]func(){}
		r.redials[id] = set
	}
	k := r.nsub
	r.nsub++
	set[k] = fn
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		delete(set, k)
		r.mu.Unlock()
	}
}

// Load reads the hosts once, in the background.
func (r *Registry) Load() {
	r.mu.Lock()
	if r.loading {
		r.mu.Unlock()
		return
	}
	r.loading = true
	r.mu.Unlock()
	go r.Refresh()
}

// Refresh reads the remembered computers again, after one was added,
// renamed or forgotten. It blocks; call it off the UI thread.
func (r *Registry) Refresh() {
	var (
		token       string
		canRemember bool
		remote      []RemoteHost
	)
	if r.remote != nil {
		var err error
		token, canRemember, remote, err = r.remote.Info()
		if err != nil {
			remote = nil
		}
	}
	r.mu.Lock()
	r.token = token
	previous := map[string]*TunnelStatus{}
	for _, h := range r.st.Hosts {
		previous[h.ID] = h.Status
	}
	hosts := []Host{{ID: LocalHostID}}
	for _, h := range remote {
		hosts = append(hosts, Host{ID: h.ID, Label: h.Label, Remote: true, Status: previous[h.ID]})
	}
	var stop []*Store
	for id, s := range r.stores {
		found := false
		for _, h := range hosts {
			found = found || h.ID == id
		}
		if !found {
			stop = append(stop, s)
			delete(r.stores, id)
			delete(r.acts, id)
		}
	}
	sel := LocalHostID
	for _, h := range hosts {
		if h.ID == r.st.Selected {
			sel = h.ID
		}
	}
	r.mu.Unlock()
	for _, s := range stop {
		s.Stop()
	}
	r.set(func(st *HostsState) {
		*st = HostsState{Ready: true, Hosts: hosts, CanRemember: canRemember, Selected: sel}
	})
	for _, h := range hosts {
		if h.Remote && h.Status == nil && r.remote != nil {
			go func(id string) {
				if s, err := r.remote.Status(id); err == nil {
					r.TakeStatus(id, s)
				}
			}(h.ID)
		}
	}
}

// TakeStatus records a tunnel's status (the herdr-remote-status event).
func (r *Registry) TakeStatus(id string, status TunnelStatus) {
	var before *TunnelStatus
	found := false
	r.set(func(st *HostsState) {
		for i, h := range st.Hosts {
			if h.ID != id {
				continue
			}
			found = true
			before = h.Status
			hosts := append([]Host(nil), st.Hosts...)
			s := status
			hosts[i].Status = &s
			st.Hosts = hosts
			return
		}
	})
	if !found {
		return
	}
	// The tunnel came back, or moved between the relay and the LAN: redial
	// now rather than after a backoff.
	if status.State == TunnelReady && (before == nil || before.State != TunnelReady || before.Route != status.Route) {
		r.mu.Lock()
		s := r.stores[id]
		var fns []func()
		for _, fn := range r.redials[id] {
			fns = append(fns, fn)
		}
		r.mu.Unlock()
		if s != nil {
			s.Kick()
		}
		notify(fns)
	}
	r.watchHealth(id, status)
}

// watchHealth starts over a computer that stays away while its agents are
// on screen, the way a relaunch would.
func (r *Registry) watchHealth(id string, status TunnelStatus) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.heal[id]
	if e == nil {
		e = &healEntry{delay: healFirst}
		r.heal[id] = e
	}
	if status.State == TunnelReady {
		if e.timer != nil {
			e.timer.Stop()
		}
		e.timer = nil
		e.delay = healFirst
		return
	}
	if e.timer != nil || r.stores[id] == nil {
		return
	}
	e.timer = time.AfterFunc(e.delay, func() {
		r.mu.Lock()
		e.timer = nil
		var host *Host
		for i := range r.st.Hosts {
			if r.st.Hosts[i].ID == id {
				host = &r.st.Hosts[i]
			}
		}
		running := r.stores[id] != nil
		r.mu.Unlock()
		if host == nil || (host.Status != nil && host.Status.State == TunnelReady) || !running {
			return
		}
		r.Reconnect(id)
		r.mu.Lock()
		e.delay = min(e.delay*2, healMax)
		r.mu.Unlock()
		if host.Status != nil {
			r.watchHealth(id, *host.Status)
		}
	})
}

// Reconnect starts a remembered computer's link over: a new tunnel, and the
// agents redialled on it.
func (r *Registry) Reconnect(id string) {
	if id == LocalHostID {
		return
	}
	go func() {
		if r.remote != nil {
			_ = r.remote.Reconnect(id)
		}
		if s := r.Running(id); s != nil {
			s.Restart()
		}
	}()
}

// Select makes id the computer the sidebar shows, remembered across launches.
func (r *Registry) Select(id string) {
	if r.State().Selected == id {
		return
	}
	if r.prefs != nil {
		r.prefs.Set(selectedKey, id)
	}
	r.set(func(st *HostsState) { st.Selected = id })
}

// Store is the host's store, started.
func (r *Registry) Store(id string) *Store {
	r.mu.Lock()
	s := r.stores[id]
	if s != nil {
		r.mu.Unlock()
		return s
	}
	base := r.base
	// A native Remote serves the tunnels on a loopback proxy of its own.
	if b, ok := r.remote.(interface{ Base() string }); ok && id != LocalHostID {
		base = b.Base()
	}
	s = NewStore(BackendFor(id, base, r.token))
	r.stores[id] = s
	r.mu.Unlock()
	if id != LocalHostID && r.remote != nil {
		go func() { _ = r.remote.Connect(id) }()
	}
	s.Start()
	return s
}

// Running is the host's store when it already runs, else nil.
func (r *Registry) Running(id string) *Store {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stores[id]
}

// Activity is the activity of the host's store (activityFor), started with it.
func (r *Registry) Activity(id string) *Activity {
	s := r.Store(id)
	r.actMu.Lock()
	defer r.actMu.Unlock()
	r.mu.Lock()
	a := r.acts[id]
	r.mu.Unlock()
	if a != nil {
		return a
	}
	a = NewActivity(s, r.prefs)
	r.mu.Lock()
	r.acts[id] = a
	r.mu.Unlock()
	return a
}

// Close stops every store.
func (r *Registry) Close() {
	r.mu.Lock()
	stores := r.stores
	r.stores = map[string]*Store{}
	r.acts = map[string]*Activity{}
	r.mu.Unlock()
	for _, s := range stores {
		s.Stop()
	}
}
