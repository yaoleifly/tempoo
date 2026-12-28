package server

// G182: a standalone alma-server's self-updater in Go. The Linux package's
// launcher (alma-server-launcher.sh) starts the newest copy of the server
// with ALMA_SERVER_VERSIONS (where new versions go) and ALMA_SERVER_HOME
// (the copy running); server.ts then started
// electron/headless/self-update.ts, which kept a lazy Node awake for good
// (lazy.go's "self-update" reason) just to check GitHub every 30 minutes.
// Go runs the same updater now (internal/selfupdate): its checks, its
// download into the versions, its automatic restart once nothing would be
// cut off, and the /api/update/* answers with no native host. Node is
// started with both variables empty, so its startSelfUpdater stays off and
// there is one updater.
//
// Go runs it when it can tell what an automatic restart would cut off as
// Node did: herdr and the cron group in Go, and the generation registry
// (which mirrors Node's activeGenerations). Otherwise, or with
// ALMA_NODE_SELF_UPDATE=1, Node's runs as before.

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"os"
	"runtime"
	"sync/atomic"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/selfupdate"
	"github.com/yetone/alma/server-go/internal/updatehost"
)

const selfUpdateNodeKey = "ALMA_NODE_SELF_UPDATE"

// selfUpdateGOOS and selfUpdateGOARCH are the platform the updater is for
// (a test sets them).
var selfUpdateGOOS, selfUpdateGOARCH = runtime.GOOS, runtime.GOARCH

// selfUpdateState is the Server's G182 state.
type selfUpdateState struct {
	host     *updatehost.Service // the update routes: a native host pauses the updater
	upd      atomic.Pointer[selfupdate.Updater]
	relaunch chan struct{} // the updater asks Run to end with nodechild.ErrRelaunch
}

// selfUpdateArch is process.arch for goarch, among the arches a server
// package is built for; "" for others.
func selfUpdateArch(goarch string) string {
	switch goarch {
	case "amd64":
		return "x64"
	case "arm64":
		return "arm64"
	}
	return ""
}

// selfUpdateGo is whether Go runs the self-updater: the version running,
// or why not ("" with a reason).
func (s *Server) selfUpdateGo() (version, why string) {
	if s.nodeGetenv("ALMA_SERVER_VERSIONS") == "" {
		return "", "not started by the package's launcher"
	}
	if os.Getenv(selfUpdateNodeKey) == "1" {
		return "", selfUpdateNodeKey + "=1"
	}
	if selfUpdateGOOS != "linux" || selfUpdateArch(selfUpdateGOARCH) == "" {
		return "", "no server package for " + selfUpdateGOOS + "/" + selfUpdateGOARCH
	}
	// app.getVersion(): ALMA_VERSION, which server-entry.ts sets from the
	// version the bundle was built with.
	v := s.nodeGetenv("ALMA_VERSION")
	if v == "" {
		v = bundleVersion(s.nodeScript)
	}
	if _, ok := selfupdate.ParseVersion(v); !ok {
		return "", "the version running is not X.Y.Z"
	}
	if s.herdrRT == nil {
		return "", "herdr is Node's"
	}
	if s.Cron == nil {
		return "", "the cron group is Node's"
	}
	if s.Threads == nil || !s.Threads.Controls() {
		return "", "the generation registry is off"
	}
	return v, ""
}

// selfUpdateEnv is what Go adds to Node's environment while it runs the
// updater: both launcher variables empty (exec keeps a key's last value),
// so server.ts starts none. s.nodeEnv keeps them, for nodeGetenv.
func (s *Server) selfUpdateEnv() []string {
	if v, _ := s.selfUpdateGo(); v == "" {
		return nil
	}
	return []string{"ALMA_SERVER_VERSIONS=", "ALMA_SERVER_HOME="}
}

// storedGeneral is the stored settings' general section (nil when there is
// none or it can't be read: the defaults).
func storedGeneral(ctx context.Context, db *sql.DB) *jsonx.Object {
	var general *jsonx.Object
	storedSettingOn(ctx, db, func(o *jsonx.Object) bool {
		general, _ = jsonx.AsObject(o.Val("general"))
		return true
	})
	return general
}

// startSelfUpdateGo is startSelfUpdater's call in server.ts, when Go runs
// it; Run calls it once.
func (s *Server) startSelfUpdateGo() {
	current, why := s.selfUpdateGo()
	if current == "" {
		if s.nodeGetenv("ALMA_SERVER_VERSIONS") != "" {
			log.Printf("[self-update] Node runs it: %s", why)
		}
		return
	}
	u := selfupdate.New(s.selfUpdateOptions(current))
	s.su.upd.Store(u)
	log.Printf("[self-update] on (%s); versions in %s", s.selfUpdateMode(), s.nodeGetenv("ALMA_SERVER_VERSIONS"))
	u.Start()
}

func (s *Server) selfUpdateMode() selfupdate.Mode {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var general *jsonx.Object
	if db := s.DB(); db != nil {
		general = storedGeneral(ctx, db)
	}
	return selfupdate.ModeOf(s.nodeGetenv("ALMA_AUTO_UPDATE"), general)
}

func (s *Server) selfUpdateOptions(current string) selfupdate.Options {
	client := providers.GlobalClient(s.DB) // the fetch of GlobalProxyRoutingDispatcher
	if s.su.relaunch == nil {
		s.su.relaunch = make(chan struct{}, 1)
	}
	relaunch := s.su.relaunch
	return selfupdate.Options{
		Current:       current,
		Arch:          selfUpdateArch(selfUpdateGOARCH),
		Platform:      selfUpdateGOOS,
		VersionsDir:   s.nodeGetenv("ALMA_SERVER_VERSIONS"),
		Home:          s.nodeGetenv("ALMA_SERVER_HOME"),
		Mode:          s.selfUpdateMode,
		LatestRelease: selfupdate.LatestRelease(s.nodeGetenv("ALMA_SERVER_UPDATE_URL"), client),
		Fetch:         selfupdate.Fetcher(client),
		Busy:          s.selfUpdateBusy,
		Relaunch: func() {
			select {
			case relaunch <- struct{}{}:
			default:
			}
		},
		Paused: func() bool { return s.su.host != nil && s.su.host.HasHost() },
		Log:    func(m string) { log.Printf("[self-update] %s", m) },
	}
}

// selfUpdateBusy is server.ts' busy(): replies running (the registry
// mirrors activeGenerations), a scheduled task due within CronMargin, herdr
// agents at work.
func (s *Server) selfUpdateBusy(context.Context) (selfupdate.Busy, error) {
	if s.Threads == nil || !s.Threads.Controls() || s.Cron == nil {
		return selfupdate.Busy{}, errors.New("the services are not up")
	}
	return selfupdate.Busy{
		Generating:   len(s.Threads.BusyIDs()),
		CronSoon:     s.Cron.DueSoon(selfupdate.CronMargin),
		HerdrWorking: s.herdrGoWorking(),
	}, nil
}

// selfUpdater is updatehost.Service.Self: the updater Go runs, if any.
func (s *Server) selfUpdater() updatehost.SelfUpdater {
	if u := s.su.upd.Load(); u != nil {
		return u
	}
	return nil
}

// selfUpdateStop is the updater's stop, at shutdown.
func (s *Server) selfUpdateStop() {
	if u := s.su.upd.Load(); u != nil {
		u.Stop()
	}
}
