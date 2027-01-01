// Package server is the Go server's front door: it owns the public port,
// answers the route groups ported to Go (see Registry) and proxies the rest
// to the Node server it runs as a child.
package server

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/yetone/alma/server-go/internal/archiver"
	"github.com/yetone/alma/server-go/internal/compaction"
	"github.com/yetone/alma/server-go/internal/computeruse"
	"github.com/yetone/alma/server-go/internal/debugsrv"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/originguard"
	"github.com/yetone/alma/server-go/internal/speechtext"
	"github.com/yetone/alma/server-go/internal/tts"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/acphost"
	"github.com/yetone/alma/server-go/internal/acproutes"
	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/activity"
	"github.com/yetone/alma/server-go/internal/activity/recorder"
	"github.com/yetone/alma/server-go/internal/afterturn"
	"github.com/yetone/alma/server-go/internal/agentplugins"
	"github.com/yetone/alma/server-go/internal/agents"
	"github.com/yetone/alma/server-go/internal/attachments"
	"github.com/yetone/alma/server-go/internal/authbase"
	"github.com/yetone/alma/server-go/internal/board"
	"github.com/yetone/alma/server-go/internal/botlane"
	"github.com/yetone/alma/server-go/internal/bots"
	"github.com/yetone/alma/server-go/internal/browserrelay"
	"github.com/yetone/alma/server-go/internal/bun"
	"github.com/yetone/alma/server-go/internal/capturehost"
	"github.com/yetone/alma/server-go/internal/cards"
	"github.com/yetone/alma/server-go/internal/channels"
	"github.com/yetone/alma/server-go/internal/chanops"
	"github.com/yetone/alma/server-go/internal/chatsend"
	"github.com/yetone/alma/server-go/internal/chromelive"
	"github.com/yetone/alma/server-go/internal/chromerelay"
	"github.com/yetone/alma/server-go/internal/claudesub"
	"github.com/yetone/alma/server-go/internal/cloudstt"
	"github.com/yetone/alma/server-go/internal/cloudsync"
	"github.com/yetone/alma/server-go/internal/completions"
	"github.com/yetone/alma/server-go/internal/copilot"
	"github.com/yetone/alma/server-go/internal/cron"
	"github.com/yetone/alma/server-go/internal/cronops"
	"github.com/yetone/alma/server-go/internal/crystal"
	"github.com/yetone/alma/server-go/internal/customthemes"
	"github.com/yetone/alma/server-go/internal/dataexport"
	"github.com/yetone/alma/server-go/internal/dataimport"
	"github.com/yetone/alma/server-go/internal/datastorage"
	"github.com/yetone/alma/server-go/internal/dictation"
	"github.com/yetone/alma/server-go/internal/dingtalk"
	"github.com/yetone/alma/server-go/internal/discord"
	"github.com/yetone/alma/server-go/internal/discordbridge"
	"github.com/yetone/alma/server-go/internal/email"
	"github.com/yetone/alma/server-go/internal/embeddings"
	"github.com/yetone/alma/server-go/internal/feishu"
	"github.com/yetone/alma/server-go/internal/feishubridge"
	"github.com/yetone/alma/server-go/internal/fsbrowse"
	"github.com/yetone/alma/server-go/internal/gallery"
	"github.com/yetone/alma/server-go/internal/genreg"
	"github.com/yetone/alma/server-go/internal/genui"
	"github.com/yetone/alma/server-go/internal/ghstatus"
	"github.com/yetone/alma/server-go/internal/groups"
	"github.com/yetone/alma/server-go/internal/handoff"
	"github.com/yetone/alma/server-go/internal/health"
	"github.com/yetone/alma/server-go/internal/heartbeat"
	"github.com/yetone/alma/server-go/internal/herdr"
	"github.com/yetone/alma/server-go/internal/herdrremote"
	"github.com/yetone/alma/server-go/internal/herdrsock"
	"github.com/yetone/alma/server-go/internal/hooks"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/iabchrome"
	"github.com/yetone/alma/server-go/internal/iabhost"
	"github.com/yetone/alma/server-go/internal/iabstate"
	"github.com/yetone/alma/server-go/internal/idempotent"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lead"
	"github.com/yetone/alma/server-go/internal/legion"
	"github.com/yetone/alma/server-go/internal/livetranslate"
	"github.com/yetone/alma/server-go/internal/llmproxy"
	"github.com/yetone/alma/server-go/internal/llmsession"
	"github.com/yetone/alma/server-go/internal/localembed"
	"github.com/yetone/alma/server-go/internal/mcpclient"
	"github.com/yetone/alma/server-go/internal/mcpmarketplace"
	"github.com/yetone/alma/server-go/internal/mcpoauth"
	"github.com/yetone/alma/server-go/internal/mcpservers"
	"github.com/yetone/alma/server-go/internal/memories"
	"github.com/yetone/alma/server-go/internal/mobilepush"
	"github.com/yetone/alma/server-go/internal/mobilerelay"
	"github.com/yetone/alma/server-go/internal/modelcaps"
	"github.com/yetone/alma/server-go/internal/mood"
	"github.com/yetone/alma/server-go/internal/msgindex"
	"github.com/yetone/alma/server-go/internal/nativepower"
	"github.com/yetone/alma/server-go/internal/nettunnel"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/nodechild"
	"github.com/yetone/alma/server-go/internal/ownports"
	"github.com/yetone/alma/server-go/internal/people"
	"github.com/yetone/alma/server-go/internal/persona"
	"github.com/yetone/alma/server-go/internal/personal"
	"github.com/yetone/alma/server-go/internal/pip"
	"github.com/yetone/alma/server-go/internal/plan"
	"github.com/yetone/alma/server-go/internal/planmode"
	"github.com/yetone/alma/server-go/internal/pluginchannels"
	"github.com/yetone/alma/server-go/internal/plugins"
	"github.com/yetone/alma/server-go/internal/pluginspath"
	"github.com/yetone/alma/server-go/internal/poppy"
	"github.com/yetone/alma/server-go/internal/presentations"
	"github.com/yetone/alma/server-go/internal/promptapps"
	"github.com/yetone/alma/server-go/internal/promptopt"
	"github.com/yetone/alma/server-go/internal/prompts"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/quotas"
	"github.com/yetone/alma/server-go/internal/proxy"
	"github.com/yetone/alma/server-go/internal/ptchost"
	"github.com/yetone/alma/server-go/internal/ptcstats"
	"github.com/yetone/alma/server-go/internal/raftbridge"
	"github.com/yetone/alma/server-go/internal/rearview"
	"github.com/yetone/alma/server-go/internal/refs"
	"github.com/yetone/alma/server-go/internal/remotehosts"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/rtkstats"
	"github.com/yetone/alma/server-go/internal/schema"
	"github.com/yetone/alma/server-go/internal/screenlive"
	"github.com/yetone/alma/server-go/internal/secrets"
	"github.com/yetone/alma/server-go/internal/settings"
	"github.com/yetone/alma/server-go/internal/sidechat"
	"github.com/yetone/alma/server-go/internal/simulators"
	"github.com/yetone/alma/server-go/internal/skills"
	"github.com/yetone/alma/server-go/internal/skillspath"
	"github.com/yetone/alma/server-go/internal/smallws"
	"github.com/yetone/alma/server-go/internal/smartclassify"
	"github.com/yetone/alma/server-go/internal/soulgrow"
	"github.com/yetone/alma/server-go/internal/startup"
	"github.com/yetone/alma/server-go/internal/store"
	"github.com/yetone/alma/server-go/internal/subagentprompt"
	"github.com/yetone/alma/server-go/internal/support"
	"github.com/yetone/alma/server-go/internal/swarm"
	"github.com/yetone/alma/server-go/internal/sysproxy"
	"github.com/yetone/alma/server-go/internal/system"
	"github.com/yetone/alma/server-go/internal/taskresolve"
	"github.com/yetone/alma/server-go/internal/tasks"
	"github.com/yetone/alma/server-go/internal/team"
	"github.com/yetone/alma/server-go/internal/teamhost"
	"github.com/yetone/alma/server-go/internal/teammember"
	"github.com/yetone/alma/server-go/internal/teamws"
	"github.com/yetone/alma/server-go/internal/telegram"
	"github.com/yetone/alma/server-go/internal/telegrambridge"
	"github.com/yetone/alma/server-go/internal/terminal"
	"github.com/yetone/alma/server-go/internal/testworkspaceroute"
	"github.com/yetone/alma/server-go/internal/themes"
	"github.com/yetone/alma/server-go/internal/threadbriefs"
	"github.com/yetone/alma/server-go/internal/threadlabels"
	"github.com/yetone/alma/server-go/internal/threads"
	"github.com/yetone/alma/server-go/internal/threadshttp"
	"github.com/yetone/alma/server-go/internal/todos"
	"github.com/yetone/alma/server-go/internal/toolanalysis"
	"github.com/yetone/alma/server-go/internal/toolapproval"
	"github.com/yetone/alma/server-go/internal/toolcookies"
	"github.com/yetone/alma/server-go/internal/toolgen"
	"github.com/yetone/alma/server-go/internal/toolgroupsummary"
	"github.com/yetone/alma/server-go/internal/toolmodel"
	"github.com/yetone/alma/server-go/internal/turnkeys"
	"github.com/yetone/alma/server-go/internal/turnprep"
	"github.com/yetone/alma/server-go/internal/turnprompt"
	"github.com/yetone/alma/server-go/internal/turnrefs"
	"github.com/yetone/alma/server-go/internal/turns"
	"github.com/yetone/alma/server-go/internal/turntools"
	"github.com/yetone/alma/server-go/internal/updatehost"
	"github.com/yetone/alma/server-go/internal/usage"
	"github.com/yetone/alma/server-go/internal/userquestion"
	"github.com/yetone/alma/server-go/internal/vitals"
	"github.com/yetone/alma/server-go/internal/voicesend"
	"github.com/yetone/alma/server-go/internal/webhooks"
	"github.com/yetone/alma/server-go/internal/weixin"
	"github.com/yetone/alma/server-go/internal/weixinbridge"
	"github.com/yetone/alma/server-go/internal/whisper"
	"github.com/yetone/alma/server-go/internal/workspaces"
	"github.com/yetone/alma/server-go/internal/worktrunk"
	"github.com/yetone/alma/server-go/internal/wshub"
)

// Config is what the server needs to run.
type Config struct {
	PublicPort   int    // the port this server listens on
	Routes       string // ALMA_GO_ROUTES (router.ParseGroups)
	DataDir      string // where chat_threads.db lives
	Daemon       bool   // true when running as a background OS daemon (ALMA_DAEMON=1 / --daemon)
	ExecPath     string // resolved executable path, for daemon upgrade detection
	BuildVersion string // Go binary version stamped via -ldflags -X main.buildVersion
	Child        nodechild.Config
}

// Server is the running Go server.
type Server struct {
	cfg      Config
	Registry *router.Registry
	Child    *nodechild.Supervisor
	Proxy    *proxy.Proxy
	Bridge   *nodebridge.Client
	Secret   string

	nodeWakes *wakeRing // G342: what woke Node, for the app's analytics

	// localEmbed runs the local embedding models Go can run (G263).
	localEmbed *localembed.Runner
	// sysProxy reads the system proxy settings (G359).
	sysProxy   *sysproxy.Resolver
	embedSleep func(time.Duration) // G264's pause between batches; nil: real

	Settings  *settings.Service
	Archive   *archiver.Service
	UsageMig  *usage.Migrator
	MemSleep  *memories.Sleep  // B76
	Plugins   *plugins.Service // B94
	Health    *health.Service
	soulGrow  *soulgrow.Service
	smartAlma *smartclassify.Service
	SettingsW *wshub.Channel
	SmallWS   *smallws.Hubs // G9: /ws/memory, /ws/skills, /ws/mcp-resources, /ws/debug-sse (nil: Node's)
	Threads   *threads.Service
	// acpRow is the message_updated row of an ACP tool part Go stored (G279).
	acpRow        func(context.Context, string) *jsonx.Object
	Providers     *providers.Service
	Caps          *modelcaps.Catalog
	MCP           *mcpclient.Manager // nil while Node owns the MCP connections
	Poppy         *poppy.Service
	Skills        *skills.Service
	Cron          *cron.Service                   // nil while Node runs its own CronService
	Heartbeat     *heartbeat.Service              // nil while Node runs its own heartbeat timer
	Email         *email.Manager                  // nil while Node runs the IMAP runners
	Terminal      *terminal.Manager               // nil while Node owns the terminal sessions
	Capture       *capturehost.Service            // G23: handed to each ready Node child
	ClaudeSub     *claudesub.Service              // nil while Node owns the Claude subscription tokens
	Copilot       *copilot.Service                // nil while Node owns the Copilot accounts
	ACP           *acphost.Host                   // nil while Node owns the ACP agents (B102)
	Relay         *mobilerelay.Runtime            // nil while Node owns the mobile relay connection
	RelaySync     *mobilerelay.Syncer             // G37: the relay settings applied in Go; nil while Node computes them
	RelayRenew    *mobilerelay.Renewer            // keeps the Alma account's relay sign-in alive (relay.go)
	Push          *mobilepush.Sender              // G37b: the phone pushes Go sends (push.go); nil while they are Node's
	RelayOAuth    *mobilerelay.OAuth              // the relay sign-in flow (B80); nil while Node owns it
	TeamHost      *teamhost.Runtime               // nil while Node owns the team listener and relay
	Telegram      *telegram.Runtime               // the Telegram wire, poll and settings routes (B19)
	TelegramBrain *telegrambridge.Service         // the Telegram bot's MessageBridge, unless ALMA_NODE_TELEGRAM=1
	Discord       *discord.Runtime                // the Discord gateway shards and REST wire (B20)
	DiscordBrain  *discordbridge.Service          // the Discord bot's DiscordBridge, unless ALMA_NODE_DISCORD=1
	FeishuBrain   *feishubridge.Service           // the Feishu / Lark bot's FeishuBridge, unless ALMA_NODE_FEISHU=1
	WeixinBrain   *weixinbridge.Service           // the WeChat bot's WeixinBridge, unless ALMA_NODE_WEIXIN=1
	Raft          *raftbridge.Service             // the raft.build agent's RaftBridge (G284), unless ALMA_NODE_RAFT_BOT=1
	PluginChats   *pluginchannels.Service         // chats that plugins carry in (#382)
	Dingtalk      *dingtalk.Service               // the DingTalk robot (yetone/alma-releases#960): Go's alone
	Crystal       *crystal.Service                // 结晶 routes and turn-end extractor (B21)
	Briefs        *threadbriefs.Service           // the brief pipeline (B85)
	Activity      *activity.Service               // the activity-recorder routes (B34, B87a)
	Personal      *personal.Service               // the personal agent: state.json, its routes and turn hooks (B86)
	Bots          *bots.Orchestrator              // multi-bot personal agents, Bot Rooms, Goal Blackboards, group memberships
	turnBots      turnBotMap                      // active bot identity bound to an in-flight thread turn
	lanes         botlane.Set                     // the bot rooms' hidden lane threads, which no client hears of
	sideChats     botlane.Set                     // the chats beside coding agents' sessions, which no client lists (sidechat)
	Webhooks      *webhooks.Service               // outside events that start the personal agent's work: /api/webhooks, /hooks/<name>
	Refs          *refs.Service                   // references; the scratch tray's clock runs here (B21)
	Workspaces    *workspaces.Service             // the turn's project card (go-bridge turnproject)
	turnTools     *turnkeys.Service               // the turn's tool keys and catalog (go-bridge turntools)
	prepHeads     turnprep.Heads                  // G7a: turn_prompt answers waiting for their turn_tools guide
	prepReqs      turnprep.Requests               // G7c: Go's builds of the request waiting for their turn_run
	savedUsers    savedUsers                      // G7 4.3 step 3 part 3: the user rows Go saved, until their turn_prompt
	entered       enteredSends                    // G7 part 6c(b): the sends Go's entry took, until their turn_prompt
	interactive   interactiveSettings             // G27 slice 2: the last interactive turn's settings (inherit.go)
	threadSends   sendsInFlight                   // G27 slice 5: threadSendsInFlight (threadsend.go)
	schedMu       sync.Mutex                      // G49: guards sched
	sched         *schedTimer                     // G49: Go's scheduled-send timer while Node is idle (g49_schedsend.go)
	loopMu        sync.Mutex                      // G50: guards loops
	loops         *loopTimer                      // G50: Go's loop timer while Node is idle (g50_loops.go)
	loopOwner     atomic.Int32                    // G208: who holds the loops (g208_loopsown.go)
	schedOwner    atomic.Int32                    // G209: who holds the scheduled sends (g209_schedown.go)
	parkCtx       atomic.Pointer[context.Context] // G239: Run's context, for what a park starts again
	hbOwner       atomic.Int32                    // G211: who holds the heartbeat (g211_heartown.go)
	activityNow   func() time.Time                // G212: the digest's clock (tests; nil = time.Now)
	Bun           *bun.Sandbox                    // the bun executions started through /api/bun/execute (B33)
	Chrome        *chromerelay.Hub                // the Chrome extension's socket and token (B37); nil while Node owns them
	ChromeLive    *chromelive.Service             // the Remote Browser's /ws/chrome (G198); nil while Node serves it
	SimLive       *simulators.Live                // the Simulator screen's /ws/simulator/<iOS udid> (G199); nil while Node serves it
	ScreenLive    *screenlive.Sockets             // the phone's Screen tab, /ws/screen (G201e2); nil while Node serves it
	Questions     *userquestion.Dispatcher        // the AskUserQuestion cards; nil while Node holds them
	Approvals     *toolapproval.Dispatcher        // the tool approval cards and grants; nil while Node holds them
	Iab           *iabhost.Hub                    // the native app's in-app browser host (B66); nil while Node owns it
	browser       *iabchrome.Browser              // the server's own browser (server_browser.go); nil: none
	TeamWS        *teamws.Hub                     // /ws/team while Node is idle (G23)
	termWS        *terminal.WS
	herdrRem      *herdrremote.Service // /api/herdr-remote/ (its HTTP route is in the registry; the socket is matched below)
	herdrSvc      *herdr.Service       // /api/herdr/ file routes, and /ws/herdr while Node is idle (G57)
	quotasSvc     *quotas.Service      // /api/quotas/* and local coding-agent quota snapshots for Herdr failover
	Cards         *cards.Service       // shareable artifact cards (/api/cards/*)
	herdrRT       *herdr.Runtime       // G136: herdr on Go (ALMA_GO_HERDR=1)
	su            selfUpdateState      // G182: the self-updater in Go
	swarms        *swarm.Service       // G158: swarms on Go (with herdr)
	leads         *lead.Service        // G159: leads on Go (with herdr)
	legion        *legion.Service      // G160: legion on Go (with leads)

	// G162: boards on Go (with herdr).
	boards             *board.Service
	cuDriver           *computeruse.Driver       // G147: herdr open-url's windows, from the screen helper
	pipStack           *pip.Service              // G164: the PiP stack (nil: Node's)
	pipCU              *recorder.CUDaemon        // G164: the PiP pump's daemon client
	screenLiveSt       screenLiveState           // G201e2: the Go screen's lanes and daemon
	remoteFS           *remotehosts.Daemons      // Go's own remote daemons, for a Go turn's file tools in a remote workspace
	goTurns            bool                      // Go streams chat turns (turnsChildEnv)
	turns              *turns.Runner             // main chat turn runner (live stream snapshot overlay)
	subagents          *turns.Runner             // runs built-in subagent loops (turns.SubagentRunPath); nil while Node does
	compactor          *turns.Runner             // the manual compact route's compactContext (turns.CompactManualPath); nil while Node does
	stopGate           *turns.Runner             // lifecycle C: Node's stop gate (turns.StopGatePath); nil while Node holds the finalize window
	taskSweep          sync.Mutex                // G29: held while Go settles tasks.json before Node may start
	taskMirror         *tasks.Mirror             // taskManager's records, pushed by Node (tasks.MirrorPath); read once Ready
	analysis           *toolanalysis.Bridge      // the turns' auto tool selection (toolanalysis.NodeBridgePath)
	titles             *threadshttp.Service      // go-bridge(title): threadshttp.TitleSchedulePath
	botThreads         *threadshttp.Service      // initBots: reviveBotDM
	botNewChatMu       sync.Mutex                // newBotChat: one at a time
	afterTurn          *afterturn.Service        // G5c: a Go turn's after-turn pipelines
	toolGroupSummaries *toolgroupsummary.Service // persisted human-readable step summaries (Alma + Herdr)
	slugs              *threadshttp.Service      // turn begin S1: threadshttp.SlugPath
	snapshots          bool                      // turn begin S2: threadshttp.SnapshotPath
	worktrees          *threadshttp.Service      // turn begin S3: threadshttp.WorktreePath
	goals              *threadshttp.Service      // go-bridge(goal): threadshttp.GoalNodePath
	imageGen           *threadshttp.Service      // go-bridge(imagegen): threadshttp.ImageGenPath
	memories           *memories.Service         // the turns' memory retrieval too (memories.RetrievalPath)

	NativePower *nativepower.Service // G23: the power feed kept while Node was idle

	// go-bridge(compactpersist): threadshttp.CompactPersistPath
	compactPersist *threadshttp.Service
	activator      *threadshttp.Service // G23: the thread activated while Node was idle
	trash          *threadshttp.Service // G23: Recently Deleted's 30-day sweep

	dbMu sync.Mutex
	db   *sql.DB

	// RearviewLedger is the rearview ledger Go owns; nil while Node owns it
	// (go-bridge(rearview ledger)).
	RearviewLedger *rearview.Ledger

	// nodeEnv is the environment Node was started with (G7 step 4.2b).
	nodeEnv []string
	// nodeScript is the Node child's entry script (6c(b) group 2: its
	// __dirname).
	nodeScript string
	// nodeBin is the Node child's binary (G28a).
	nodeBin string
	// G28b: the background shells' resume while Node is idle (g28_bgresume.go).
	bgResume   bgResumes
	bgResumeOn bool
	// A limit's turn continues when the limit lifts (limitresume.go).
	limitResume *limitResume

	// early: G18d, Go serves without waiting for Node (ready.go).
	early   atomic.Bool
	earlyMu sync.Mutex
	earlyCh chan struct{}
	// nodeReadyOnce: true once the Node child has answered healthy at least
	// once, so /api/health stays 200 across a subsequent Node restart (G18)
	// without falsely reporting 200 during initial startup before Go's
	// startup steps finish (s.early) or Node finishes booting.
	nodeReadyOnce atomic.Bool
	// earlyWhy (G371): why early stayed off, a fixed phrase for the boot
	// wake ("schema left: <step>", "steps off", ...); set before lazyBoot.
	earlyWhy string
	// bootPending (G273): Run has not finished lazyBoot, so a route of a
	// service the boot may still attach in Go waits for it (lazyRoute).
	bootPending atomic.Bool
	// activityOwed (G23): an idle answer stood in for a route that runs
	// ensureActivityServices() in Node (GET /api/activity-recorder/config),
	// so Node's store exists from then on; later state reads ensure it.
	activityOwed atomic.Bool
	// teamWatcher (G226): the member socket G47 holds while Node is idle.
	teamWatcher atomic.Pointer[teammember.Watcher]
	// herdrCoreOwned (herdr P1c): Go ran the boot's Herdr Core autostart
	// (g23_herdrwatch.go), so a woken Node does not run it again.
	herdrCoreOwned atomic.Bool
	// actRec (G23) is the recorder Go stands in for once built.
	actRec recorderShadow
	// recGo (G24) is the recorder Go runs (g24_recorder.go).
	recGo goRec
	// macNotify (G38b) is the Mac notification watcher Go runs.
	macNotify macNotify
	// plugHost (G23) is the plugin host Go stands in for while Node is idle.
	plugHost  pluginHostShadow
	plugLists *pluginListCache // G46b
	// lazyResets counts the generations the startup steps reset, which
	// Node's resume pass picks up (G19: a reason to start Node at boot).
	lazyResets int
	// needs is G206's tally of what a running Node is still used for.
	needs      needTally
	park       parkState       // G245: when Node was last used, for the parker
	bootResets []startup.Reset // G51: those threads, for Go's recovery pass
	recov      recoveryState   // G51
	appReady   appReadyState   // G52
}

// NewSecret returns a random per-launch bridge secret.
func NewSecret() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// New wires the server. cfg.Child.Env must already carry ALMA_PORT; New
// adds ALMA_GO_BRIDGE_SECRET.
func New(cfg Config) *Server {
	s := &Server{cfg: cfg, Secret: NewSecret()}
	ownports.Add(cfg.PublicPort)
	cfg.Child.Env = append(cfg.Child.Env, "ALMA_GO_BRIDGE_SECRET="+s.Secret)
	s.Registry = router.New(cfg.Routes)
	cfg.Child.Env = mcpChildEnv(cfg.Child.Env, s.Registry, cfg.PublicPort)
	cfg.Child.Env = cronChildEnv(cfg.Child.Env, s.Registry, cfg.PublicPort)
	cfg.Child.Env = syncChildEnv(cfg.Child.Env, s.Registry, cfg.PublicPort) // G8
	cfg.Child.Env = authChildEnv(cfg.Child.Env, s.Registry, cfg.PublicPort)
	cfg.Child.Env = relayChildEnv(cfg.Child.Env, s.Registry, cfg.PublicPort)
	cfg.Child.Env = teamChildEnv(cfg.Child.Env, s.Registry, cfg.PublicPort)
	cfg.Child.Env = telegramChildEnv(cfg.Child.Env, s.Registry, cfg.PublicPort)
	cfg.Child.Env = discordChildEnv(cfg.Child.Env, s.Registry, cfg.PublicPort)
	cfg.Child.Env = feishuChildEnv(cfg.Child.Env, s.Registry, cfg.PublicPort)
	cfg.Child.Env = weixinChildEnv(cfg.Child.Env, s.Registry, cfg.PublicPort)
	cfg.Child.Env = raftChildEnv(cfg.Child.Env, s.Registry)
	cfg.Child.Env = crystalChildEnv(cfg.Child.Env, s.Registry, cfg.PublicPort)
	cfg.Child.Env = refsChildEnv(cfg.Child.Env, s.Registry, cfg.PublicPort)
	cfg.Child.Env = rearviewChildEnv(cfg.Child.Env, s.Registry, cfg.PublicPort)
	cfg.Child.Env = chromeRelayChildEnv(cfg.Child.Env, s.Registry, cfg.PublicPort)
	cfg.Child.Env = urlChildEnv(cfg.Child.Env, s.Registry, iabhost.Group, "ALMA_GO_IAB_HOST_URL", cfg.PublicPort)    // B66
	cfg.Child.Env = urlChildEnv(cfg.Child.Env, s.Registry, threadbriefs.Group, "ALMA_GO_BRIEFS_URL", cfg.PublicPort) // B85
	cfg.Child.Env = urlChildEnv(cfg.Child.Env, s.Registry, activity.Group, "ALMA_GO_ACTIVITY_URL", cfg.PublicPort)   // B87a
	if s.Registry.Enabled(pip.Group) {                                                                               // G164: the PiP stack is Go's
		cfg.Child.Env = append(cfg.Child.Env, pipGoKey+"=1")
	}

	cfg.Child.Env = serverBrowserChildEnv(cfg.Child.Env, serverBrowserOn(s.Registry, cfg.Child.Env))

	// G24: the activity recorder is Go's on a lazy native launch.
	s.recGo.on = recorderInGo(s.Registry, cfg.Child.Env)
	cfg.Child.Env = recorderChildEnv(cfg.Child.Env, s.recGo.on)
	// G38b: the desktop notification watcher is Go's on macOS and Linux.
	cfg.Child.Env = macNotifyChildEnv(cfg.Child.Env, macNotifyGoOn(s.Registry))
	cfg.Child.Env = urlChildEnv(cfg.Child.Env, s.Registry, personal.Group, "ALMA_GO_PERSONAL_URL", cfg.PublicPort) // B86b
	cfg.Child.Env = urlChildEnv(cfg.Child.Env, s.Registry, userquestion.Group, "ALMA_GO_QUESTIONS_URL", cfg.PublicPort)
	cfg.Child.Env = urlChildEnv(cfg.Child.Env, s.Registry, toolapproval.Group, "ALMA_GO_TOOL_APPROVAL_URL", cfg.PublicPort)
	if threadshttp.TitleEnabled() { // ALMA_NODE_TITLE=1 keeps titles in Node
		cfg.Child.Env = urlChildEnv(cfg.Child.Env, s.Registry, threadshttp.GroupTitle, threadshttp.TitleEnv, cfg.PublicPort)
	} else {
		cfg.Child.Env = urlChildEnv(cfg.Child.Env, router.New("off"), threadshttp.GroupTitle, threadshttp.TitleEnv, cfg.PublicPort)
	}
	if threadshttp.SlugEnabled() { // ALMA_NODE_GEN_SLUG=1 keeps the slug in Node
		cfg.Child.Env = urlChildEnv(cfg.Child.Env, s.Registry, threadshttp.GroupSlug, threadshttp.SlugEnv, cfg.PublicPort)
	} else {
		cfg.Child.Env = urlChildEnv(cfg.Child.Env, router.New("off"), threadshttp.GroupSlug, threadshttp.SlugEnv, cfg.PublicPort)
	}
	if threadshttp.SnapshotEnabled() { // ALMA_NODE_GEN_SNAPSHOT=1 keeps the snapshot in Node
		cfg.Child.Env = urlChildEnv(cfg.Child.Env, s.Registry, threadshttp.GroupSnapshot, threadshttp.SnapshotEnv, cfg.PublicPort)
	} else {
		cfg.Child.Env = urlChildEnv(cfg.Child.Env, router.New("off"), threadshttp.GroupSnapshot, threadshttp.SnapshotEnv, cfg.PublicPort)
	}
	if threadshttp.WorktreeEnabled() { // ALMA_NODE_GEN_WORKTREE=1 keeps the auto worktree in Node
		cfg.Child.Env = urlChildEnv(cfg.Child.Env, s.Registry, threadshttp.GroupWorktree, threadshttp.WorktreeEnv, cfg.PublicPort)
	} else {
		cfg.Child.Env = urlChildEnv(cfg.Child.Env, router.New("off"), threadshttp.GroupWorktree, threadshttp.WorktreeEnv, cfg.PublicPort)
	}
	if threadshttp.GoalEnabled() { // ALMA_NODE_GOAL=1 keeps the goal evaluation in Node
		cfg.Child.Env = urlChildEnv(cfg.Child.Env, s.Registry, threadshttp.GroupGoal, threadshttp.GoalEnv, cfg.PublicPort)
	} else {
		cfg.Child.Env = urlChildEnv(cfg.Child.Env, router.New("off"), threadshttp.GroupGoal, threadshttp.GoalEnv, cfg.PublicPort)
	}
	if refs.RecipesEnabled() { // ALMA_NODE_RECIPES=1 keeps the recipe table in Node
		cfg.Child.Env = urlChildEnv(cfg.Child.Env, s.Registry, refs.Group, refs.RecipesEnv, cfg.PublicPort)
	} else {
		cfg.Child.Env = urlChildEnv(cfg.Child.Env, router.New("off"), refs.Group, refs.RecipesEnv, cfg.PublicPort)
	}
	if threadshttp.ImageGenEnabled() { // ALMA_NODE_IMAGE_GEN=1 keeps image generation in Node
		cfg.Child.Env = urlChildEnv(cfg.Child.Env, s.Registry, threadshttp.GroupImageGen, threadshttp.ImageGenEnv, cfg.PublicPort)
	} else {
		cfg.Child.Env = urlChildEnv(cfg.Child.Env, router.New("off"), threadshttp.GroupImageGen, threadshttp.ImageGenEnv, cfg.PublicPort)
	}
	if !toolapproval.Enabled(true) { // ALMA_NODE_TOOL_APPROVAL=1
		cfg.Child.Env = urlChildEnv(cfg.Child.Env, router.New("off"), toolapproval.Group, "ALMA_GO_TOOL_APPROVAL_URL", cfg.PublicPort)
	}
	cfg.Child.Env = archiveChildEnv(cfg.Child.Env, s.Registry, cfg.PublicPort)                                // B54
	cfg.Child.Env = groupChildEnv(cfg.Child.Env, s.Registry, usage.MigrationGroup, "ALMA_GO_USAGE_MIGRATION") // B55
	cfg.Child.Env = groupChildEnv(cfg.Child.Env, s.Registry, memories.Group, "ALMA_GO_MEMORY_SLEEP")          // B76
	cfg.Child.Env = groupChildEnv(cfg.Child.Env, s.Registry, plugins.Group, "ALMA_GO_PLUGIN_UPDATES")         // B94
	// Auto-archive inactive chats: Go sweeps, Node's ThreadAutoArchiver idles.
	cfg.Child.Env = groupChildEnv(cfg.Child.Env, s.Registry, threadshttp.Group, threadshttp.AutoArchiveEnv)
	if threadshttp.WorktreeCleanupInGo() { // G336: Go sweeps finished worktrees, Node's WorktreeAutoCleaner idles
		cfg.Child.Env = groupChildEnv(cfg.Child.Env, s.Registry, threadshttp.Group, threadshttp.WorktreeCleanupEnv)
	}
	cfg.Child.Env = groupChildEnv(cfg.Child.Env, gatewayLimitsRegistry(s.Registry), providers.Group, providers.GatewayLimitsEnv) // G19b
	cfg.Child.Env = groupChildEnv(cfg.Child.Env, s.Registry, threads.Group, "ALMA_GO_DB_READS")                                  // Node's page cache shrinks
	cfg.Child.Env, s.goTurns = turnsChildEnv(cfg.Child.Env, s.Registry)
	cfg.Child.Env = threadshttp.UserSaveChildEnv(cfg.Child.Env, s.goTurns) // S4a
	cfg.Child.Env = turns.TurnContextsChildEnv(cfg.Child.Env, s.goTurns)   // request build R1
	// request build R2: Go's runner works out a Go turn's maxOutputTokens.
	cfg.Child.Env = turns.MaxOutputTokensInRunnerChildEnv(cfg.Child.Env, s.goTurns)
	// request build R3: Go's runner works out a Go turn's provider options and effort.
	cfg.Child.Env = turns.ProviderOptionsInRunnerChildEnv(cfg.Child.Env, s.goTurns)
	cfg.Child.Env = turns.HistoryInRunnerChildEnv(cfg.Child.Env, s.goTurns)
	// request build R5: Go's runner completes a Go turn's system prompt (its tail).
	cfg.Child.Env = turns.SystemPromptInRunnerChildEnv(cfg.Child.Env, s.goTurns)
	// request build R7a: Go's runner compacts a Go turn's history before the send.
	cfg.Child.Env = turns.PresendCompactInRunnerChildEnv(cfg.Child.Env, s.goTurns)
	// request build R7b1: a Go turn's pre-turn analyses are asked of Go in one frame.
	cfg.Child.Env = threads.TurnAnalysesChildEnv(cfg.Child.Env, s.goTurns)
	// request build R7b2: a Go turn's tool catalog and keys are asked of Go in one frame.
	cfg.Child.Env = turnkeys.FrameChildEnv(cfg.Child.Env, s.goTurns)
	// request build R7b3: a Go turn's prompt body is asked of Go in one frame.
	cfg.Child.Env = threads.TurnPromptChildEnv(cfg.Child.Env, s.goTurns)
	// request build R7b4: a Go turn's snapshot, title and rearview calls go as frames.
	cfg.Child.Env = threads.GoCallChildEnv(cfg.Child.Env, s.goTurns)
	cfg.Child.Env = turns.AttemptCompletionInRunnerChildEnv(cfg.Child.Env, s.goTurns)
	cfg.Child.Env = acpChildEnv(cfg.Child.Env, s.Registry, s.goTurns, cfg.PublicPort) // B102
	cfg.Child.Env = subagentChildEnv(cfg.Child.Env, s.goTurns, cfg.PublicPort)
	cfg.Child.Env = shellsChildEnv(cfg.Child.Env, s.goTurns, cfg.PublicPort)
	cfg.Child.Env = turns.CompactManualChildEnv(cfg.Child.Env, s.goTurns, "http://127.0.0.1:"+strconv.Itoa(cfg.PublicPort)) // C6
	cfg.Child.Env = turns.StopGateChildEnv(cfg.Child.Env, s.goTurns, "http://127.0.0.1:"+strconv.Itoa(cfg.PublicPort))      // lifecycle C
	cfg.Child.Env = tasksChildEnv(cfg.Child.Env, cfg.PublicPort)
	cfg.Child.Env = toolanalysis.ChildEnv(cfg.Child.Env, "http://127.0.0.1:"+strconv.Itoa(cfg.PublicPort))
	cfg.Child.Env = toolanalysis.SkillChildEnv(cfg.Child.Env, "http://127.0.0.1:"+strconv.Itoa(cfg.PublicPort))
	cfg.Child.Env = persona.ChildEnv(cfg.Child.Env, "http://127.0.0.1:"+strconv.Itoa(cfg.PublicPort))
	cfg.Child.Env = mood.ChildEnv(cfg.Child.Env, "http://127.0.0.1:"+strconv.Itoa(cfg.PublicPort))
	cfg.Child.Env = turnprompt.ChildEnv(cfg.Child.Env, "http://127.0.0.1:"+strconv.Itoa(cfg.PublicPort))
	cfg.Child.Env = turnprompt.GuideChildEnv(cfg.Child.Env, "http://127.0.0.1:"+strconv.Itoa(cfg.PublicPort))
	cfg.Child.Env = turnprompt.ChannelChildEnv(cfg.Child.Env, "http://127.0.0.1:"+strconv.Itoa(cfg.PublicPort))
	cfg.Child.Env = turns.ProviderOptionsChildEnv(cfg.Child.Env, "http://127.0.0.1:"+strconv.Itoa(cfg.PublicPort))
	cfg.Child.Env = turns.MaxOutputTokensChildEnv(cfg.Child.Env, "http://127.0.0.1:"+strconv.Itoa(cfg.PublicPort))
	cfg.Child.Env = turns.AttemptCompletionChildEnv(cfg.Child.Env, "http://127.0.0.1:"+strconv.Itoa(cfg.PublicPort))
	cfg.Child.Env = turns.HistoryChildEnv(cfg.Child.Env, "http://127.0.0.1:"+strconv.Itoa(cfg.PublicPort))
	cfg.Child.Env = turns.HummingbirdChildEnv(cfg.Child.Env, "http://127.0.0.1:"+strconv.Itoa(cfg.PublicPort))
	cfg.Child.Env = turns.CompactDecideChildEnv(cfg.Child.Env, "http://127.0.0.1:"+strconv.Itoa(cfg.PublicPort))
	cfg.Child.Env = turns.ThinkingLedgerChildEnv(cfg.Child.Env, s.goTurns, "http://127.0.0.1:"+strconv.Itoa(cfg.PublicPort)) // G4a
	cfg.Child.Env = threadshttp.CompactPersistChildEnv(cfg.Child.Env, "http://127.0.0.1:"+strconv.Itoa(cfg.PublicPort))
	cfg.Child.Env = ptcstats.RecordChildEnv(cfg.Child.Env, "http://127.0.0.1:"+strconv.Itoa(cfg.PublicPort)) // G3c step 4b
	cfg.Child.Env = turns.PromptCacheChildEnv(cfg.Child.Env)
	cfg.Child.Env = turns.ThoughtSignaturesChildEnv(cfg.Child.Env)
	cfg.Child.Env = turns.AIModelChildEnv(cfg.Child.Env)
	cfg.Child.Env = turntools.BuiltinChildEnv(cfg.Child.Env)
	cfg.Child.Env = turnkeys.TurnChildEnv(cfg.Child.Env, "http://127.0.0.1:"+strconv.Itoa(cfg.PublicPort))
	cfg.Child.Env = activity.TurnContextChildEnv(cfg.Child.Env, "http://127.0.0.1:"+strconv.Itoa(cfg.PublicPort))
	cfg.Child.Env = skills.TurnChildEnv(cfg.Child.Env, "http://127.0.0.1:"+strconv.Itoa(cfg.PublicPort))
	cfg.Child.Env = workspaces.TurnProjectChildEnv(cfg.Child.Env, "http://127.0.0.1:"+strconv.Itoa(cfg.PublicPort))
	cfg.Child.Env = turnrefs.ChildEnv(cfg.Child.Env, "http://127.0.0.1:"+strconv.Itoa(cfg.PublicPort))
	cfg.Child.Env = taskresolve.ChildEnv(cfg.Child.Env, "http://127.0.0.1:"+strconv.Itoa(cfg.PublicPort))
	if s.Registry.Enabled(memories.Group) {
		cfg.Child.Env = memories.RetrievalChildEnv(cfg.Child.Env, "http://127.0.0.1:"+strconv.Itoa(cfg.PublicPort))
	}
	s.taskMirror = &tasks.Mirror{Dir: tasksStoreDir()}
	cfg.Child.Prime = s.childPrime // G23: what Go stood in for while Node was idle
	userReady := cfg.Child.OnReady
	cfg.Child.OnReady = func(port int) {
		s.nodeReadyOnce.Store(true)
		s.openDB()
		if userReady != nil {
			userReady(port)
		}
		if s.Terminal != nil {
			go s.Terminal.Resync() // G22: sessions opened while Node was idle
		}
		if s.Capture != nil {
			go s.Capture.Resync() // G23: a capture host registered while Node was idle
		}
		if s.NativePower != nil {
			go s.NativePower.Resync() // G23: the power feed Go kept while Node was idle
		}
		if s.activator != nil {
			go s.activator.ResyncActive(context.Background()) // G23: a thread activated while Node was idle
		}
	}
	if startup.InGo() && cfg.DataDir != "" { // G18c: resetStuckGenerations' handoff to Node
		cfg.Child.Env = append(cfg.Child.Env, startup.ResetEnv+"="+filepath.Join(cfg.DataDir, startup.ResetFile))
		if readyInGo() { // G18d: Node skips the steps Go ran this launch
			cfg.Child.Env = append(cfg.Child.Env, goStartupDoneEnv+"="+filepath.Join(cfg.DataDir, goStartupDoneFile))
		}
	}
	s.nodeEnv = append([]string(nil), cfg.Child.Env...) // G7 step 4.2b: Node's process.env
	s.nodeScript = cfg.Child.Script
	s.nodeBin = cfg.Child.Node // G28a: the `alma` CLI wrapper's runtime
	if s.nodeBin == "" {
		s.nodeBin = "node"
	}
	cfg.Child.Lazy = lazyOn()         // G19: Node starts on demand
	cfg.Child.MoreEnv = s.nodeMoreEnv // herdr P1c, G32a
	// G29: a start waits for Go's cleanup of tasks.json.
	// G51: and whatever startup recovery Go has not taken is Node's.
	cfg.Child.BeforeStart = func() {
		s.recoveryHandBack()
		s.taskSweepWait()
	}
	s.nodeWakes = s.wireNodeWakes(&cfg.Child) // G342
	s.Child = nodechild.New(cfg.Child)
	s.Proxy = proxy.New(s.Child.Addr, s.nodeWait)
	s.Proxy.ExtraHeaders = s.proxyLiveDeliveryHeaders
	s.Bridge = nodebridge.New(s.nodeAddr, s.Secret)
	s.sysProxy = &sysproxy.Resolver{} // G359
	s.herdrInstallProxy()
	// G1: Go reads the enabled-plugin set itself (disk + database); with
	// no enabled plugin that may register a provider, the plugin provider
	// lists are empty without asking Node.
	if !plugins.SetKill() {
		s.Bridge.GoPluginSet = func(ctx context.Context) bool {
			dir, ok := pluginspath.Dir()
			return ok && plugins.ReadSet(ctx, s.DB(), dir).NoProviders()
		}
	}
	s.dormantSetup() // G46b: dormant plugins' reports and lists
	// Tool-model auto-detection that no database provider decides is null
	// while Node's plugin provider registry is empty (toolmodel).
	toolmodel.SetPluginsEmpty(func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return s.Bridge.PluginProvidersEmpty(ctx)
	})

	s.Health = &health.Service{
		DB: s.DB,
		Ready: health.Ready(s.Child.Ready, func() bool {
			return s.early.Load() || (s.DB() != nil && s.nodeReadyOnce.Load())
		}),
		DataDir:      s.cfg.DataDir,
		Daemon:       s.cfg.Daemon,
		Version:      s.serverVersion(),
		BuildVersion: strings.TrimSpace(s.cfg.BuildVersion),
		ExecPath:     s.cfg.ExecPath,
	}
	if s.Health.BuildVersion != "" && s.Health.Version != "" && s.Health.BuildVersion != s.Health.Version {
		log.Printf("[alma-server] ERROR: Go server binary buildVersion=%q does not match bundle version=%q (exec=%q); partial or stale install detected",
			s.Health.BuildVersion, s.Health.Version, s.cfg.ExecPath)
	}
	s.SettingsW = &wshub.Channel{
		Name:      "settings",
		WaitReady: s.waitReady,
		Admit:     s.admitWS,
	}
	if !nodebridge.SyncHubsOwned() { // G8 kill switch: Node's frames come through the upstream
		s.SettingsW.Upstream = func() string { return "ws://" + s.Child.Addr() + "/ws/settings" }
	}
	s.Settings = &settings.Service{DB: s.DB, Bridge: s.Bridge, Channel: s.SettingsW, OnWrite: s.Health.Invalidate}
	s.SettingsW.OnClientMessage = s.Settings.OnClientMessage
	s.SettingsW.OnUpstreamMessage = func(msg []byte) bool {
		s.onNodeSettingsSync(msg)
		return false
	}
	s.SettingsW.OnUpstreamReconnect = s.Settings.Resync

	r := s.Registry
	r.Handle(http.MethodGet, "/api/health", health.Group, false, s.Health.Get)
	debugsrv.Register(r, func(r *http.Request) bool { return mobilerelay.FromPhone(r, s.Secret) }) // PM-510
	r.Handle(http.MethodGet, "/api/settings", settings.Group, false, s.Settings.Get)
	r.Handle(http.MethodPut, "/api/settings", settings.Group, true, s.Settings.Put)
	r.Handle(http.MethodPost, "/api/settings/reset", settings.Group, false, s.Settings.Reset)
	r.Handle(http.MethodPost, "/api/remote-launch", settings.RemoteLaunchGroup, true, s.Settings.RemoteLaunch)
	r.HandleWS("/ws/settings", settings.Group, s.SettingsW)
	s.SmallWS = smallws.Register(r, smallws.Config{Addr: s.Child.Addr, WaitReady: s.waitReady, Admit: s.admitWS, Idle: s.nodeIdle})

	s.Threads = threads.New(func() string { return "ws://" + s.Child.Addr() + "/ws/threads" }, s.Secret, s.waitReady, s.admitWS,
		func(r *http.Request) bool { return isPhoneRequest(r.Header) })
	// The per-thread todo lists: /api/todos, a Go turn's /todo, and the
	// lists Node broadcasts.
	todoStore := &todos.Store{}
	if home, err := os.UserHomeDir(); err == nil {
		todoStore.Root = compaction.ThreadsRootOfHome(home)
	}
	s.limitResume = &limitResume{
		now:     time.Now,
		delay:   time.Second,
		enabled: func() bool { return autoResumeUsageLimitStored(context.Background(), s.DB()) },
		set:     s.limitResumeSet,
		unset:   s.limitResumeUnset,
	}
	s.Threads.OnBroadcast = func(frame []byte) {
		todoStore.Observe(frame)
		if s.Heartbeat != nil {
			s.Heartbeat.Observe(frame) // G36: the end of its Go-run turn
		}
		if s.leads != nil {
			s.leads.ObserveThreadEvent(frame)
		}
		if s.Bots != nil {
			s.Bots.ObserveThreadEvent(frame)
		}
		s.personalLocalEvent(frame)   // G38a
		s.limitResume.observe(frame)  // limitresume.go
		s.TeamHost.ThreadEvent(frame) // G283: the members, while Node is idle
		s.idleThreadHookEvent(frame)  // file-based thread.created/deleted while Node is idle
		if s.Archive != nil && r.Enabled(archiver.Group) {
			s.Archive.Observe(frame) // a deleted or incognito chat keeps no archive
		}
	}
	s.Threads.HiddenThread = s.lanes.Has    // after OnBroadcast: the orchestrator above hears a lane, no client does
	s.Threads.LiveRooms = func() []string { // a room's members think in their lanes: it has no turn of its own
		if s.Bots == nil {
			return nil
		}
		return s.Bots.GeneratingRooms()
	}
	s.Threads.UnlistedThread = s.sideChats.Has // beside a coding agent's session: opened there, on no list
	s.Threads.OnTurnEnd = s.turnEndFanout      // G7d step 3: Node idle
	// The AskUserQuestion dispatcher: every turn's question cards, the
	// handoff routes and their WebSocket.
	if r.Enabled(userquestion.Group) {
		q := &userquestion.Dispatcher{NonInteractive: userquestion.NonInteractiveFromDB(s.DB), ShownThread: s.shownThread}
		// The phone push for a card (firePhoneQuestionNotification); like
		// Node's, this subscriber is always there.
		q.Subscribe(func(ev []byte) {
			go s.pushQuestion(ev)
		})
		s.Questions = q
		r.HandleWS(mobilerelay.HandoffQuestionWSPath, userquestion.Group, http.HandlerFunc(s.serveQuestionsWS))
	}
	// The tool approvals: every Bash/run_script/ACP card, the grants, the
	// handoff routes and their WebSocket. ALMA_NODE_TOOL_APPROVAL=1 leaves
	// them to Node.
	if toolapproval.Enabled(r.Enabled(toolapproval.Group)) {
		s.Approvals = &toolapproval.Dispatcher{DB: s.DB, Phones: s.phonesPaired, Notify: s.pushApproval, ShownThread: s.shownThread}
		if q := s.Questions; q != nil {
			s.Approvals.OtherWaits = func(threadID string) bool {
				waiting, _ := q.WaitState(threadID)
				return waiting
			}
		}
		r.HandleWS(mobilerelay.HandoffApprovalWSPath, toolapproval.Group, http.HandlerFunc(s.serveApprovalsWS))
	}
	// The tool cookie jar: its routes, and the headless WebFetch/WebSearch
	// a Go turn runs itself (headerFor).
	cookieJar := &toolcookies.Service{DataDir: s.cfg.DataDir, Invalidate: s.Bridge.ToolCookiesWritten}
	s.remoteFS = &remotehosts.Daemons{DB: s.DB, Report: s.Bridge.RemoteHostReport}
	if s.goTurns {
		tr := turns.New(s.Bridge, s.DB, s.Threads)
		s.turns = tr
		tr.DataDir, tr.PublicPort = s.cfg.DataDir, s.cfg.PublicPort
		// G7 (d) step 5: a Node-less turn's tool call starts the lazy child.
		tr.NeedNode = s.needNodeTool
		tr.NodeIdle = func() bool { return s.idleFor("SHELLS") } // G460
		s.wireBgResume(tr)                                       // G28b
		tr.LeadBash = s.leadBash                                 // G222
		// G30: the Bash tool's PR detection in Go.
		if workspaces.DetectPREnabled() {
			tr.BashPR = func(ctx context.Context, req nodebridge.TurnBashRequest) bool {
				db := s.DB()
				return db != nil && workspaces.DetectPR(ctx, db, req.Stdout, req.Stderr, req.Cwd, req.ThreadID)
			}
		}
		tr.ToolCookies = cookieJar.HeaderFor
		tr.Todos = todoStore.Get
		// go-bridge(row-reindex): the settle-time search reindex in Go.
		tr.RowReindex = func(ctx context.Context, db *sql.DB, id string) (bool, error) {
			err := msgindex.Reindex(ctx, db, id, time.Now())
			return !errors.Is(err, msgindex.ErrNode), err
		}
		// go-bridge(remote tools): a remote workspace's Read/Write/Edit/Grep/Glob
		// over Go's own remote daemon (turns/native_remote.go).
		tr.Remote = s.remoteFS
		tr.Questions = s.Questions
		tr.Approvals = s.Approvals
		// runlimits.go: the cost cap prices a turn's steps as the usage page does.
		tr.Pricing = func(ctx context.Context, model string) any {
			_, pricing, _, err := s.usagePricer(ctx, []string{model}, nil)
			if err != nil || len(pricing) == 0 {
				return nil
			}
			return pricing[0]
		}
		tr.Tasks = s.taskMirror
		// G178: the personal agent's ack and gate, before each call.
		tr.PersonalGate = s.personalToolGate
		tr.PersonalHeld = s.personalToolHeld
		tr.ToolsList = s.toolsListFor
		// go-bridge(taskresolve): the native Task resolves its inputs here
		// instead of in Node's `begin`; ALMA_NODE_TASK_RESOLVE=1 keeps Node's.
		if taskresolve.Enabled() {
			tr.TaskResolve = s.resolveTurnTask
		}
		// go-bridge(subagent prompt): a Task subagent's system prompt is
		// built here from Node's inputs; ALMA_NODE_SUBAGENT_PROMPT=1 keeps
		// Node's string.
		if subagentprompt.Enabled() {
			spb := &subagentprompt.Builder{DB: s.DB, Agents: s.Settings.ManagedAgents, WinShell: s.winShellInfo,
				Skills: func(ctx context.Context, ws string, enabled, unoffered []string) (string, error) {
					if s.Skills == nil {
						return "", subagentprompt.ErrNode
					}
					return s.Skills.SubagentContext(ctx, ws, enabled, unoffered)
				}}
			tr.SubagentPrompt = func(ctx context.Context, raw json.RawMessage) (string, error) {
				var in subagentprompt.Input
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", subagentprompt.ErrNode
				}
				return spb.Build(ctx, &in)
			}
		}
		// G32b: the Task setup template Go builds (checked against Node's).
		tr.TaskTemplateEnv = s.taskTemplateEnv
		// The native ToolSearch and the Bash permission analysis ask the tool
		// model through toolgen, at its least reasoning: the turn waits on both
		// (X: @Xezn_w).
		toolText := &toolgen.Service{DB: s.DB, Net: &providers.Streamer{DB: s.DB, ResolveSystemProxy: s.systemProxy}}
		tr.ToolText = func(ctx context.Context, providerID, modelID, instructions, prompt string) (string, bool, error) {
			text, ok, err := toolText.Text(ctx, providerID, modelID, instructions, prompt, toolgen.Usage{MinReasoning: true})
			if errors.Is(err, toolgen.ErrNode) {
				return "", false, turns.ToolTextNodeBecause(toolgen.NodeWhy(err)) // G415
			}
			return text, ok, err
		}
		// C3: the mid-turn compaction's summary call, made by a Go turn,
		// writes its aux_usage_records row as Node's withUsageTracking does.
		tr.UsageTracking = toolText.WithUsageTracking
		// C9: a compaction Go runs whose summary model only Node builds
		// (plugin, ACP) hands Node just the summary call.
		tr.NodeSummary = s.Bridge.CompactSummarize
		// G279c-2c: an ACP summary model Node would lend is the Go host's.
		tr.ACPSummary = s.compactACPSummary
		// llmRequestHints: network.llmTimeout, no retry, the request log.
		th := s.Threads
		// B10: network.proxy type "system" uses the proxy Node's dispatcher
		// resolves (Chromium's resolveProxy, through /turn/resolve-proxy).
		tr.Fetch = providers.LLMFetch(providers.LLMFetchOptions{DB: s.DB, DataDir: s.cfg.DataDir,
			Debug:              func(line string) { th.SSEDebug([]string{line}) },
			ResolveSystemProxy: s.systemProxy})
		// B7: a turn runs its MCP calls on s.MCP (set further down, when Go
		// owns the connections).
		tr.MCP = func() turns.MCPHost {
			if s.MCP == nil {
				return nil
			}
			return s.MCP
		}
		// The in-app browser host, once the iab routes made it (below).
		tr.IAB = func() turns.IABHost {
			if s.Iab == nil {
				return nil
			}
			return s.Iab
		}
		// Where the Browser* tools go: that host, else the server's own browser.
		tr.Browser = s.turnBrowser
		// The Bun sandbox, once its routes made it (below), for the native run_script.
		tr.Bun = func() turns.BunHost {
			if s.Bun == nil {
				return nil
			}
			return s.Bun
		}
		// G3c step 4: the native run_script's session, and the sandbox's
		// invoke/list calls made with it (internal/ptchost).
		if r.Enabled(ptchost.Group) {
			ptc := ptchost.New(s.nodeAddr, s.Secret, proxy.NewTransport())
			ptc.All = s.toolsListAll   // G22
			ptc.NodeAs = s.ptcNodeAddr // G427
			ptc.Register(r)
			tr.PTC = ptc
		}
		tr.ChromeRelay = func() turns.ChromeRelayHost {
			if s.Chrome == nil {
				return nil
			}
			return s.Chrome
		}
		// The claude-subscription fetch takes its tokens and cloaking from
		// s.ClaudeSub (set further down, when Go owns the tokens).
		tr.ClaudeSub = func() turns.ClaudeSubAuth {
			if s.ClaudeSub == nil {
				return nil
			}
			return s.ClaudeSub
		}
		// The copilot fetch takes its tokens from s.Copilot (set further
		// down, when Go owns the accounts).
		tr.Copilot = func() turns.CopilotAuth {
			if s.Copilot == nil {
				return nil
			}
			return s.Copilot
		}
		// B102: ACP turns run their agents in Go when the acp group is on.
		if r.Enabled(acphost.Group) {
			s.ACP = acphost.New(acphost.Deps{Hooks: acpHooks{s}, Threads: s.Threads, DB: s.DB,
				APIPort: strconv.Itoa(cfg.PublicPort), Stderr: os.Stderr, Questions: s.Questions, Approvals: s.Approvals, Secrets: s.acpSecrets,
				LiveTurn: tr.StreamingTurn})
		}
		tr.ACP = func() turns.ACPHost {
			if s.ACP == nil {
				return nil
			}
			return s.ACP
		}
		// A Go turn reports its end to the Go archiver (s.Archive, set further
		// down) while the archiver group is on — Node is then told so by
		// ALMA_GO_ARCHIVE_URL and runs none of its own.
		tr.Archive = func() func(string) {
			if s.Archive == nil || !r.Enabled(archiver.Group) {
				return nil
			}
			return s.Archive.ArchiveThread
		}
		// G5a: a Go turn's completion-pass title goes to the Go title
		// service; what it cannot run, Node's own scheduler runs.
		tr.Title = func() func(context.Context, string) {
			if s.titles == nil {
				return nil
			}
			return func(ctx context.Context, threadID string) {
				s.openDB()
				reason := s.titles.ScheduleCompletionTitle(ctx, threadID)
				if reason == "" {
					return
				}
				log.Printf("[TitleGen] thread %s: completion pass to Node (%s)", threadID, reason)
				body := jsonx.NewObject()
				body.Set("op", "title-node")
				body.Set("threadId", threadID)
				if _, err := s.Bridge.ThreadsRT(ctx, body); err != nil {
					log.Printf("[TitleGen] thread %s: Node's completion pass failed: %v", threadID, err)
				}
			}
		}
		// followThreadTitle for a turn Node's finalizeTurn never sees.
		tr.FollowTitle = func() func(context.Context, string) {
			if s.titles == nil {
				return nil
			}
			return func(ctx context.Context, threadID string) {
				s.openDB()
				s.titles.FollowTitle(ctx, threadID)
			}
		}
		// G5c: a Go turn's after-turn pipelines (s.afterTurn, set with the
		// threads service further down).
		tr.AfterTurn = afterTurnHost{s}
		s.Threads.Turns = tr
		s.Threads.LiveSubagents = tr.LiveSubagentThreads
		if s.goTurns && hasEnv(cfg.Child.Env, subagentEnv) {
			s.subagents = tr
		}
		if hasEnv(cfg.Child.Env, turns.CompactManualEnv) {
			s.compactor = tr
		}
		if hasEnv(cfg.Child.Env, turns.StopGateEnv) {
			s.stopGate = tr
		}
		// B24: the registry of running generations; stop / steer of a Go
		// turn served in Go (threads/genctl.go).
		gen := &genreg.Registry{}
		tr.OnEnd = gen.EndGo
		// G25: a Node-less turn's retry keeps the generation.
		tr.RetakeGen = gen.Retake
		// B28: the steering queue is the registry's (Node mirrors it).
		tr.SteerQueue = gen.Steers
		// B30: and its bodies, which the take carries to Node.
		tr.SteerBodies = gen.SteerSnapshot
		// Lifecycle slice D5: settleTurnEnd's takeover read and follow-up.
		tr.GenEntry = func(threadID string) (string, string, bool) {
			e, ok := gen.Get(threadID)
			return e.Owner, e.TurnID, ok
		}
		tr.Starter = s.Threads
		// G7 (d) step 4: a Node-less turn's follow-up drops the steers here.
		tr.SteerDrop = gen.SteerDelete
		// and a Node-less turn's fold takes its steers here (Node holds no queue).
		tr.SteerTake = gen.SteerTake
		tr.HostZone = s.hostZone // G362: Windows too
		tr.ReplyNotify = s.replyNotify
		// Lifecycle endgame F3: Go deletes a Go turn's generation at its end.
		tr.EndGen = s.Threads.EndGeneration
		tr.PushCall = s.Threads.PushTurnCall
		tr.PersistCompaction = threadshttp.PersistCompactionBody
		s.Threads.EnableControls(&threads.Controls{Gen: gen, Bridge: s.Bridge, Runner: tr, DB: s.DB,
			// G4b: Node's personal agent is Go's while the personal group is on.
			PersonalMain: func(ctx context.Context) (string, bool) {
				if s.Personal == nil || !s.Registry.Enabled(personal.Group) {
					return "", false
				}
				return s.Personal.MainThreadID(ctx), true
			},
			TurnModel: s.chatTurnModel,
			// G6b: whether a plugin or file-based hook may take part in a send's turn (G1's set).
			PluginGate: func(ctx context.Context, model string) bool {
				if s.hooksHasAny(turnHookNames...) {
					return true
				}
				dir, ok := pluginspath.Dir()
				return !ok || plugins.ReadSet(ctx, s.DB(), dir).TouchesTurn(model)
			},
			StopSubagents: func(tid string) []string {
				ids := turns.StopThreadSubagents(tid)
				for _, id := range ids {
					s.bgResume.markConsumed(id)
				}
				return ids
			},
			UserStopped: func(tid string) {
				if s.legion != nil {
					go s.legion.LeadStopped(lead.AlmaRef(tid))
				}
			}})
	}
	// B23: /api/chat/completions (text-only requests on custom / openai /
	// anthropic providers; Node's prepare hands the rest back). Its model is
	// built like a turn's, on the same llmRequestHints fetch.
	cr := turns.New(s.Bridge, s.DB, s.Threads)
	cth := s.Threads
	cr.Fetch = providers.LLMFetch(providers.LLMFetchOptions{DB: s.DB, DataDir: s.cfg.DataDir,
		Debug:              func(line string) { cth.SSEDebug([]string{line}) },
		ResolveSystemProxy: s.systemProxy})
	completions.Register(r, &completions.Service{Bridge: s.Bridge, Model: cr.CompletionModel, IdlePrepare: s.idleCompletionsPrepare}) // G23: g23_completions.go
	threads.Register(r, s.Threads)
	// Lifecycle endgame F6: refs effects ride the bridge socket while it is up.
	if r.Enabled(threads.Group) {
		s.Bridge.EffectPush = s.Threads.PushRefsEffect
		// Lifecycle endgame F7: and threads-rt calls.
		s.Bridge.RTPush = s.Threads.PushThreadsRT
	}
	themes.Register(r)
	secrets.Register(r, s.DB)
	secrets.RegisterKeyedWrites(r, s.DB, s.Bridge.SecretsWritten, func() string { return s.nodeGetenvOS()("ALMA_SAFE_STORAGE_KEY") }) // B52, G332
	providers.KeyRoutesKey = func() string { return s.nodeGetenvOS()("ALMA_SAFE_STORAGE_KEY") }                                       // G338
	prompts.Register(r, s.DB)
	customthemes.Register(r, s.DB, s.settingsChannel())
	(&agents.Service{DB: s.DB, Tasks: s.agentTasks, Task: s.agentTask}).Register(r) // B35
	threadlabels.Register(r, s.DB, s.settingsChannel())
	ths := &threadshttp.Service{DB: s.DB, ThreadSync: s.Bridge.ThreadSync, Node: s.Bridge.ThreadsRT, NodeLong: s.Bridge.ThreadsRTLong, Tasks: s.agentTasks,
		DataDir: s.cfg.DataDir, PublicPort: s.cfg.PublicPort, Production: childEnvValue(s.cfg.Child.Env, "NODE_ENV") == "production",
		ThreadBotAuthor: s.botAuthorForThread, BotAuthorByID: s.botAuthorByID, SideChatCreated: s.sideChats.Add}
	ths.SnapshotWidget = func(ctx context.Context, threadID, existingID, filePath, title, desc string, assets []string) (string, int, string, string, string, error) {
		if s.Cards == nil {
			return "", 0, "", "", "", errors.New("cards service unavailable")
		}
		rec, rewrittenHTML, err := s.Cards.SnapshotFromFile(ctx, threadID, "", existingID, filePath, title, desc, assets)
		if err != nil {
			return "", 0, "", "", "", err
		}
		return rec.ID, rec.Version, rec.Title, rec.Description, rewrittenHTML, nil
	}
	s.trash = ths
	if r.Enabled(archiver.Group) { // a chat gone for good, or back from Recently Deleted
		ths.ArchiveForget = func(ids ...string) { s.Archive.Forget(ids...) }
		ths.ArchiveSoon = func(id string) { s.Archive.ArchiveThread(id) }
	}
	if threadshttp.WorktreeCleanupInGo() {
		ths.RemoveWorktree = workspaces.RemoveWorktree // G336
	}
	s.acpRow = ths.TurnAssistantForBroadcast
	ths.ACPCommands = s.acpCommandsGo // G397
	ths.TrashIndex = &threadshttp.TrashIndex{Text: msgindex.Text, Tokenize: msgindex.Tokenize,
		FTS: func(ctx context.Context, db *sql.DB, id, tid, text string) error {
			return msgindex.WriteFTS(ctx, db, id, tid, text)
		},
		Links: func(ctx context.Context, db *sql.DB, id, tid string, role any, text string, now time.Time) error {
			return msgindex.ReferenceLinks(ctx, db, id, tid, role, text, now)
		}}
	if s.lazy() {
		ths.ActivateIdle = s.activateIdle // G23 + hooks.json thread.activated
		s.activator = ths
	}
	if gen := s.Threads.Gen(); gen != nil {
		ths.Busy = s.Threads.Busy
		if s.turns != nil {
			ths.OverlayLive = s.turns.OverlayLiveMessages
			// G453: send-photo/send-document/send-voice into a Node-less turn's live message.
			ths.NodeLessTurn = s.turns.NodeLessTurn
			ths.InjectParts = func(threadID, storageID string, raw []byte) bool {
				return s.turns.InjectParts(threadID, storageID, raw)
			}
			ths.LocalGen = gen.Local
			ths.AwaitLiveRow = s.turns.AwaitLiveRow
			ths.CompactManual = s.compactManualGo // G454
		}
		ths.BusyIDs = s.Threads.BusyIDs       // B29: batch delete
		ths.StopNodeLess = func(id string) bool {
			return s.Threads.HasNodeLessTurn(id) && s.Threads.Stop(id)
		}
		ths.BeginWrite = s.Threads.BeginWrite // B30: the notice row
		ths.NodeIdle = func() bool { return s.Bridge.Idle != nil && s.Bridge.Idle() }
		// B26: GET while a Go turn generates. G27: also while the idle
		// driver prepares one (a follow-up's or a goal's, is_generating
		// held from the turn before), and while Node is idle a claim is
		// Go's: Node cannot be generating, so the read is not Node's.
		ths.GoOwned = func(id string) bool {
			return gen.GoOwned(id) || s.Threads.Preparing(id) || gen.Claimed(id) && ths.NodeIdle()
		}
		if s.SmallWS.Owned() { // G23: inject-test-message's message_added while Node is idle
			ths.MemoryEvent = s.SmallWS.MemoryEvent
		}
		// G22: a delete cleaned up in Go kills the thread's Go terminals
		// (s.Terminal is set further down, or stays nil while Node owns
		// terminals).
		ths.KillThread = func(id string) {
			if s.Terminal != nil {
				s.Terminal.KillThread(id)
			}
		}
		if os.Getenv("ALMA_CT_SHADOW_READS") == "1" {
			ths.ShadowGet = s.Bridge.Get
		}
	}
	if threadshttp.SlugEnabled() && s.Registry.Enabled(threadshttp.GroupSlug) {
		ths.Slugs = &toolgen.Service{DB: s.DB, Net: &providers.Streamer{DB: s.DB, ResolveSystemProxy: s.systemProxy}}
		s.slugs = ths
	}
	s.snapshots = threadshttp.SnapshotEnabled() && s.Registry.Enabled(threadshttp.GroupSnapshot)
	if threadshttp.WorktreeEnabled() && s.Registry.Enabled(threadshttp.GroupWorktree) {
		ths.Worktrees = &threadshttp.Worktrees{
			Gen:    &toolgen.Service{DB: s.DB, Net: &providers.Streamer{DB: s.DB, ResolveSystemProxy: s.systemProxy}},
			Create: autoWorktree,
			Rename: workspaces.RenameAutoWorktree,
		}
		s.worktrees = ths
	}
	if threadshttp.TitleEnabled() && s.Registry.Enabled(threadshttp.GroupTitle) {
		ths.Titles = &threadshttp.Titles{Gen: &toolgen.Service{DB: s.DB, Net: &providers.Streamer{DB: s.DB, ResolveSystemProxy: s.systemProxy}}, Generic: herdr.IsGenericTurnTitle}
		s.titles = ths
	}
	s.afterTurn = &afterturn.Service{
		DB:        s.DB,
		Gen:       &toolgen.Service{DB: s.DB, Net: &providers.Streamer{DB: s.DB, ResolveSystemProxy: s.systemProxy}},
		Write:     ths.UpdateMessageMetadata,
		WriteWith: ths.UpdateMessageMetadataWith,
		Node:      s.Bridge.ThreadsRT,
		// G12: skill extraction (Skills is set with s.Skills below).
		WriteQuiet: ths.UpdateMessageMetadataQuiet,
		Broadcast:  s.Bridge.ThreadSync,

		SkillAnswersFile: filepath.Join(s.cfg.DataDir, "skill-suggestions.json"),
	}
	// G5c: didReceive is Go's (nothing to run) only while Go reads the
	// enabled-plugin set as empty (G1).
	if !plugins.SetKill() {
		s.afterTurn.NoPlugins = func() bool {
			if s.hooksHasAny("chat.message.didReceive") {
				return false
			}
			dir, ok := pluginspath.Dir()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			return ok && plugins.ReadSet(ctx, s.DB(), dir).NodeFree() // G46: dormant plugins hook nothing
		}
	}
	if threadshttp.GoalEnabled() && s.Registry.Enabled(threadshttp.GroupGoal) {
		ths.Goals = &threadshttp.Goals{Gen: &toolgen.Service{DB: s.DB, Net: &providers.Streamer{DB: s.DB, ResolveSystemProxy: s.systemProxy}}, NodeLong: s.Bridge.ThreadsRTLong}
		if s.Threads != nil {
			ths.Goals.StartTurn = s.Threads.StartTurn // go-bridge(goal-continue)
			ths.Goals.TurnModel = s.chatTurnModel
		}
		s.goals = ths
	}
	if threadshttp.ImageGenEnabled() && s.Registry.Enabled(threadshttp.GroupImageGen) {
		ths.ImageNet = &providers.Streamer{DB: s.DB, ResolveSystemProxy: s.systemProxy, NodeLogsRequests: true}
		s.imageGen = ths
	}
	if threadshttp.CompactPersistEnabled() {
		s.compactPersist = ths
	}
	if s.goTurns && threadshttp.UserSaveEnabled() && s.Threads != nil { // S4a: a Go turn's user row
		ths.PersistImages = func(stored []byte) ([]byte, bool) {
			return turns.PersistUIMessageImages(stored, s.cfg.DataDir, s.cfg.PublicPort)
		}
		ths.Reindex = func(ctx context.Context, db *sql.DB, id string) (bool, error) {
			err := msgindex.Reindex(ctx, db, id, time.Now())
			return !errors.Is(err, msgindex.ErrNode), err
		}
		// G7 4.3 step 3 part 3: the row each save answered is the send's
		// savedUserMessageId (turnSavedUser).
		s.Threads.UserSave = func(ctx context.Context, in *jsonx.Object, push func(ctx context.Context, typ string, data any) error, committed func(threadID, rowID, message string)) *jsonx.Object {
			out := ths.SaveTurnUser(ctx, in, push, committed)
			s.savedUsers.put(in, out)
			return out
		}
		s.Threads.SteerSave = ths.SaveSteerUser // G4b: a steer's row
		markSteer := func(ctx context.Context, threadID string, ids []string, state string) []string {
			push := func(ctx context.Context, typ string, data any) error {
				return s.Threads.Broadcast(ctx, typ, json.RawMessage(jsonx.Marshal(data)), nil)
			}
			return ths.MarkSteeringState(ctx, threadID, ids, state, push)
		}
		s.Threads.MarkSteeringState = markSteer
		s.Threads.BusyFork = s.personalBusyFork(ths, s.personalAgentOf) // G249: g249_personalbusy.go
		s.Threads.OnRoomSend = s.handleBotRoomSend
		if tr, ok := s.Threads.Turns.(*turns.Runner); ok && tr != nil {
			tr.TurnRows = ths // G7 (d) step 2: the assistant row's first/stopped ops
			// G7 (d) step 4: a Node-less turn's message_updated and estimate.
			tr.BroadcastRow = ths.TurnAssistantForBroadcast
			tr.MarkSteeringState = markSteer
			// G7 (d) step 4 part 2: a Node-less turn's side-channel tool
			// results (Go's ACP host; Node's when Node owns the agents).
			tr.SideChannel = func(id string) (any, bool, bool) {
				if s.ACP == nil {
					return nil, false, false
				}
				return s.ACP.SideChannelResult(id)
			}
			// G7 (d) step 4 part 2: an automated Node-less turn's failure notice.
			tr.FailureNotice = func(ctx context.Context, threadID, uiID string, text any) bool {
				push := func(ctx context.Context, typ string, data any) error {
					return s.Threads.Broadcast(ctx, typ, json.RawMessage(jsonx.Marshal(data)), nil)
				}
				return ths.FailureNotice(ctx, threadID, uiID, text, push)
			}
			// G279: a Node-less ACP turn's 'continue' after a denial.
			tr.ACPContinueRow = func(ctx context.Context, threadID string) bool {
				push := func(ctx context.Context, typ string, data any) error {
					return s.Threads.Broadcast(ctx, typ, json.RawMessage(jsonx.Marshal(data)), nil)
				}
				return ths.ACPContinueRow(ctx, threadID, push)
			}
			// G7 (d) step 4 part 2: a Node-less turn's live-only compaction.
			tr.PersistLiveCompaction = func(ctx context.Context, w turns.LiveCompactionWrite) bool {
				push := func(ctx context.Context, typ string, data any) error {
					return s.Threads.Broadcast(ctx, typ, json.RawMessage(jsonx.Marshal(data)), nil)
				}
				return ths.PersistLiveCompaction(ctx, threadshttp.LiveCompaction{ThreadID: w.ThreadID, BubbleID: w.BubbleID, EarlierBubbleIDs: w.EarlierBubbleIDs, Live: w.Live,
					HistoryUIIDs: w.HistoryUIIDs, TurnStartedAtMs: w.TurnStartedAtMs, Truncated: w.Truncated, OnlyIfLast: w.OnlyIfLast, Text: w.Text}, push)
			}
			tr.EstimateContext = func(ctx context.Context, threadID, systemPrompt string) (float64, error) {
				db := s.DB()
				if db == nil {
					return 0, errors.New("no database")
				}
				return threadshttp.EstimateTurnContextTokens(ctx, db, threadID, s.hostZone(), systemPrompt)
			}
		}
	}
	if s.Threads != nil {
		if tr, ok := s.Threads.Turns.(*turns.Runner); ok && tr != nil {
			tr.RememberOverhead = ths.RememberFixedOverhead            // G4c: a step's remembered overhead
			tr.PresendPersisted = ths.PresendPersisted                 // G7 (d) step 7: a Node-less turn's compaction
			tr.FinishFacts = s.finishFacts                             // G7 (c)
			tr.TurnFiles = func() func(context.Context, string) bool { // G247
				return func(ctx context.Context, thread string) bool {
					_, ok := s.herdrTurnAttachmentsGo(ctx, thread, nil)
					return ok
				}
			}
			tr.BotBashEnv = func(threadID string) map[string]string {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				return s.botBashEnv(ctx, threadID)
			}
			tr.RetryAttempt = s.entered.retake // G7 (d) step 5
			tr.LocalRetry = s.idleRetry        // G25
			tr.NextModel = s.nextFallbackModel
			ths.TaskByToolCall = s.taskByToolCall
			tr.FixStuck = ths.FixStuckToolStates                   // G25
			tr.DiscardFailed = ths.DiscardFailedAssistant          // G25
			tr.RollbackReplacement = ths.RollbackFailedReplacement // G26
			if turnprep.Enabled() {                                // G7c
				tr.Prepare = func(p *nodebridge.TurnPrepareResponse) {
					q := s.prepReqs.Take(p.GoPrepare.ID)
					if q != nil {
						p.GoEntered = q.Entered // G7 (c): the finish answer's facts
					}
					if q != nil && q.Compact != nil { // the history section was read
						q.Insert, q.InsertWhy = s.turnInsertOptions(p.ThreadID, q.RetryOf) // G7 step 4.2e
					}
					if q != nil && q.RetryKnown { // 4.3 step 3 part 3: the workspace prepareTurn settled on
						ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
						q.Workspace = turnWorkspace(ctx, s.DB(), p.ThreadID)
						cancel()
					}
					var composed []turnprep.Outcome
					if turnprep.ComposeEnabled() { // G7 (d) step 1: Go's whole turn_run, shadowed
						node, _ := json.Marshal(p)
						composed = turnprep.CheckCompose(q, p.ThreadID, node)
					}
					turnprep.LogDrive(q, p.ThreadID, composed)                               // G7 (d) step 5: the dry driver
					if bashBlockInGo() && p.NativeTools != nil && p.NativeTools.Root != "" { // G28a's shadow
						go s.compareBashBlock(p.ThreadID, p.NativeTools.Bash)
					}
					if ptcSetupInGo() && p.NativeTools != nil && p.NativeTools.RunScript != nil && p.NativeTools.RunScript.PTC != nil { // G33a's shadow
						go s.comparePTCSetup(p.ThreadID, ptcSetupOf(p))
					}
					turnprep.Check(q, p)
				}
			}
		}
	}
	threadshttp.Register(r, ths)
	threadshttp.RegisterPromptAppExecute(r, ths) // B96
	people.Register(r, s.teamRead, func(ctx context.Context, u string) ([]byte, bool) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, false
		}
		resp, err := providers.GlobalClient(s.DB).Do(req)
		if err != nil {
			return nil, false
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			return nil, false
		}
		b, err := providers.ReadBody(resp)
		return b, err == nil
	})
	system.Register(r, func(ctx context.Context, u string, max int) (*system.Fetched, bool) { // B65
		// site-icon.ts fetchLimited: bare fetch, redirects followed, 8 s
		// for the whole answer.
		ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, false
		}
		req.Header.Set("User-Agent", system.UA)
		req.Header.Set("Accept", "*/*")
		resp, err := providers.GlobalClient(s.DB).Do(req)
		if err != nil {
			return nil, true
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode > 299 || resp.StatusCode == 204 || resp.StatusCode == 205 {
			return nil, true // !res.ok, or a null-body status (!res.body)
		}
		b, err := providers.ReadBody(resp)
		if errors.Is(err, providers.ErrUnportedFetch) && ctx.Err() == nil {
			return nil, false
		}
		if err != nil || len(b) > max {
			return nil, true
		}
		final := *resp.Request.URL
		final.Fragment, final.RawFragment = "", ""
		return &system.Fetched{Body: b, Type: strings.ToLower(resp.Header.Get("Content-Type")), FinalURL: final.String()}, true
	})
	usage.Register(r, s.DB)
	usage.RegisterStats(r, s.DB, s.usagePricer) // B53; G22: Go's prices while Node is idle
	todos.Register(r, todoStore, func(ctx context.Context, list []any, threadID any) error {
		data := jsonx.NewObject()
		data.Set("todos", list)
		data.Set("threadId", threadID)
		// The envelope is a struct encoding/json writes: the list goes in pre-encoded.
		if err := s.Threads.Broadcast(ctx, "todo_update", json.RawMessage(jsonx.Marshal(data)), nil); err != nil {
			return err
		}
		return s.Threads.Fence(ctx)
	})
	s.localEmbed = &localembed.Runner{CacheDir: filepath.Join(s.cfg.DataDir, "embedding-models"), Logf: log.Printf, // G263
		// G461: Go fetches a model it runs while Node holds nothing.
		Fetch:    &providers.Streamer{DB: s.DB, ResolveSystemProxy: s.systemProxy},
		NodeIdle: func() bool { return s.SmallWS.Owned() && s.idleFor("EMBED_DOWNLOAD") },
		Broadcast: func(p *jsonx.Object) {
			if s.SmallWS.Owned() {
				s.SmallWS.MemoryEvent("local-embedding-progress", p)
			}
		},
	}
	(&localembed.Service{DataDir: s.cfg.DataDir, Bridge: s.Bridge.LocalEmbeddings, Runner: s.localEmbed}).Register(r) // B81
	s.Caps = &modelcaps.Catalog{DB: s.DB, Fetch: func(ctx context.Context, url string, headers [][2]string) (any, error) {
		return providers.NetFetchJSON(ctx, s.DB, s.systemProxy, url, headers)
	}, FetchBody: func(ctx context.Context, url, tag string) ([]byte, string, bool, error) {
		return providers.NetFetchIfChanged(ctx, s.DB, s.systemProxy, url, tag)
	}}
	s.Providers = &providers.Service{DB: s.DB, Bridge: s.Bridge, Caps: s.Caps, NodeAddr: s.Child.Addr, WaitReady: s.waitReady, Admit: s.admitWS, ResolveSystemProxy: s.systemProxy}
	s.Providers.ACPTest = s.acpTestGo         // G398
	s.Providers.ACPDiscover = s.acpDiscoverGo // G442
	s.Providers.CodexCatalogFile = s.codexCatalogFile
	s.Providers.TestModel = func(providerID, modelID, typ, baseURL string) (provider.LanguageModel, error) { // B43
		// testProvider's getAIModel call: withLLMRequestDefaults(networkFetch).
		net := (&providers.Streamer{DB: s.DB, ResolveSystemProxy: s.systemProxy}).FetchFunc()
		tp := &nodebridge.TurnProvider{ID: providerID, Type: typ, BaseURL: baseURL}
		if db := s.DB(); db != nil { // G364: azure's apiVersion and Responses switch, as getAIModel reads them
			var ver sql.NullString
			var resp sql.NullBool
			if db.QueryRow(`select "api_version", "is_response_api" from "providers" where "id"=?`, providerID).Scan(&ver, &resp) == nil {
				tp.APIVersion = ver.String
				if resp.Valid {
					on := resp.Bool
					tp.IsResponseAPI = &on
				}
			}
		}
		// G370: getAIModel's aihubmix wire, from AIHubMix's catalog.
		return cr.CompletionModelWith(net, providerID, modelID, tp, typ == "aihubmix" && s.Caps.AihubmixResponses(context.Background(), modelID))
	}
	toolgen.SetAihubmixLookup(s.Caps.AihubmixResponses) // G370
	s.Providers.Register(r)
	s.Providers.RegisterImage(r)                // B32
	s.Providers.RegisterProxyTest(r)            // B58
	worktrunk.Register(r, &worktrunk.Runtime{}) // B59
	// B60; B96: Android emulators, Node's boot map through the bridge (G200: Go's own once the live view is Go's)
	simulators.Register(r, s.androidBoot)
	// B61
	(&whisper.Service{DataDir: s.cfg.DataDir, Idle: func() bool { return s.idleFor("WHISPER") }, Fetch: &providers.Streamer{DB: s.DB, ResolveSystemProxy: s.systemProxy}}).Register(r)
	s.Refs = &refs.Service{DB: s.DB, Bridge: s.Bridge, DataDir: s.cfg.DataDir, CronDir: func() string {
		if s.Cron == nil { // Node's CronService: its jobs.json, its routes
			return ""
		}
		if d := s.Cron.Dir(); d != "" {
			return d
		}
		// G22: readCronJobs reads CRON_DIR whether or not the scheduler
		// started (a lazy server's Node never sent start).
		return userConfigDir("cron")
	}, SearchRuntime: s.refsSearchRuntime, Agents: s.Settings.ManagedAgentProfiles, AgentsSettings: s.Settings.ManagedAgents, // B84; G22: refsSearchRuntime
		Tasks: s.agentTasks, HasPlan: plan.HasPlanRoot,
		LinksIdle: func() bool { return s.idleFor("REFSLINK") }, // G23
		Context: func(ctx context.Context, threadID string) (string, bool, error) {
			db := s.DB()
			if db == nil {
				return "", false, httpx.ErrDefer
			}
			return turnrefs.ThreadContextWith(ctx, db, threadID, s.Settings.ManagedAgents)
		},
		Resolve: func(ctx context.Context, uri string, full bool) (*jsonx.Object, bool, error) {
			db := s.DB()
			if db == nil {
				return nil, false, httpx.ErrDefer
			}
			return turnrefs.ResolveWith(ctx, db, uri, full, s.Settings.ManagedAgents)
		},
		FileTree: func(ctx context.Context, p string) ([]any, bool, error) { // G324
			db := s.DB()
			if db == nil {
				return nil, false, httpx.ErrDefer
			}
			if h, err := workspaces.RemoteHost(ctx, db, p); err != nil {
				return nil, false, httpx.ErrDefer
			} else if h != "" {
				return nil, true, nil
			}
			t, ok := workspaces.Tree(p, false)
			if !ok {
				return []any{}, false, nil
			}
			return t, false, nil
		}}
	refsGen := &toolgen.Service{DB: s.DB, Net: &providers.Streamer{DB: s.DB, ResolveSystemProxy: s.systemProxy}}
	s.Refs.Small = func(ctx context.Context, system, prompt string) (string, bool, bool) { // G394: referenceSmallText
		return genSmallText(ctx, refsGen, s.DB, system, prompt, "", "[References] generateSmallText failed")
	}
	s.Refs.Register(r)
	s.Archive = &archiver.Service{DB: s.DB, Dir: s.archiveDir, OwnDir: s.ownArchiveDir()} // B54
	s.Archive.Register(r)
	s.UsageMig = &usage.Migrator{DB: s.DB, ThreadSync: s.Bridge.ThreadSync} // B55
	s.UsageMig.Register(r)
	speechtext.Register(r)                                                                                                                             // B56
	(&dictation.Service{DB: s.DB, Gen: &toolgen.Service{DB: s.DB, Net: &providers.Streamer{DB: s.DB, ResolveSystemProxy: s.systemProxy}}}).Register(r) // G191
	(&promptopt.Service{
		DB:  s.DB,
		Gen: &toolgen.Service{DB: s.DB, Net: &providers.Streamer{DB: s.DB, ResolveSystemProxy: s.systemProxy}},
		FallbackModel: func(ctx context.Context, threadID, preferred string) (string, string) {
			db := s.DB()
			if db == nil {
				return "", "no database"
			}
			var threadModel any
			if threadID != "" {
				if th, ok := readThreadSendRow(ctx, db, threadID); ok && th != nil {
					threadModel = th.model
				}
			}
			return s.automatedTurnModel(ctx, db, threadID, "PromptOptimize", preferred, threadModel)
		},
	}).Register(r)
	(&livetranslate.Service{DB: s.DB, Gen: &toolgen.Service{DB: s.DB, Net: &providers.Streamer{DB: s.DB, ResolveSystemProxy: s.systemProxy}}}).Register(r) // G192
	(&cloudstt.Service{DB: s.DB, Resolve: s.systemProxy}).Register(r)                                                                                      // G193
	// B89: Read Aloud's files and the local-TTS setup in Go; the speech
	// runtime's ops in Node.
	ttsSvc := &tts.Service{Settings: s.Settings.Stored, Node: s.Bridge.Speech,
		Idle: func() bool { return s.idleFor("TTS") }, IdlePaths: s.ttsIdlePaths, IdleSherpa: s.ttsIdleSherpa, // G22
		HTTP: func() *http.Client { return providers.GlobalClient(s.DB) }, NodeEvents: s.ttsNodeEvents, // G183
		Cloud:      s.cloudSpeaker().Speak,              // G196: cloud read-aloud in Go
		CloudReady: s.cloudSpeaker().Ready, Local: true} // G344: on-device read-aloud in Go
	ttsSvc.Register(r)
	wss := &workspaces.Service{DB: s.DB, Bridge: s.Bridge, DataDir: s.cfg.DataDir, AdmitWS: s.admitWS, Proxy: s.Proxy,
		Gen: &toolgen.Service{DB: s.DB, Net: &providers.Streamer{DB: s.DB, ResolveSystemProxy: s.systemProxy}}}
	wss.Resolve = s.Refs.Resolve // G23: the card names its resume pointers
	wss.BunPath = s.bunPath      // G274: Go's resolveBunPath while Node is idle
	wss.SessionRoot = threadshttp.SessionRoot
	if s.remoteFS != nil {
		wss.RemoteGit = s.remoteFS.GitSpawner // G378: remote workspaces' git over ssh
		wss.RemoteTree = s.herdrRemoteTree    // G379: their file tree from the host's daemon
		wss.RemoteCall = s.remoteFS.Call      // G380: their file reads (stat, readFile)
	}
	wss.Register(r)
	s.Workspaces = wss
	s.turnTools = &turnkeys.Service{DB: s.DB, Settings: s.Settings.Stored, Agents: s.Settings.ManagedAgents,
		Boundary: wss.ToolBoundary,
		MCP: func() *mcpclient.Snapshot {
			if s.MCP == nil {
				return nil
			}
			return s.MCP.View()
		}}
	workspaces.RegisterAbs(r)
	(&promptapps.Service{DB: s.DB}).Register(r)
	s.toolGroupSummaries = s.newToolGroupSummaryService()
	s.toolGroupSummaries.Register(r)
	s.smartAlma = s.newAlmaSmartClassify()
	s.smartAlma.Register(r, smartclassify.Group, "/api/smart-categories")
	toolmodel.Register(r, s.DB)
	analysisGen := &toolgen.Service{DB: s.DB, Net: &providers.Streamer{DB: s.DB, ResolveSystemProxy: s.systemProxy}}
	analysisRelay := func() (bool, bool) {
		if s.Chrome == nil {
			return false, false
		}
		return s.Chrome.Connected(), true
	}
	(&toolanalysis.Route{DB: s.DB, Gen: analysisGen, Relay: analysisRelay, Pricing: s.Caps.Pricing, HeadStart: s.pickHeadStart}).Register(r) // B90
	s.analysis = &toolanalysis.Bridge{Gen: analysisGen, Relay: analysisRelay}
	(&computeruse.Service{DB: s.DB, Settings: s.Settings.Stored}).Register(r)
	s.cuDriver = &computeruse.Driver{Daemon: s.computerUseDaemon, Shutdown: s.computerUseShutdown, Activity: s.cuActivity} // G227: idle, the daemon is Go's
	s.cuDriver.Register(r)
	remotehosts.Register(r, &remotehosts.Service{Daemons: s.remoteFS, DB: s.DB, Status: s.remoteHostStatuses, Dispose: s.remoteHostDispose, ThreadSync: s.Bridge.ThreadSync, Report: s.remoteHostReport})
	hooks.Register(r, &hooks.Service{Bridge: s.Bridge.Hooks}) // B33: GET/PUT/reload through hooksManager
	groups.Register(r, func(ctx context.Context, route string, chatID float64, body *jsonx.Object) (int, *jsonx.Object, bool) {
		if !s.telegramBotGo() {
			return 0, nil, false
		}
		return s.TelegramBrain.GroupRoute(ctx, route, chatID, body) // G40
	})
	handoff.Register(r, s.Bridge.Handoff, s.Questions, s.Approvals) // B78
	s.herdrRem = herdrremote.New()
	s.herdrRem.Register(r) // ALMA_NODE_HERDR_REMOTE_HTTP=1 keeps the route in Node
	s.herdrSvc = &herdr.Service{DataDir: s.cfg.DataDir, RPC: s.Bridge.HerdrRPC, PaneCwd: s.Bridge.HerdrPaneCwd, MutesChanged: s.Bridge.HerdrMutes, PinsChanged: s.Bridge.HerdrPins, GroupsChanged: func(ctx context.Context, groups map[string]herdr.ThreadGroup) error {
		o := jsonx.NewObject()
		for k, g := range groups {
			goObj := jsonx.NewObject()
			goObj.Set("id", g.ID)
			goObj.Set("name", g.Name)
			o.Set(k, goObj)
		}
		return s.Bridge.HerdrGroups(ctx, o)
	}, LaterChanged: func(ctx context.Context, tabs map[string]int64) error {
		o := jsonx.NewObject()
		for k, v := range tabs {
			o.Set(k, float64(v))
		}
		return s.Bridge.HerdrLater(ctx, o)
	}, Transcript: s.Bridge.HerdrTranscript, Hub: s.Bridge.HerdrB88, DB: s.DB, Idle: s.herdrIdle, SysInfo: s.herdrSysInfo(), StepSummaries: s.toolGroupSummaries} // G22: Idle; G120: SysInfo
	s.herdrSvc.RemoteTree = s.herdrRemoteTree // G312
	// G136: the runtime first, so Register adds the routes it answers
	// (G150: they were left to Node before).
	s.herdrRT = s.herdrGoRuntime(herdr.RuntimeOptions{})
	s.herdrSvc.Register(r)
	var teamSignIn team.SignInFunc
	if r.Enabled(mobilerelay.Group) {
		// B80: the relay sign-in begins and ends on this port.
		s.RelayOAuth = mobilerelay.NewOAuth(cfg.PublicPort)
		teamSignIn = func() *jsonx.Object { return s.RelayOAuth.Begin(true) }
	}
	team.RegisterMember(r, s.teamRead, s.teamWrite, teamSignIn, s.teamMemberRelay) // G22/G23: idle reads and writes; G226: a member's
	if r.Enabled(teamhost.Group) {
		// B18: the member listener's sockets and the team relay tunnel run
		// here; Node keeps the team tables and the turn work.
		s.TeamHost = teamhost.New(teamhost.Config{
			RT:        s.Bridge.TeamHostRT,
			Secret:    s.Secret,
			RelayHTTP: func() *http.Client { return providers.GlobalClient(s.DB) },
			DB:        s.DB,
			Settings:  s.Settings.Stored,
			DataDir:   s.cfg.DataDir,
			// The channel views rewrite Node's gallery URLs.
			PublicPort: cfg.PublicPort,
			BeginWrite: s.Threads.BeginWrite, // a member's post that Team Alma does not answer
			// G283: the listener while Node is idle (g283_teamhost.go).
			NodeIdle: s.nodeIdle,
			Wake:     s.teamHostWake,
			Busy:     s.Threads.Busy,
			Added:    s.teamHostAdded,
			Parked:   s.teamHostParked,
			// G288: the organizer's /ws/team while Go hosts (g288_teamws.go).
			Local:          func(frame []byte) { s.TeamWS.Broadcast(frame) },
			StatusChanged:  s.teamHostStatusChanged,
			OnMemberSubmit: s.onTeamChannelMemberSubmit,
		})
	}
	if r.Enabled(mobilerelay.Group) {
		// B17: the relay socket, its reconnects and the tunnels run here;
		// phone requests come back in on the public port.
		var pushed func(*jsonx.Object)
		if goPushOn(r) {
			s.Push = s.newPushSender() // G37b: push.go
			pushed = s.pushedFrame
		}
		s.Relay = mobilerelay.NewRuntime(mobilerelay.RuntimeConfig{
			LocalAddr: "127.0.0.1:" + strconv.Itoa(cfg.PublicPort),
			RelayHTTP: func() *http.Client { return providers.GlobalClient(s.DB) },
			RT:        s.relayRT, // G37: a status report never wakes an idle Node
			DialNode:  s.dialNodeWS,
			Questions: s.Questions,
			Approvals: s.Approvals,
			Pushed:    pushed,
		})
		if relaySyncOn(r) {
			s.RelaySync = s.newRelaySyncer(cfg.PublicPort) // G37: relay.go
		}
		s.RelayRenew = s.newRelayRenewer()
	}
	// B19: Node's TelegramBot keeps its brain; its Bot API requests and its
	// getUpdates poll run here (the wire is served only while the group is on).
	s.Telegram = telegram.New(telegram.Config{DB: s.DB, RT: s.Bridge.TelegramRT, Gone: nodebridge.ErrTelegramGone, Logf: log.Printf,
		// The update preprocessing the Go brain has taken over from
		// TelegramBot.handleUpdate (telegrambridge/update.go).
		Claim: func(brain string, u any) bool {
			return s.TelegramBrain != nil && s.TelegramBrain.Claim(brain, u)
		},
		Handle: func(brain string, u any) {
			if s.TelegramBrain != nil {
				s.TelegramBrain.HandleUpdate(brain, u)
			}
		},
		// G39: the bot Go owns outright has no Node to defer a request to;
		// networkFetch's "system" proxy is resolved here.
		OwnedFetch: func(ctx context.Context, mode, method, u string, headers []providers.Header, body []byte) (*providers.FetchResult, error) {
			if mode == "bare" {
				return providers.BareFetch(ctx, s.DB, method, u, headers, body)
			}
			return providers.NetRequest(ctx, s.DB, s.systemProxy, method, u, headers, body)
		},
		PollFetch: func(ctx context.Context, _, method, u string, headers []providers.Header, body []byte) (*providers.FetchResult, error) {
			return providers.NetRequestAbortable(ctx, s.DB, s.systemProxy, method, u, headers, body)
		},
	})
	s.Telegram.Register(r)
	// The bot's brain (MessageBridge) runs here too unless ALMA_NODE_TELEGRAM=1
	// (internal/telegrambridge; ownership is fixed at startup by the child env).
	if telegrambridge.Enabled() {
		s.TelegramBrain = telegrambridge.New(telegrambridge.Config{
			DB:       s.DB,
			Settings: s.Settings.Stored,
			// G405: the idle watchdog waits on a turn still running.
			Generating:         s.Threads.Busy,
			RT:                 s.Bridge.TelegramBridge,
			STT:                &cloudstt.Service{DB: s.DB, Resolve: s.systemProxy},
			ResolveSystemProxy: s.systemProxy,
			WSURL:              func() string { return "ws://127.0.0.1:" + strconv.Itoa(cfg.PublicPort) + "/ws/threads" },
			Logf:               log.Printf,
			Gen:                &toolgen.Service{DB: s.DB, Net: &providers.Streamer{DB: s.DB, ResolveSystemProxy: s.systemProxy}},
			// G13d: the brain's Bot API sends go out with the token of
			// Go's poll; no poll, or a request Go cannot make, is Node's.
			Send: func(ctx context.Context, brain, method string, body []byte) (any, error) {
				v, err := s.Telegram.Send(ctx, brain, method, body)
				if errors.Is(err, telegram.ErrNoPoll) || errors.Is(err, providers.ErrUnportedFetch) {
					return nil, telegrambridge.ErrSendDefer
				}
				return v, err
			},
			// G40: the uploads (sendPhoto and the others), the same way.
			SendForm: func(ctx context.Context, brain, method, contentType string, body []byte) (any, error) {
				v, err := s.Telegram.SendForm(ctx, brain, method, contentType, body)
				if errors.Is(err, telegram.ErrNoPoll) || errors.Is(err, providers.ErrUnportedFetch) {
					return nil, telegrambridge.ErrSendDefer
				}
				return v, err
			},
			// G13e: the default workspace's path, and whether the pending
			// tool callbacks' readers are Go's routes.
			DataDir:         s.cfg.DataDir,
			ResolveGroupBot: s.resolveExternalGroupBot,
			BoundChannel:    s.boundChannel,
			PendingRoutes: func() bool {
				return r.Enabled(telegrambridge.PendingGroup) && r.Enabled(voicesend.Group)
			},
			// G13f: the /model picker, while no plugin provider is registered.
			PluginsEmpty: func() bool {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				return s.Bridge.PluginProvidersEmpty(ctx)
			},
			MutateSettings: func(ctx context.Context, fn func(*jsonx.Object) error) error {
				_, err := s.Settings.Mutate(ctx, fn)
				return err
			},
			// G39: the whole bot (settings, poll, intake) runs here.
			BotInGo:  telegramBotInGo(r),
			Poll:     func(token string) error { return s.Telegram.StartOwned(telegrambridge.OwnedID, token) },
			StopPoll: func() { s.Telegram.Stop(telegrambridge.OwnedID) },
			Polling:  func() bool { return s.Telegram.Polling(telegrambridge.OwnedID) },
			API:      s.Telegram.Call,
			External: s.routeTelegramToPersonal,
			// G42: the time clues of a user message the brain adds itself.
			TimeClues: func(ctx context.Context, id string) error {
				db := s.DB()
				if db == nil {
					return errors.New("no database")
				}
				small := &crystalReads{Client: s.Bridge, DB: s.DB, Gen: &toolgen.Service{DB: s.DB, Net: &providers.Streamer{DB: s.DB, ResolveSystemProxy: s.systemProxy}}}
				_, err := refs.IndexMessageTimeClues(ctx, db, small.smallText, id)
				return err
			},
		})
		s.TelegramBrain.RegisterPending(r)
	}
	// B20: Node's DiscordBot and discord.js Client keep the brain; the
	// gateway WebSocket and the REST requests run here (served only while
	// the group is on).
	dcCfg := discord.Config{DB: s.DB, RT: s.Bridge.DiscordRT, Gone: nodebridge.ErrDiscordGone, Route: s.Bridge.DiscordRoute, Logf: log.Printf}
	if discordBotInGo(r) || !nodeSystemProxy() {
		// G21b: no Node to ask for the system proxy; Go resolves it
		// (G359: from the OS settings, for Node's discord.js wire too).
		dcCfg.HTTP = &http.Client{
			Transport:     providers.SystemGlobalTransport{DB: s.DB, Resolve: s.systemProxy},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
		dcCfg.SystemProxyGo = !nodeSystemProxy()
	}
	// G23: with the bot Go's, Node never has a DiscordBridge to report;
	// while it is idle Go says so itself.
	if discordBotInGo(r) {
		dcCfg.NodeNoBridge = func() bool { return s.idleFor("DISCORDSTATE") }
	}
	s.Discord = discord.New(dcCfg)
	// B91: the /api/discord/* routes run here; Node keeps discord.js's caches.
	s.Discord.Register(r)
	// The bot's brain (DiscordBridge) runs here too unless ALMA_NODE_DISCORD=1
	// (internal/discordbridge; ownership is fixed at startup by the child env).
	if discordbridge.Enabled() {
		s.DiscordBrain = discordbridge.New(discordbridge.Config{
			DB:       s.DB,
			Settings: s.Settings.Stored,
			// G405: the idle watchdog waits on a turn still running.
			Generating: s.Threads.Busy,
			RT:         s.Bridge.DiscordBridge,
			STT:        &cloudstt.Service{DB: s.DB, Resolve: s.systemProxy},
			WSURL:      func() string { return "ws://127.0.0.1:" + strconv.Itoa(cfg.PublicPort) + "/ws/threads" },
			Logf:       log.Printf,
			// G20: the default workspace's path; the commitment classifier.
			DataDir: s.cfg.DataDir,
			Gen:     &toolgen.Service{DB: s.DB, Net: &providers.Streamer{DB: s.DB, ResolveSystemProxy: s.systemProxy}},
			// G20c: networkFetch's "system" proxy (the avatar cache), the
			// send dedup and the brain's own REST sends.
			ResolveProxy: s.systemProxy,
			Discord:      s.Discord,
			// G21b: the whole bot (gateway, intake, lifecycle) runs here.
			BotInGo: discordBotInGo(r),
			// G21c: the /model picker, while no plugin provider is registered.
			PluginsEmpty: func() bool {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				return s.Bridge.PluginProvidersEmpty(ctx)
			},
			MutateSettings: func(ctx context.Context, fn func(*jsonx.Object) error) error {
				_, err := s.Settings.Mutate(ctx, fn)
				return err
			},
			Speech:          ttsSvc.Generate, // G196: a cloud voice speaks in Go
			ResolveGroupBot: s.resolveExternalGroupBot,
			BoundChannel:    s.boundChannel,
		})
	}
	pushSvc := &mobilepush.Service{DB: s.DB, Status: s.pushStatus} // G37b
	s.registerLazyIdle(r)                                          // G19b: idle answers while Node sleeps
	s.pipGoRegister(r)                                             // G164: the PiP stack
	// G158: over G151/G152's idle swarm readers.
	s.swarmGoRegister(r)
	s.leadGoRegister(r) // G159: over G155/G156's idle lead readers
	// G160: legion, with Go's leads.
	s.legionGoRegister(r)
	// G162: boards, over G151/G152's idle board readers.
	s.boardGoRegister(r)
	mobilerelay.Register(r, &mobilerelay.Service{Settings: s.Settings, Live: s.mobileRelayLive, Relay: s.Relay, OAuth: s.RelayOAuth,
		Phones: &mobilerelay.Phones{ // B82
			IsPhone: func(r *http.Request) bool { return isPhoneRequest(r.Header) },
			Revoke:  pushSvc.RevokePhone,
			Removed: s.Bridge.MobilePhoneRemoved,
		},
		Firewall: s.relayFirewall(), // B96 (G37: Go's LAN direct)
		Sync:     s.relaySyncFunc(), // G37
		SignIn:   s.relaySignIn(),
	})
	skillspath.Register(r)
	pluginspath.Register(r)
	s.Plugins = &plugins.Service{DB: s.DB, Host: s.pluginsHost, ResolveSystemProxy: s.systemProxy} // B94; G22: idle answers; G363
	plugins.Register(r, s.Plugins)
	fsbrowse.WslRoots = func() []string { return workspaces.WslRoots(2 * time.Second) }
	fsbrowse.RegisterIdle(r, func() bool { return s.idleFor("FS_BROWSE") }) // G441
	rtkstats.Register(r)
	ghstatus.Register(r)
	s.Poppy = &poppy.Service{DataDir: s.cfg.DataDir, DB: s.DB}
	s.Poppy.Register(r)
	// G22: status while Node is idle. A phone's restart is told by the Go
	// relay's proof, or the bridge secret Node's LAN-direct responder sends.
	// G182: a launcher-started server's own updater answers before that.
	s.su.host = &updatehost.Service{Idle: s.idleUpdateInfo, Self: s.selfUpdater, FromPhone: func(r *http.Request) bool { return mobilerelay.FromPhone(r, s.Secret) }}
	s.su.host.Register(r)
	s.Capture = &capturehost.Service{Node: s.Bridge.CaptureHost, NodeUp: func() bool { return s.Child.Addr() != "" }} // B98, G23
	// G472, after Capture: it looks there.
	s.Health.Headless = s.headless()
	s.Capture.Register(r)
	s.NativePower = &nativepower.Service{ // G23
		Idle:      func() bool { return s.idleFor("NATIVEPOWER") },
		WaitReady: func(ctx context.Context) error { return s.Child.WaitReady(ctx) },
		Forward:   func(ctx context.Context, body []byte) error { return s.Bridge.NativePower(ctx, body) },
	}
	if s.recOwned() {
		s.NativePower.Observe = s.recorderPower // G24: lock and suspend pause the recorder
	}
	s.NativePower.Register(r)
	(&iabstate.Service{Settings: s.Settings.Stored}).Register(r) // B98
	s.Skills = &skills.Service{DB: s.DB, Bridge: skillsEnvBridge{Bridge: s.Bridge, s: s}}
	s.Skills.Idle, s.Skills.IndexSkillBody = s.skillsIdle, s.indexSkillBody // G23: g23_skills.go
	if s.SmallWS.Owned() {
		s.Skills.Broadcast = s.SmallWS.SkillsEvent
	}
	s.Skills.Register(r)
	if s.afterTurn != nil { // G12: skill extraction reads and refreshes Go's skills cache
		s.afterTurn.Skills = s.Skills
		s.afterTurn.Register(r) // a suggested skill's Create / Dismiss
	}
	s.Bun = &bun.Sandbox{BunPath: s.bunPath} // G22: Go's resolveBunPath while Node is idle
	bun.Register(r, s.Bun)
	gallery.Register(r, s.DB)
	gallery.RegisterCache(r, s.cfg.DataDir) // B32
	genui.Register(r)                       // B32
	s.Cards = &cards.Service{
		DataDir:     s.cfg.DataDir,
		PublicPort:  s.cfg.PublicPort,
		ShareConfig: s.cardsShareConfig,
		ReadConfig:  s.cardsReadConfig,
		SaveConfig:  s.cardsSaveConfig,
		VerifyHerdrSent: func(ctx context.Context, pane, rawPath string) (string, error) {
			if s.herdrSvc == nil {
				return "", errors.New("herdr service unavailable")
			}
			return s.herdrSvc.VerifySentFile(ctx, pane, rawPath)
		},
		Broadcast: func(ctx context.Context, typ string, data any) error {
			if s.Threads == nil {
				return nil
			}
			return s.Threads.Broadcast(ctx, typ, json.RawMessage(jsonx.Marshal(data)), nil)
		},
	}
	s.Cards.Register(r)
	// B36: the Responses / Anthropic proxy routes over Chat Completions
	// (G271: the Anthropic route prepares in Go; Node's prepare keeps the
	// rest and hands it back).
	(&llmproxy.Service{Bridge: s.Bridge, Fetch: &providers.Streamer{DB: s.DB, ResolveSystemProxy: s.systemProxy},
		Prepare: s.proxyPreparer(), NodeIdle: s.nodeIdle}).Register(r)
	(&presentations.Service{DB: s.DB, Bridge: s.Bridge}).Register(r)
	cloudsync.Register(r, s.DB)
	att := &attachments.Service{DataDir: s.cfg.DataDir, PublicPort: s.cfg.PublicPort}
	att.Register(r)
	att.RegisterVoice(r) // B99
	planmode.Register(r)
	(&plan.Service{DB: s.DB, Bridge: s.Bridge}).Register(r)
	crReads := &crystalReads{Client: s.Bridge, DB: s.DB, Gen: &toolgen.Service{DB: s.DB, Net: &providers.Streamer{DB: s.DB, ResolveSystemProxy: s.systemProxy}}, GoEmbedReady: s.localEmbed.Ready}
	s.Briefs = &threadbriefs.Service{DB: s.DB, Settings: s.Settings, ThreadSync: s.Bridge.ThreadSync, Node: s.Bridge.ThreadsRT,
		Accept: &threadbriefs.AcceptHooks{ // B50
			ThreadExists: ths.ThreadExists, ProjectAt: wss.ProjectAt, ConfirmCard: wss.ConfirmCard, LinkThread: ths.LinkWorkspace,
		},
		Brief: &threadbriefs.Pipeline{ // B85
			Material: crReads.BriefMaterial, SmallText: crReads.CrystalSmallText, ThreadRow: ths.ThreadRow, TagTodo: ths.TagTodo,
		}}
	s.Briefs.Register(r)
	// B21: the crystal lifecycle and its extractor run here; Node answers
	// the extractor's thread, model and embedding questions.
	s.Crystal = &crystal.Service{DB: s.DB, Settings: s.Settings, Bridge: crReads, Logf: log.Printf}
	if s.Threads != nil && s.Threads.UserSave != nil && threadshttp.TimeCluesEnabled() { // S4b: its time clues
		s.Threads.ReadTimeClues = func(ctx context.Context, id string) (*jsonx.Object, bool) {
			db := s.DB()
			if db == nil {
				return nil, true
			}
			res, err := refs.IndexMessageTimeClues(ctx, db, crReads.smallText, id)
			if err != nil {
				log.Printf("[TimeClues] message %s: read by Node (%v)", id, err)
				return nil, true
			}
			log.Printf("[TimeClues] message %s: read in Go (%s, %d)", id, res.Parser, res.Count)
			return res.Object(), false
		}
	}
	if os.Getenv("ALMA_NODE_GEN_TIME_CLUES") != "1" { // G23: a reaction's or after-turn's time clues while Node is idle
		ths.IdleTimeClues = func(ctx context.Context, id string) bool {
			db := s.DB()
			if db == nil {
				return false
			}
			res, err := refs.IndexMessageTimeClues(ctx, db, crReads.smallText, id)
			if err != nil {
				log.Printf("[TimeClues] message %s: read by Node (%v)", id, err)
				return false
			}
			log.Printf("[TimeClues] message %s: read in Go while Node is idle (%s, %d)", id, res.Parser, res.Count)
			return true
		}
	}
	ths.IdleGauge = s.idleGauge // G23: g23_gauge.go
	if s.ACP != nil {
		ths.ACPLiveContext = s.ACP.LiveContextUsage
	}
	ths.IdleLoopWritten = s.loopWrittenGo // G50: g50_loops.go
	ths.LoopsOwned = s.loopsOwned         // G208: g208_loopsown.go
	ths.LoopDeferred = s.loopDeferred
	s.Crystal.Register(r)
	emailSvc := &email.Service{DB: s.DB, SyncRunners: s.Bridge.EmailSyncRunners, ThreadSync: s.Bridge.ThreadSync}
	if r.Enabled(email.Group) {
		s.Email = &email.Manager{DB: s.DB, DataDir: s.cfg.DataDir, ThreadSync: s.Bridge.ThreadSync, Parse: s.Bridge.EmailParse, Notify: s.Bridge.EmailNotify}
		emailSvc.Mail = s.Email
		emailSvc.SyncRunners = s.Email.Sync
	}
	emailSvc.Register(r)
	// B16: the subscription token stores are Go's when their group is on.
	claudeSvc := &claudesub.Service{DataDir: s.cfg.DataDir, DB: s.DB, ResolveProxy: s.systemProxy}
	if r.Enabled(claudesub.Group) {
		s.ClaudeSub = claudeSvc
	}
	claudeSvc.Register(r)
	acpSvc := &acproutes.Service{Host: acpsession.DefaultHost()}
	acpSvc.Register(r) // G186
	s.quotasSvc = s.quotas(claudeSvc, acpSvc)
	s.quotasSvc.Register(r)
	copilotSvc := &copilot.Service{DataDir: s.cfg.DataDir, DB: s.DB}
	if r.Enabled(copilot.Group) {
		s.Copilot = copilotSvc
	}
	copilotSvc.Register(r)
	channels.Register(r, s.DB)
	// yetone/alma-releases#960: the DingTalk robot (Stream mode). Node has
	// none, so its routes always answer.
	s.Dingtalk = dingtalk.New(dingtalk.Config{
		DB:       s.DB,
		Settings: s.Settings.Stored,
		DataDir:  s.cfg.DataDir,
		WSURL:    func() string { return "ws://127.0.0.1:" + strconv.Itoa(cfg.PublicPort) + "/ws/threads" },
		HTTP:     func() *http.Client { return providers.GlobalClient(s.DB) },
		Logf:     log.Printf,
	})
	s.Dingtalk.Register(r)
	{
		prev := s.Settings.AfterWrite
		s.Settings.AfterWrite = func(previous, current *jsonx.Object) {
			if prev != nil {
				prev(previous, current)
			}
			s.Dingtalk.SettingsWritten(previous, current)
		}
	}
	(&chatsend.Service{DB: s.DB, Send: s.Bridge.ChatSend, NodeUp: func() bool { return s.Child.Addr() != "" }, Weixin: s.chatSendWeixin, Feishu: s.chatSendFeishu, Discord: s.chatSendDiscord, Telegram: s.chatSendTelegram, Dingtalk: s.Dingtalk.ChatSend, Plugin: s.pluginChatPush}).Register(r) // B93
	// G23: an idle lazy Node holds no send_voice callback (it runs no turn), so
	// its op would answer {}; kill switch ALMA_NODE_GEN_LAZY_VOICESEND=1.
	(&voicesend.Service{DB: s.DB, Pending: s.pendingSendVoice, NodeUp: func() bool { return s.Child.Addr() != "" || s.idleFor("VOICESEND") }}).Register(r) // B97
	// B95: the /api/feishu/* (lark-cli) and /api/weixin/* (QR login) routes;
	// Node keeps the live bots (feishu-bridge.ts, weixin-bridge.ts).
	nodeUp := func() bool { return s.Child.Addr() != "" }
	larkCLI := &feishu.CLI{} // shared with the brain's sends (G20b)
	feishuSvc := feishu.New(s.DB, s.Bridge.Feishu, nodeUp, larkCLI)
	feishuSvc.Register(r)
	// The Feishu / Lark bot's brain (FeishuBridge) runs here unless
	// ALMA_NODE_FEISHU=1; Node keeps the lark-cli transport
	// (internal/feishubridge; ownership is fixed at startup by the child env).
	if feishubridge.Enabled() {
		s.FeishuBrain = feishubridge.New(feishubridge.Config{
			DB:       s.DB,
			Settings: s.Settings.Stored,
			// G405: the idle watchdog waits on a turn still running.
			Generating: s.Threads.Busy,
			RT:         s.Bridge.FeishuBridge,
			STT:        &cloudstt.Service{DB: s.DB, Resolve: s.systemProxy},
			WSURL:      func() string { return "ws://127.0.0.1:" + strconv.Itoa(cfg.PublicPort) + "/ws/threads" },
			Logf:       log.Printf,
			DataDir:    s.cfg.DataDir, // G20: the default workspace's path
			CLI:        larkCLI,       // G20b: the text sends and reactions
			// G21a: the whole bot (lark-cli event consumer, media sends,
			// lifecycle) runs here; Node makes no FeishuBridge.
			BotInGo: feishuBotInGo(r),
			Profile: func(brand string) (bool, []string) {
				m := feishuSvc.Manager(brand)
				if m == nil {
					return false, nil
				}
				ok, err := m.IsConfigured()
				return ok && err == nil, m.ProfileArgs()
			},
			Fetch:           s.feishuFetch,
			ResolveGroupBot: s.resolveExternalGroupBot,
			BoundChannel:    s.boundChannel,
		})
		if s.FeishuBrain.BotInGo() {
			feishuSvc.Local = s.FeishuBrain
			s.Settings.AfterWrite = s.FeishuBrain.SettingsWritten
		}
	}
	if s.DiscordBrain != nil && s.DiscordBrain.BotInGo() {
		// G21b: restartSettingsDependents' Discord line, after Feishu's.
		prev := s.Settings.AfterWrite
		s.Settings.AfterWrite = func(previous, current *jsonx.Object) {
			if prev != nil {
				prev(previous, current)
			}
			s.DiscordBrain.SettingsWritten(previous, current)
		}
	}
	if s.telegramBotGo() {
		// G39: restartSettingsDependents' Telegram line.
		prev := s.Settings.AfterWrite
		s.Settings.AfterWrite = func(previous, current *jsonx.Object) {
			if prev != nil {
				prev(previous, current)
			}
			s.TelegramBrain.SettingsWritten(previous, current)
		}
	}
	if s.recOwned() {
		// G24: restartSettingsDependents' recorder line (before the
		// auto-archive one, as in Node).
		prev := s.Settings.AfterWrite
		s.Settings.AfterWrite = func(previous, current *jsonx.Object) {
			if prev != nil {
				prev(previous, current)
			}
			s.recorderSettingsWritten(previous, current)
		}
	}
	if s.herdrRT != nil {
		// Use Herdr turned on or off: herdr's reads start or stop with it.
		prev := s.Settings.AfterWrite
		s.Settings.AfterWrite = func(previous, current *jsonx.Object) {
			if prev != nil {
				prev(previous, current)
			}
			s.herdrGoSettingsWritten(previous, current)
		}
	}
	if s.RelaySync != nil {
		// G37: restartSettingsDependents' relay line.
		prev := s.Settings.AfterWrite
		s.Settings.AfterWrite = func(previous, current *jsonx.Object) {
			if prev != nil {
				prev(previous, current)
			}
			s.relaySyncWritten(previous, current)
		}
	}
	{
		// restartSettingsDependents' auto-approve line: turned on, the
		// cards waiting now are approved too (Discord: Miracle-).
		prev := s.Settings.AfterWrite
		s.Settings.AfterWrite = func(previous, current *jsonx.Object) {
			if prev != nil {
				prev(previous, current)
			}
			if s.Approvals != nil && !toolapproval.AutoApproveOn(previous) && toolapproval.AutoApproveOn(current) {
				s.Approvals.ApproveWaiting()
			}
			// The default permission mode counts in every chat without one of
			// its own (toolapproval's mode.go).
			if s.Approvals != nil && toolapproval.DefaultModeOf(previous) != toolapproval.DefaultModeOf(current) {
				s.Approvals.DefaultModeSet()
			} else if s.Approvals != nil && toolapproval.AutoApproveOn(previous) != toolapproval.AutoApproveOn(current) {
				s.Approvals.AutoApproveSet()
			}
		}
	}
	if s.Providers != nil {
		// A phone's model list and the ring in its composer follow a change
		// made on the computer, such as a model's context window
		// (Discord: Blues). One word for a burst of changes.
		s.Providers.Changed = later(300*time.Millisecond, func() {
			if s.Threads == nil {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = s.Threads.Broadcast(ctx, "providers_changed", map[string]any{}, nil)
		})
	}
	{
		// Sync project sort / order settings changes to mobile clients over /ws/threads
		// (mobile opens /ws/threads rather than /ws/settings; Discord: 不想睡觉).
		prev := s.Settings.AfterWrite
		s.Settings.AfterWrite = func(previous, current *jsonx.Object) {
			if prev != nil {
				prev(previous, current)
			}
			if s.Threads != nil && projectSortUIChanged(previous, current) {
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					_ = s.Threads.Broadcast(ctx, "settings_changed", map[string]any{}, nil)
				}()
			}
		}
	}
	if s.Registry.Enabled(workspaces.Group) {
		// Another chat folder: the chats moved there with it follow.
		prev := s.Settings.AfterWrite
		s.Settings.AfterWrite = func(previous, current *jsonx.Object) {
			if prev != nil {
				prev(previous, current)
			}
			if sessionRootSetting(previous) != sessionRootSetting(current) {
				go s.Workspaces.FollowRoot(context.Background(), "")
			}
		}
	}
	if s.trash != nil && s.Registry.Enabled(threadshttp.Group) {
		// restartSettingsDependents' auto-archive line: a new
		// chat.autoArchiveInactiveDays runs a pass at once.
		prev := s.Settings.AfterWrite
		s.Settings.AfterWrite = func(previous, current *jsonx.Object) {
			if prev != nil {
				prev(previous, current)
			}
			if threadshttp.AutoArchiveDays(previous) != threadshttp.AutoArchiveDays(current) {
				s.trash.KickAutoArchive()
			}
			// G336: general.autoCleanupWorktrees turned on runs a pass at once.
			if s.trash.RemoveWorktree != nil && !threadshttp.AutoCleanupWorktrees(previous) && threadshttp.AutoCleanupWorktrees(current) {
				s.trash.KickWorktreeCleanup()
			}
		}
	}
	// The WeChat bot's brain (WeixinBridge) runs here unless
	// ALMA_NODE_WEIXIN=1, and its WeixinBot transport too (G13b) unless
	// ALMA_NODE_CHANNEL_WEIXIN=1 (internal/weixinbridge; ownership is fixed
	// at startup by the child env).
	if weixinbridge.Enabled() {
		s.WeixinBrain = weixinbridge.New(weixinbridge.Config{
			DB:        s.DB,
			Settings:  s.Settings.Stored,
			RT:        s.Bridge.WeixinBridge,
			WSURL:     func() string { return "ws://127.0.0.1:" + strconv.Itoa(cfg.PublicPort) + "/ws/threads" },
			Logf:      log.Printf,
			BotInGo:   weixinBotInGo(r),
			DataDir:   s.cfg.DataDir,
			BaseURL:   func() string { return "http://127.0.0.1:" + strconv.Itoa(cfg.PublicPort) },
			LocalHTTP: &http.Client{},
			// G44: /model, while no plugin provider is registered.
			PluginsEmpty: func() bool {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				return s.Bridge.PluginProvidersEmpty(ctx)
			},
			MutateSettings: func(ctx context.Context, fn func(*jsonx.Object) error) error {
				_, err := s.Settings.Mutate(ctx, fn)
				return err
			},
			// G45: the bot's lifecycle too; Node makes no WeixinBridge.
			Owned:           weixinOwned(r),
			ResolveGroupBot: s.resolveExternalGroupBot,
			BoundChannel:    s.boundChannel,
		})
		if s.WeixinBrain.Owned() {
			// G45: restartSettingsDependents' WeChat line.
			prev := s.Settings.AfterWrite
			s.Settings.AfterWrite = func(previous, current *jsonx.Object) {
				if prev != nil {
					prev(previous, current)
				}
				s.WeixinBrain.SettingsWritten(previous, current)
			}
		}
	}
	s.PluginChats = s.newPluginChannels()
	// G284: the raft.build agent (RaftBridge) is Go's; Node makes none.
	if raftOwned(r) {
		home, _ := os.UserHomeDir()
		s.Raft = raftbridge.New(raftbridge.Config{
			DB:       s.DB,
			Settings: s.Settings.Stored,
			DataDir:  s.cfg.DataDir,
			WSURL:    func() string { return "ws://127.0.0.1:" + strconv.Itoa(cfg.PublicPort) + "/ws/threads" },
			Home:     home,
			Logf:     log.Printf,
			Owned:    true,
		})
		prev := s.Settings.AfterWrite
		s.Settings.AfterWrite = func(previous, current *jsonx.Object) {
			if prev != nil {
				prev(previous, current)
			}
			s.Raft.SettingsWritten(previous, current)
		}
	}
	wx := &weixin.Service{DataDir: s.cfg.DataDir, Node: s.Bridge.Weixin, NodeUp: nodeUp}
	if s.WeixinBrain != nil && s.WeixinBrain.BotInGo() {
		wx.Bot = s.WeixinBrain
		// Kill switch ALMA_NODE_GEN_LAZY_WEIXINQR=1.
		wx.Idle = func() bool { return s.idleFor("WEIXINQR") }
		wx.Wake = s.needWait("weixin start")
		if s.WeixinBrain.Owned() {
			wx.Start = s.WeixinBrain.LoginStart // G45: no Node
		}
	}
	wx.Register(r)
	ptcstats.Register(r)
	cookieJar.Register(r)
	pushSvc.Register(r)
	rv := &rearview.Service{Sync: func(ctx context.Context) (rearview.State, error) {
		enabled, dir, count, last, err := s.Bridge.RearviewSync(ctx)
		return rearview.State{Enabled: enabled, Dir: dir, Count: count, LastMilestone: last}, err
	}}
	rvChain := s.Bridge.RearviewChain
	if rearviewOwned(r) { // go-bridge(rearview ledger)
		s.RearviewLedger = &rearview.Ledger{UserData: s.cfg.DataDir, Milestone: s.rearviewMilestone}
		rv.Ledger = s.RearviewLedger
		rvChain = func(_ context.Context, op, key, root, waypoint, mark string) error {
			s.RearviewLedger.Chain(op, key, root, waypoint, mark)
			return nil
		}
		log.Printf("[Rearview] the ledger is Go's")
	}
	if s.RearviewLedger != nil && s.Threads != nil {
		if tr, ok := s.Threads.Turns.(*turns.Runner); ok && tr != nil {
			tr.Rearview = s.RearviewLedger // G7 (d) step 4: a Node-less turn's chain
		}
	}
	rv.Register(r)
	s.Refs.Rearview = rv.SearchEntries        // B84
	(&support.Service{Rearview: rv, DB: s.DB, // B75
		Models: &toolgen.Service{DB: s.DB, Net: &providers.Streamer{DB: s.DB, ResolveSystemProxy: s.systemProxy}},
		Chain:  rvChain}).Register(r)
	s.Activity = &activity.Service{DB: s.DB, State: s.activityState, IdleConfig: s.activityConfigIdle, // B34, B87a, B87b; G19b, G22: idle answers
		Control: s.activityControl, OpenURL: activity.OpenExternal, // G23: idle update-config and stop
		Gen: &toolgen.Service{DB: s.DB, Net: &providers.Streamer{DB: s.DB, ResolveSystemProxy: s.systemProxy}},
		Model: activity.Model{
			Tool:       &toolgen.Service{DB: s.DB, Net: &providers.Streamer{DB: s.DB, ResolveSystemProxy: s.systemProxy}},
			MemoryPush: s.activityMemoryPush, // G322
		}}
	s.Activity.Analyzer = s.recorderAnalyzer     // G24: sessions/retry-failed
	s.Activity.SemanticGo = s.activitySemanticGo // G266: search/semantic
	s.Activity.Register(r)
	// B86b: the personal agent; Node's GoPersonalAgent starts it (op start).
	personalHost := &personal.NodeHost{Call: s.Bridge.Personal, DB: s.DB,
		GenSmallText: func(ctx context.Context, system, prompt, model string) (string, bool, bool) {
			return genSmallText(ctx, crReads.Gen, s.DB, system, prompt, model, "[Personal] triage model failed")
		}, IdleHerdrChats: s.personalHerdrChatsIdle, // G22
		GoMemories: func(ctx context.Context, query string) ([]string, bool) { // triage (Discord: Aice)
			if s.memories == nil {
				return nil, false
			}
			ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			return s.memories.Related(ctx, query)
		},
		GoHerdrAvailable: s.herdrGoCoding, GoHerdrChats: s.herdrGoChats, // G143
		AutoResumeOn: func(ctx context.Context) bool { return autoResumeUsageLimitStored(ctx, s.DB()) }}
	s.Personal = &personal.Service{Node: personalHost, Idle: s.personalIdle} // G22
	// G38a: the agent Go attaches at a lazy boot (g38_personal.go).
	personalHost.Pending, personalHost.Idle = s.Personal.Pending, s.nodeIdle
	personalHost.Busy = func(id string) bool { return s.Threads != nil && s.Threads.Busy(id) }
	personalHost.GoIsRecovering = func(id string) bool {
		if s.Threads != nil && s.Threads.HasStopHold(id) {
			s.recov.seedPending([]string{id})
			return true
		}
		return s.recov.isPending(id)
	}
	s.Personal.OnNodeStartRecovery = func(ctx context.Context, ids []string) {
		dropped := s.recov.setPending(ids)
		if a := s.Personal.Current(); a != nil {
			for _, id := range dropped {
				a.FailUnrecoveredRun(ctx, id)
			}
		}
	}
	s.Personal.OnNodeRecoverySettled = func(_ context.Context, id string) {
		s.recov.clearPending(id)
	}
	personalHost.OnPendingState = s.personalStateChanged
	personalHost.OnStateChanged = s.macNotifyStateChanged
	s.personalNoticesGo(personalHost, ths) // G167: g167_notices.go
	if macNotifyGoOn(s.Registry) {         // G38b: the watcher is Go's
		personalHost.GoPoll = s.macNotifyPoll
		if personalGOOS == "darwin" {
			personalHost.GoOpenAccess = openFullDiskAccessPane
		}
	}
	personalHost.LocalSync = func(typ string, data any) {
		if data == nil {
			data = jsonx.NewObject()
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if s.Threads != nil {
			_ = s.Threads.Broadcast(ctx, typ, data, nil)
		}
	}
	s.Personal.Register(r)
	s.initBots(ths, crReads.Gen)
	s.Webhooks = &webhooks.Service{Deliver: s.webhookDeliver(personalHost), // Discord: Taichi94
		LocalURL: func() string { return "http://127.0.0.1:" + strconv.Itoa(cfg.PublicPort) }}
	if cfg.DataDir != "" {
		s.Webhooks.Path = filepath.Join(cfg.DataDir, "webhooks.json")
	}
	s.Webhooks.Register(r)
	(&vitals.Service{}).Register(r)
	if r.Enabled(iabhost.Group) {
		s.browser = s.newServerBrowser(cfg.DataDir)
		var local iabhost.LocalBrowser
		if s.browser != nil {
			local = s.browser
		}
		s.Iab = iabhost.New(iabhost.Config{
			Local:    local,
			DB:       s.DB,
			Settings: s.Settings.Stored,
			Client:   func() *http.Client { return providers.GlobalClient(s.DB) },
			Upstream: func(ctx context.Context) (*websocket.Conn, error) {
				c, _, err := websocket.Dial(ctx, "ws://"+s.Child.Addr()+iabhost.HostPath, &websocket.DialOptions{
					HTTPHeader:      http.Header{nodebridge.SecretHeader: {s.Secret}},
					CompressionMode: websocket.CompressionDisabled,
				})
				return c, err
			},
			WaitReady: s.needWait("ws " + iabhost.HostPath), // G19: the host socket rides Node's
			// G23: while Node is idle Go answers the host socket alone and
			// dials Node's bridge once Node is up (ALMA_NODE_GEN_LAZY_IABHOST=1).
			Idle:      func() bool { return s.idleFor("IABHOST") },
			NodeReady: s.waitReady,
			Revoked:   func(r *http.Request) bool { return s.revoked(r.Context(), r.Header) },
			IsPhone:   func(r *http.Request) bool { return isPhoneRequest(r.Header) },
			Logf:      log.Printf,
		})
		iabhost.Register(r, s.Iab)
		iabhost.RegisterComputers(r, s.Iab) // the herdr computer ops ride the same socket
		s.registerIabFetch(r, cookieJar)    // G203
		s.startSimulatorLive()              // G199
	}
	registerIabRTCPage(r) // G205: the bridge window's page, refused
	s.startScreenLive(r)  // G201e2: /ws/screen, opt-in
	// G23: /ws/team's connect frame while Node is idle, for a server
	// hosting no team and a member of none (ALMA_NODE_GEN_LAZY_TEAMWS=1).
	s.TeamWS = teamws.New(teamws.Config{
		Idle:      s.teamWSIdle, // G288: also while Go hosts
		NodeReady: s.waitReady,
		Dial: func(ctx context.Context, h http.Header) (*websocket.Conn, error) {
			hdr := http.Header{}
			for _, k := range []string{"User-Agent", "X-Alma-Client", "X-Alma-Device"} {
				if v := h.Values(k); len(v) > 0 {
					hdr[k] = v
				}
			}
			c, _, err := websocket.Dial(ctx, "ws://"+s.Child.Addr()+teamws.Path, &websocket.DialOptions{HTTPHeader: hdr, CompressionMode: websocket.CompressionDisabled})
			return c, err
		},
		Revoked: func(r *http.Request) bool { return s.revoked(r.Context(), r.Header) },
		Logf:    log.Printf,
	})
	if r.Enabled(chromerelay.Group) {
		s.Chrome = chromerelay.New(chromerelay.Config{
			Settings:        s.Settings,
			PushState:       s.chromePushState,                                                                                                                                                    // G23: not to an idle Node
			ExtensionSource: s.chromeExtensionSource,                                                                                                                                              // G22: Go's path while Node is idle
			Markdown:        chromeReadMarkdown(func() string { return s.nodeScript }, chromerelay.Markdown{Convert: s.Bridge.ChromeRelayMarkdown, Readability: s.Bridge.ChromeRelayReadability}), // G233
			PublicPort:      cfg.PublicPort,
			DataDir:         cfg.DataDir,
			WaitReady:       s.goReady,
			Revoked:         func(r *http.Request) bool { return s.revoked(r.Context(), r.Header) },
			IsPhone:         func(r *http.Request) bool { return isPhoneRequest(r.Header) },
			DesktopHere:     func() bool { return s.Iab != nil && s.Iab.Connected() },
			Desktop: func(ctx context.Context, body *jsonx.Object) (int, any) {
				if s.Iab == nil {
					return http.StatusServiceUnavailable, nil
				}
				return s.Iab.Request(ctx, "browser-guide", body)
			},
		})
		chromerelay.Register(r, s.Chrome)
		browserrelay.Register(r, s.Chrome.Config)
		s.startChromeLive() // G198
		go s.refreshChromeExtension()
	} else {
		browserrelay.Register(r, nil)
	}
	testworkspaceroute.Register(r)
	if r.Enabled(mcpclient.Group) {
		oauthMgr := &mcpoauth.Manager{DB: s.DB, HTTP: providers.GlobalClient(s.DB), Port: cfg.PublicPort,
			NodeIdle: func() bool { return s.idleFor("OAUTH_CALLBACK") }} // G463
		oauthRows := mcpOAuthRows{node: nodebridge.MCPOAuth{C: s.Bridge}, db: s.DB, now: time.Now, mgr: oauthMgr} // G58, G163
		s.MCP = &mcpclient.Manager{HTTP: providers.GlobalClient(s.DB), OAuth: oauthRows, Poppy: s.Poppy, Publish: s.Bridge.MCPState, Emit: s.mcpEvent, Plugins: func(servers *jsonx.Object) *jsonx.Object {
			home, _ := os.UserHomeDir()
			return agentplugins.Merge(servers, home)
		}}
		s.MCP.ProxyEnv = func() string {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			return providers.ChildProxyURL(ctx, s.DB, s.systemProxy, "https://registry.npmjs.org/")
		}
		s.MCP.NoProxyEnv = func() string {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			return providers.ChildNoProxy(ctx, s.DB)
		}
		mcpclient.Register(r, s.MCP)
		mcpservers.Register(r, &mcpservers.Service{Manager: s.MCP, MigrateOAuth: oauthRows.migrateOAuth(s.Bridge.MCPMigrateOAuth)})
		// B74: the reconnect after sign-in needs Go to own the connections.
		oauthMgr.Reconnect = s.MCP.Reconnect
		mcpoauth.Register(r, oauthMgr)
	}
	mcpmarketplace.Register(r, s.DB, s.systemProxy) // G363
	if r.Enabled(cron.Group) {
		s.Cron = &cron.Service{
			DB:       s.DB,
			Settings: s.Settings.Stored,
			Node:     s.Bridge.Cron,
			PickModel: func(ctx context.Context) string {
				m, why := s.automatedTurnModel(ctx, s.DB(), "", "CronService", "", nil)
				if why != "" {
					log.Printf("[CronService] no fallback model: %s", why)
				}
				return m
			},
			Notify: func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				if err := s.Bridge.ThreadSync(ctx, "cron_state_changed", jsonx.NewObject()); err != nil {
					log.Printf("[CronService] State notification failed: %v", err)
				}
			},
			WSURL: func() string { return "ws://127.0.0.1:" + strconv.Itoa(cfg.PublicPort) + "/ws/threads" },
		}
		if s.Personal != nil && r.Enabled(personal.Group) {
			s.Cron.MainThread = s.Personal.MainThreadID
		}
		if s.Bots != nil {
			// A bot's routine runs as the bot, in its DM.
			s.Cron.Bot, s.Cron.ThreadBot = s.routineBot, s.routineThreadBot
			s.wireBotCheckIns() // a proactive bot checks in on its own
		}
		if cronops.Enabled() {
			// G10: the scheduler's ops are answered here; the personal
			// agent's hooks and main thread are Go's while its group is.
			ops := &cronops.Ops{DB: s.DB, DataDir: cfg.DataDir, Settings: s.Settings.Stored}
			if s.Personal != nil && r.Enabled(personal.Group) {
				ops.Personal, ops.MainThread = s.Personal.Op, s.Personal.MainThreadID
			}
			if r.Enabled(telegram.Group) {
				// G10b: a delivery's sendMessage, as the B19 wire makes it.
				ops.Telegram = func(ctx context.Context, method, u string, headers []providers.Header, body []byte) (*providers.FetchResult, error) {
					return providers.BareFetch(ctx, s.DB, method, authbase.URL(u), headers, body)
				}
			}
			if s.Discord != nil && r.Enabled(discord.Group) && !cronops.NodeChannel("DISCORD") {
				// G13a: a delivery to Discord is sent here (Node keeps
				// discord.js's caches, read through /__alma_go/discord-route).
				ops.Discord, ops.DiscordDefer = s.Discord.CronSend, discord.ErrDefer
			}
			if s.WeixinBrain != nil && s.WeixinBrain.BotInGo() {
				// G13b: a delivery to WeChat is sent by the Go WeixinBot.
				ops.Weixin = s.WeixinBrain.CronSend
			}
			ops.Dingtalk = s.Dingtalk.CronSend // #960: Go's alone
			ops.Plugin = func(ctx context.Context, channel, chat, text string) error {
				return s.pluginChatPush(ctx, channel, chat, text, nil)
			}
			ops.Feishu = s.cronSendFeishu
			if ths.Reindex != nil && s.Threads != nil {
				// G10b: a routine's reply is written, indexed and broadcast here.
				ops.Post = func(ctx context.Context, threadID, text string, meta *jsonx.Object, replyTo any, cards []any) (any, error) {
					push := func(ctx context.Context, typ string, data any) error {
						return s.Threads.Broadcast(ctx, typ, json.RawMessage(jsonx.Marshal(data)), nil)
					}
					notify := func(ctx context.Context, threadID, messageID string) error {
						if !cronops.Silent(ctx) {
							s.replyNotify(threadID, messageID, "")
						}
						return nil
					}
					return ths.CronPost(ctx, threadID, text, meta, replyTo, cards, push, notify)
				}
			}
			s.Cron.GoOps = ops.Handle
		}
		cron.Register(r, s.Cron)
		// G11: Node's cron facade for the personal agent only called Go's
		// cron back; the steps go there directly.
		personalHost.CronStep = s.Cron.PersonalStep
	}
	if r.Enabled(heartbeat.Group) {
		s.Heartbeat = &heartbeat.Service{Settings: s.Settings, Node: s.Bridge.Heartbeat, BodyFunc: cron.ReqBody,
			Idle: func() bool { return s.idleFor("HEARTBEAT") }} // G22
		s.Heartbeat.Go = s.heartbeatGoTick(r, cfg.DataDir)              // G36: g36_heartbeat.go
		s.Heartbeat.Owned, s.Heartbeat.Release = s.hbOwned, s.hbRelease // G211: g211_heartown.go
		heartbeat.Register(r, s.Heartbeat)
	}
	if terminal.On(r) {
		s.Terminal = terminal.NewManager(s.Bridge.Terminal)
		s.Terminal.Idle, s.Terminal.Broadcast, s.Terminal.IdleSpec = s.termIdle, s.termBroadcast, s.termSpecIdle // G22
		terminal.Register(r, s.Terminal)
		s.termWS = &terminal.WS{
			M:         s.Terminal,
			WaitReady: s.goReady,
			Revoked:   func(r *http.Request) bool { return s.revoked(r.Context(), r.Header) },
			IsPhone:   func(r *http.Request) bool { return isPhoneRequest(r.Header) },
		}
	}
	memGen := &toolgen.Service{DB: s.DB, Net: &providers.Streamer{DB: s.DB, ResolveSystemProxy: s.systemProxy}}
	s.MemSleep = &memories.Sleep{Gen: memGen, NodeMerge: s.Bridge.MemorySleepMerge, Event: s.memorySleepEvent} // B76
	s.soulGrow = s.newSoulGrowth()
	soulgrow.Register(r, s.soulGrow)
	// go-bridge(memory-status): readiness answered in Go once Node's memory
	// service said it initialized (ALMA_NODE_MEMORY_STATUS=1: always Node).
	memRebuild := &memories.Rebuild{
		Provider: func(ctx context.Context) (*embeddings.Provider, error) { return embeddings.Resolve(ctx, s.DB()) },
		Embed:    embeddings.EmbedVia(s.DB, s.Bridge.MemoryEmbed, s.localEmbed.Embed),
		Progress: s.memoryRebuildProgress,
	}
	memReady := &memories.Readiness{Ask: s.memoryState, NodeReady: s.Bridge.MemoryReady, Epoch: s.Child.Starts, Rebuild: memRebuild}
	memRebuild.State = memReady.State
	s.memories = &memories.Service{
		DB: s.DB, Ready: memReady.Ready,
		Embed: embeddings.MemoryEmbedder(s.DB, s.Bridge.MemoryEmbed, s.localEmbed.Embed),
		Warm: func(ctx context.Context) {
			if p, err := embeddings.Resolve(ctx, s.DB()); err == nil && p != nil && p.Type == "local" {
				s.localEmbed.Warm(p.Model)
			}
		},
		Rewrite: memories.QueryRewriter(s.DB, memGen),
		Sleep:   s.MemSleep,
		Rebuild: memRebuild,
		Gen:     memGen,
		MCP:     s.mcpMemoryHost, // G343
	}
	if s.Bots != nil {
		// Each bot's memories are its own (bot first-class).
		s.memories.ThreadBot = s.memoryThreadBot
	}
	// Extraction's model fails, or works again: every client hears it once.
	s.memories.Failing = func(f *jsonx.Object) {
		if s.Threads == nil {
			return
		}
		data := jsonx.NewObject()
		data.Set("failing", f != nil)
		if f != nil {
			data.Set("extraction", f)
		}
		if err := s.Threads.Broadcast(context.Background(), "memory_extraction", json.RawMessage(jsonx.Marshal(data)), nil); err != nil {
			log.Printf("[Memory] Telling the clients: %v", err)
		}
	}
	s.memories.Register(r)
	if s.afterTurn != nil { // G5c-3: a Go turn's memory extraction
		s.afterTurn.Memory = func(ctx context.Context, threadID string, at *nodebridge.TurnAfterTurn) (*jsonx.Object, error) {
			return s.memories.AfterTurn(ctx, memories.TurnMemory{
				ThreadID: threadID, MessageID: at.MessageID, HostZone: at.HostZone, TimeSamples: at.TimeSamples,
				Messages: func(ctx context.Context, hostZone string) ([]memories.TurnMessage, error) {
					db := s.DB()
					if db == nil {
						return nil, memories.ErrToNode
					}
					eff, err := threadshttp.EffectiveMessages(ctx, db, threadID, hostZone)
					if err != nil {
						return nil, err
					}
					out := make([]memories.TurnMessage, len(eff))
					for i, m := range eff {
						out[i] = memories.TurnMessage{Role: m.Role, ID: m.ID, Parts: m.Parts, Summary: m.Summary, SentAt: m.SentAt, Zone: m.Zone, Others: m.Others}
					}
					return out, nil
				},
			})
		}
	}
	if s.Threads != nil && s.goTurns && threads.TurnAnalysesEnabled() { // request build R7b1
		an := &threads.TurnAnalyses{
			Memory: func(ctx context.Context, raw []byte, emit func(*jsonx.Object)) {
				s.openDB()
				s.memories.RunRetrieval(ctx, raw, emit)
			},
		}
		if s.analysis != nil {
			an.Tools = func(ctx context.Context, raw []byte, emit func(*jsonx.Object)) {
				s.openDB()
				s.analysis.Run(ctx, raw, emit)
			}
			an.Skills = func(ctx context.Context, raw []byte, emit func(*jsonx.Object)) {
				s.openDB()
				s.analysis.RunSkills(ctx, raw, emit)
			}
		}
		an.OnDone = s.turnAnalysesDone   // G7 step 4.2c
		an.Shadow = s.turnAnalysesShadow // G7d step 5: Go's own sections, compared
		s.Threads.Analyses = an
	}
	if s.Threads != nil && s.goTurns && s.turnTools != nil && turnkeys.FrameEnabled() { // request build R7b2
		promptBody := threads.TurnPromptEnabled()
		s.Threads.Tools = func(ctx context.Context, threadID string, in *jsonx.Object) *jsonx.Object {
			s.openDB()
			s.turnToolsBodies(ctx, threadID, in) // 6c(b) group 3
			out := s.turnTools.Frame(ctx, threadID, in)
			if promptBody { // request build R7b3: the guide rides in turn_tools
				s.turnToolsGuide(ctx, in, out)
			}
			s.turnToolsHead(in, out) // G7a
			return out
		}
	}
	if s.Threads != nil && s.goTurns && threads.TurnPromptEnabled() { // request build R7b3
		s.Threads.Prompt = s.turnPrompt
		s.Threads.OnEntry = s.entered.note // G7 part 6c(b)
		if idleTurnEnabled() {
			s.Threads.IdleBuild = s.idleBuild     // G7 (d) step 7 (idledrive.go)
			s.Threads.IdleWhyKind = idleWhyKind   // G365
			s.Threads.ModelFill = s.sendModelFill // G330 (g330_modelfill.go)
		}
	}
	if s.Threads != nil && s.goTurns && threads.GoCallEnabled() { // request build R7b4
		s.Threads.Calls = s.goCall
	}
	(&dataexport.Service{DB: s.DB, MemoryReady: memReady.Ready}).Register(r)
	dataimport.Register(r, s.DB)
	(&datastorage.Service{DataDir: s.cfg.DataDir, DB: s.DB}).Register(r) // ALMA_NODE_DATA_STORAGE=1 keeps it in Node
	s.lazyWire()                                                         // G19
	return s
}

// goCall is the handler a go_call frame (R7b4, threads/gocall.go) runs
// for path: the route's own, under the conditions the route has; nil when
// Go does not serve it.
func (s *Server) goCall(path string) http.HandlerFunc {
	switch {
	case path == rearview.NodeBridgePath && s.RearviewLedger != nil:
		return s.RearviewLedger.ServeNode
	case path == threadshttp.TitleSchedulePath && s.titles != nil:
		return func(w http.ResponseWriter, r *http.Request) {
			s.openDB()
			s.titles.ServeTitleSchedule(w, r)
		}
	case path == threadshttp.SnapshotPath && s.snapshots:
		return threadshttp.ServeSnapshot
	}
	return nil
}

// settingsChannel is /ws/settings when the Go server serves it, else nil.
func (s *Server) settingsChannel() *wshub.Channel {
	if s.Registry.Enabled(settings.Group) {
		return s.SettingsW
	}
	return nil
}

// syncBroadcast sends a frame Node broadcast on /ws/settings or
// /ws/providers to Go's clients of that channel (G8).
func (s *Server) syncBroadcast(channel string, msg []byte) bool {
	var ch *wshub.Channel
	switch channel {
	case "settings":
		ch = s.settingsChannel()
		if ch != nil {
			s.onNodeSettingsSync(msg)
		}
	case "providers":
		if s.Registry.Enabled(providers.Group) && s.Providers != nil {
			ch = s.Providers.Channel
		}
	}
	if ch == nil {
		return false
	}
	ch.Broadcast(msg, nil)
	if channel == "providers" && s.Providers.Changed != nil {
		s.Providers.Changed()
	}
	return true
}

// onNodeSettingsSync kicks Go's auto-archiver when Node wrote app_settings
// directly (a deferred PUT /api/settings or Node-side write) and broadcast
// settings_updated without running s.Settings.AfterWrite.
func (s *Server) onNodeSettingsSync(msg []byte) {
	if s.trash == nil || !s.Registry.Enabled(threadshttp.Group) {
		return
	}
	v, err := jsonx.Parse(msg)
	if err != nil {
		return
	}
	o, ok := jsonx.AsObject(v)
	if !ok || o.Val("type") != "settings_updated" {
		return
	}
	if data, ok := jsonx.AsObject(o.Val("data")); ok && threadshttp.AutoArchiveDays(data) > 0 {
		s.trash.KickAutoArchive()
	}
}

// sessionRootSetting is general.sessionWorkspaceRoot as it is stored.
func sessionRootSetting(o *jsonx.Object) string {
	if o == nil {
		return ""
	}
	g, ok := jsonx.AsObject(o.Val("general"))
	if !ok {
		return ""
	}
	root, _ := g.Val("sessionWorkspaceRoot").(string)
	return strings.TrimSpace(root)
}

func projectSortUIChanged(previous, current *jsonx.Object) bool {
	readUI := func(o *jsonx.Object, key string) string {
		if o == nil {
			return ""
		}
		u, ok := jsonx.AsObject(o.Val("ui"))
		if !ok || !u.Has(key) {
			return ""
		}
		return string(jsonx.Marshal(u.Val(key)))
	}
	for _, k := range []string{"projectThreadSort", "projectThreadOrder", "projectSidebarOrder", "showLeadChildrenInUnread", leadMuteKey, leadNeedsYouKey} {
		if readUI(previous, k) != readUI(current, k) {
			return true
		}
	}
	return false
}

// syncChildEnv tells Node where to hand its /ws/settings and /ws/providers
// frames (ALMA_GO_SETTINGS_WS_URL, ALMA_GO_PROVIDERS_WS_URL) when Go serves
// the channel with no upstream (G8).
func syncChildEnv(env []string, r *router.Registry, port int) []string {
	owned := r
	if !nodebridge.SyncHubsOwned() {
		owned = router.New("off")
	}
	env = urlChildEnv(env, owned, settings.Group, "ALMA_GO_SETTINGS_WS_URL", port)
	return urlChildEnv(env, owned, providers.Group, "ALMA_GO_PROVIDERS_WS_URL", port)
}

// DB is the shared database (nil until Node is first up).
func (s *Server) DB() *sql.DB {
	s.dbMu.Lock()
	defer s.dbMu.Unlock()
	return s.db
}

func (s *Server) openDB() {
	s.dbMu.Lock()
	defer s.dbMu.Unlock()
	if s.db != nil {
		return
	}
	db, err := store.Open(filepath.Join(s.cfg.DataDir, store.DBFile))
	if err != nil {
		log.Printf("[alma-server] open database: %v (Go routes defer to Node)", err)
		return
	}
	// Before the database is anyone's to use: a lane's first frame after a
	// restart must already find it here.
	if err := s.lanes.Load(context.Background(), db); err != nil {
		log.Printf("[Bots] read the room lanes: %v", err)
	}
	if err := s.sideChats.LoadFrom(context.Background(), db, sidechat.IDs); err != nil {
		log.Printf("[threads] read the side chats: %v", err)
	}
	s.db = db
	go s.backfillLeadParentIds(context.Background(), db)
}

// mcpEvent is an MCP client resource event: broadcast on /ws/mcp-resources
// by Go when it serves the channel (Node's mcp-event only broadcasts it),
// else handed to Node.
func (s *Server) mcpEvent(ctx context.Context, typ string, data *jsonx.Object) error {
	if s.SmallWS.Owned() {
		s.SmallWS.MCPEvent(typ, data)
		return nil
	}
	return s.Bridge.MCPEvent(ctx, typ, data)
}

// memorySleepEvent is a sleep cycle event (B76) on /ws/memory; Node's
// event op only broadcasts it.
func (s *Server) memorySleepEvent(ctx context.Context, typ string, data *jsonx.Object) error {
	if s.SmallWS.Owned() && memories.InGo() {
		s.SmallWS.MemoryEvent(typ, data)
		return nil
	}
	return s.Bridge.MemorySleepEvent(ctx, typ, data)
}

// memoryRebuildProgress hands Node the rebuild state (its isReady reads
// it) and, when Go serves /ws/memory, broadcasts the step after Node took it.
func (s *Server) memoryRebuildProgress(ctx context.Context, progress *jsonx.Object) error {
	if !s.SmallWS.Owned() {
		return s.Bridge.MemoryRebuildProgress(ctx, progress)
	}
	if err := s.Bridge.MemoryRebuildState(ctx, progress, false); err != nil {
		return err
	}
	s.SmallWS.MemoryEvent("memory-rebuild-progress", progress)
	return nil
}

// migrateSchema is G18b: Go creates and migrates the database before the
// Node child starts (internal/schema, the mirror of Node's createTables),
// so the Go routes that read it need not wait for Node to come up. Node's
// own createTables() still runs and finds nothing to do. When a data step
// is left to Node (schema.Result.Pending), or with ALMA_NODE_GEN_SCHEMA=1
// (or _OWNER / _REGISTRY), the database is opened after Node, as before.
func (s *Server) migrateSchema(ctx context.Context) {
	if s.cfg.DataDir != "" {
		s.markStartupDone(false) // a marker a crashed launch left
	}
	if !schema.InGo() || s.cfg.DataDir == "" {
		s.earlyWhy = "schema off"
		return
	}

	res, err := schema.Migrate(ctx, filepath.Join(s.cfg.DataDir, store.DBFile))
	if err != nil {
		log.Printf("[alma-server] migrate database: %v (Node migrates it)", err)
		s.earlyWhy = "migration failed"
		return
	}
	if len(res.Pending) > 0 {
		log.Printf("[alma-server] database: %s left to Node; opened after Node", strings.Join(res.Pending, ", "))
		s.earlyWhy = "schema left: " + res.Pending[0] // a step name of the code
		return
	}
	log.Printf("[alma-server] database migrated in Go (new=%v); opened before Node", res.New)
	s.openDB()
	s.runStartupSteps(ctx)
}

// runStartupSteps is G18c: the database half of Node's post-listen
// startup steps (internal/startup), before the Node child starts; Node's
// own steps then find nothing to do. The threads resetStuckGenerations
// reset are handed to Node's resume pass in a file (startup.ResetEnv).
// ALMA_NODE_GEN_STARTUP=1 (or _OWNER / _REGISTRY): Node runs them all.
func (s *Server) runStartupSteps(ctx context.Context) {
	db := s.DB()
	if !startup.InGo() || db == nil {
		s.earlyWhy = "steps off"
		return
	}
	res := startup.RunWith(ctx, db, time.Now(), s.startupOptions())
	if len(res.Left) > 0 {
		s.earlyWhy = "step left: " + res.Left[0] // G371: a step name of the code
		if res.Why != "" {
			s.earlyWhy += ": " + res.Why // G468: which row check
		}
	}
	s.lazyResets = len(res.Resets)        // G19: Node's resume pass runs them
	s.bootResets = res.Resets             // G51: or Go's, while Node is idle
	s.markStartupDone(len(res.Left) == 0) // G18d
	if err := startup.WriteResets(filepath.Join(s.cfg.DataDir, startup.ResetFile), res.Resets); err != nil {
		log.Printf("[alma-server] startup handoff: %v", err)
	}
	if len(res.Left) > 0 {
		log.Printf("[alma-server] startup steps: %s left to Node", strings.Join(res.Left, ", "))
	}
	// G23: Node's initializeDefaultWorkspace (after its startup steps); a
	// lazy Node may never run it. The row comes before anything the user
	// makes, as in Node. The insert is conditional, so Node's own run
	// finds it. Kill switch ALMA_NODE_GEN_DEFAULT_WS=1 (chanops).
	if s.cfg.DataDir != "" && chanops.DefaultWorkspaceInGo() {
		if _, err := chanops.DefaultWorkspace(ctx, db, s.cfg.DataDir); err != nil {
			log.Printf("[alma-server] default workspace: %v", err)
		}
	}
}

// waitReady waits for the Node child and the database.
func (s *Server) waitReady(ctx context.Context) error {
	return s.Child.WaitReady(ctx)
}

// nodeWait is waitReady for a request about to reach Node (the proxy, a
// bridge call), then awaitHandovers.
func (s *Server) nodeWait(ctx context.Context) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	s.awaitHandovers(ctx)
	return nil
}

// awaitHandovers (G19 + G7 part 6): after a lazy wake, a WebSocket client
// Go took while Node was idle (/ws/threads in Go's local hub, /ws/memory,
// /ws/skills, /ws/mcp-resources, /ws/settings and /ws/providers when they
// have a Node upstream) gets Node's broadcasts only once the channel's
// upstream has connected; a request reaching Node first waits for those
// (wshub.Channel.AwaitHandover), or what Node broadcasts for it
// (thread_created, message_added, …) reaches none of them.
func (s *Server) awaitHandovers(ctx context.Context) {
	if !s.lazy() {
		return
	}
	if s.Threads != nil {
		s.Threads.AwaitHandover(ctx)
	}
	if s.SmallWS.Owned() {
		s.SmallWS.Memory.AwaitHandover(ctx)
		s.SmallWS.Skills.AwaitHandover(ctx)
		s.SmallWS.MCP.AwaitHandover(ctx)
	}
	s.SettingsW.AwaitHandover(ctx)
	if s.Iab != nil {
		s.Iab.AwaitHandover(ctx)
	}
	s.TeamWS.AwaitHandover(ctx)
	if s.Providers != nil {
		s.Providers.Channel.AwaitHandover(ctx)
	}
	s.awaitPersonal(ctx) // G38a: Node holds the agent Go attached
}

// Booting marks the launch's lazyBoot as pending before the listener
// serves (G285): Serve and Run start together, so a route that came
// before Run's first line (the desktop app connects at once) found no boot
// pending and woke Node for a service the boot then attached in Go.
func (s *Server) Booting() { s.bootPending.Store(true) }

// Run starts the child and the WebSocket upstreams; it returns when ctx
// ends, after the child has stopped.
func (s *Server) Run(ctx context.Context) error {
	s.parkCtx.Store(&ctx)
	s.bootPending.Store(true)
	s.migrateSchema(ctx)
	s.lazyBoot(ctx) // G19: start Node now only when this launch needs it
	s.bootPending.Store(false)
	s.parkerStart(ctx)  // G245: an unused Node is parked again
	s.herdrGoStart(ctx) // G136
	s.resumeRoomLanes(ctx)
	if s.swarms != nil {
		s.swarms.Start() // G158
	}
	if s.leads != nil {
		s.leads.Start() // G159
	}
	if s.legion != nil {
		s.legion.Start() // G160
	}
	if s.boards != nil {
		s.boards.Start() // G162
	}
	s.bgResumeHandover(ctx)
	if s.Registry.Enabled(webhooks.Group) {
		s.Webhooks.Start()
	}
	if s.Registry.Enabled(settings.Group) {
		go s.SettingsW.RunUpstream(ctx)
	}
	s.SmallWS.Run(ctx)
	threads.Run(ctx, s.Registry, s.Threads)
	go s.Providers.Run(ctx)
	go s.runRelaySync(ctx) // G37
	go s.runRelayRenew(ctx)
	go s.runMacNotify(ctx) // G38b
	go func() {            // the models.dev (and AIHubMix) catalogs, as Node's startup prewarms them
		if s.goReady(ctx) == nil {
			s.Caps.Prewarm(ctx)
		}
	}()
	if startup.InGo() && os.Getenv("ALMA_NO_BG_FTS_INDEX") != "1" {
		go func() {
			if s.goReady(ctx) != nil {
				return
			}
			// Yield briefly after listen so first paint and immediate UI reads
			// never contend with one-time FTS5 map/trigram backfills.
			timer := time.NewTimer(2 * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			startup.RunDeferredFTSIndexes(ctx, s.DB())
		}()
	}
	if s.Registry.Enabled(refs.Group) {
		go s.Refs.RunScratchClock(ctx, s.goReady, 0)
	}
	if s.Registry.Enabled(archiver.Group) {
		go s.Archive.Run(ctx, s.goReady)
	}
	if s.Registry.Enabled(usage.MigrationGroup) {
		go s.UsageMig.Run(ctx, s.goReady)
	}
	if s.trash != nil && s.lazy() && s.Registry.Enabled(threadshttp.TrashGroup) {
		go s.trash.RunTrashSweep(ctx, s.goReady, s.nodeIdle) // G23: the 30-day sweep while Node is idle
	}
	if s.Registry.Enabled(memories.Group) && s.MemSleep != nil {
		go s.MemSleep.RunScheduler(ctx, s.goReady)
	}
	if s.Registry.Enabled(soulgrow.Group) && s.soulGrow != nil {
		go s.soulGrow.RunScheduler(ctx, s.goReady)
	}
	if s.trash != nil && s.Registry.Enabled(threadshttp.Group) {
		go s.trash.RunAutoArchive(ctx, s.goReady, func(ctx context.Context) (float64, error) {
			st, err := s.Settings.Stored(ctx)
			if err != nil {
				return 0, err
			}
			return threadshttp.AutoArchiveDays(st), nil
		})
	}
	if s.trash != nil && s.trash.RemoveWorktree != nil && s.Registry.Enabled(threadshttp.Group) {
		go s.trash.RunWorktreeCleanup(ctx, s.goReady, func(ctx context.Context) bool { // G336
			st, err := s.Settings.Stored(ctx)
			return err == nil && threadshttp.AutoCleanupWorktrees(st)
		})
	}
	if s.Registry.Enabled(plugins.Group) && s.Plugins != nil {
		go s.Plugins.Run(ctx, s.pluginsCheckReady) // B94
	}
	if s.telegramBotGo() {
		go func() { // G39: the boot's initializeTelegramBot
			if s.goReady(ctx) == nil {
				s.TelegramBrain.Boot()
			}
		}()
	}
	if s.weixinBotGo() {
		go func() { // G45: the boot's initializeWeixinBot
			if s.goReady(ctx) == nil {
				s.WeixinBrain.Boot()
			}
		}()
	}
	if s.Workspaces != nil && s.Registry.Enabled(workspaces.Group) {
		go func() { // the chat folder was moved while Alma was closed
			if s.goReady(ctx) == nil {
				s.Workspaces.FollowRoot(ctx, "")
			}
		}()
	}
	go func() { // #960: the DingTalk robot, when it is set up
		if s.goReady(ctx) == nil {
			s.Dingtalk.Boot()
		}
	}()
	if s.raftGo() {
		go func() { // G284: the boot's initializeRaftBot
			if s.goReady(ctx) == nil {
				s.Raft.Boot()
			}
		}()
	}
	if s.DiscordBrain != nil && s.DiscordBrain.BotInGo() {
		go func() { // G21b: the boot's initializeDiscordBot
			if s.goReady(ctx) == nil {
				s.DiscordBrain.Boot()
			}
		}()
	}
	if s.FeishuBrain != nil && s.FeishuBrain.BotInGo() {
		go func() { // G21a: the boot's initializeFeishuBot('feishu' / 'lark')
			if s.goReady(ctx) == nil {
				s.FeishuBrain.Boot()
			}
		}()
	}
	if gatewayLimitsRegistry(s.Registry).Enabled(providers.Group) { // G19b: 9bf95173f's startGatewayLimitsRefresh
		go (&providers.GatewayLimits{Service: s.Providers, ResolveSystemProxy: s.systemProxy}).Run(ctx, s.goReady)
	}
	// The Node child stops side by side with the Go services (it is bounded
	// by its StopTimeout): a quit is over in the time Node's own shutdown
	// takes, not in the sum of every stop.
	s.startSelfUpdateGo() // G182
	childCtx, stopChild := context.WithCancel(ctx)
	defer stopChild()
	childErr := make(chan error, 1)
	go func() { childErr <- s.Child.Run(childCtx) }()
	var err error
	select {
	case err = <-childErr:
		s.stopServices(shutdownBudget)
	case <-ctx.Done():
		s.stopServices(shutdownBudget)
		err = <-childErr
	case <-s.su.relaunch: // G182: a new version is in place; the launcher starts it
		stopChild()
		s.stopServices(shutdownBudget)
		<-childErr
		err = nodechild.ErrRelaunch
	}
	return err
}

// shutdownBudget bounds the services' stops once the server is told to go.
// Node's headless entry is gone within 4 s of SIGTERM (its chat bots' 4 s
// and computer use's 2 s, side by side: server-entry.ts), and the desktop
// app SIGKILLs its sidecar 5 s after asking (desktop-native fa6Stop), which
// would skip the database close below.
var shutdownBudget = 3 * time.Second

// stopServices stops every service side by side (a pair that depends on
// each other in order), then closes the database: once all are done, or
// once budget is spent, naming what is still stopping.
func (s *Server) stopServices(budget time.Duration) {
	cutOff := s.runningThreads() // before anything below ends them (g51_keep.go)
	var (
		mu      sync.Mutex
		pending = map[string]time.Time{}
		wg      sync.WaitGroup
	)
	stop := func(name string, fns ...func()) {
		mu.Lock()
		pending[name] = time.Now()
		mu.Unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, fn := range fns {
				fn()
			}
			mu.Lock()
			if d := time.Since(pending[name]); d >= 500*time.Millisecond {
				log.Printf("[alma-server] shutdown: %s took %v", name, d.Round(time.Millisecond))
			}
			delete(pending, name)
			mu.Unlock()
		}()
	}
	stop("bun", s.Bun.Close)         // a bun child outlives nothing it was started for
	stop("shells", turns.KillShells) // Go-run Bash shells end with the app, as Node's did
	if s.Webhooks != nil {
		stop("webhooks", s.Webhooks.Close)
	}
	stop("recorder", s.recorderClose)     // G24: the recorder's last writes land before the database closes
	stop("pip", s.pipClose)               // G164: the PiP pump and its daemon client
	stop("self-update", s.selfUpdateStop) // G182
	stop("browser", s.serverBrowserClose) // the server's own browser writes its cookies and goes
	if s.ACP != nil {
		stop("acp", s.ACP.CleanupAll) // cleanupAllSessions: no agent outlives the app
	}
	if s.MCP != nil {
		stop("mcp", s.MCP.StopAll)
	}
	if s.Cron != nil {
		// Its last writes land before the database closes.
		stop("cron", s.Cron.Stop, func() { s.Cron.Drain(budget) })
	}
	if s.Heartbeat != nil {
		stop("heartbeat", s.Heartbeat.Stop)
	}
	if s.Email != nil {
		stop("email", s.Email.StopAll) // the runners' last writes land before the database closes
	}
	if s.Terminal != nil {
		stop("terminal", s.Terminal.Shutdown)
	}
	if s.Relay != nil {
		stop("relay", func() {
			if s.RelaySync != nil {
				s.RelaySync.Close()
			}
			s.Relay.Close()
		})
	}
	if s.swarms != nil {
		stop("swarms", s.swarms.Stop) // G158
	}
	if s.boards != nil {
		stop("boards", s.boards.Stop) // G162
	}
	if s.legion != nil {
		stop("legion", s.legion.Stop) // G160
	}
	if s.leads != nil {
		stop("leads", s.leads.Stop) // G159
	}
	if s.herdrRT != nil {
		stop("herdr", s.herdrRT.Stop) // G136
	}
	if s.TeamHost != nil {
		stop("team", s.TeamHost.Close)
	}
	if s.TelegramBrain != nil || s.Telegram != nil {
		stop("telegram", func() {
			if s.TelegramBrain != nil {
				s.TelegramBrain.Close()
			}
		}, func() {
			if s.Telegram != nil {
				s.Telegram.Close()
			}
		})
	}
	if s.DiscordBrain != nil || s.Discord != nil {
		stop("discord", func() {
			if s.DiscordBrain != nil {
				s.DiscordBrain.Close()
			}
		}, func() {
			if s.Discord != nil {
				s.Discord.Close()
			}
		})
	}
	if s.FeishuBrain != nil {
		stop("feishu", s.FeishuBrain.Close)
	}
	if s.WeixinBrain != nil {
		stop("weixin", s.WeixinBrain.Close)
	}
	if s.PluginChats != nil {
		stop("plugin-channels", s.PluginChats.Close)
	}
	if s.Raft != nil {
		stop("raft", s.Raft.Close)
	}
	if s.Dingtalk != nil {
		stop("dingtalk", s.Dingtalk.Close)
	}
	if s.Chrome != nil {
		stop("chrome", s.Chrome.Close)
	}
	if s.Archive != nil {
		stop("archiver", s.Archive.Stop, s.Archive.Wait) // a pass's reads end before the database closes
	}
	if s.UsageMig != nil {
		stop("usage migration", s.UsageMig.Wait) // a migration stops at its next batch once ctx ends
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(budget):
		mu.Lock()
		names := make([]string, 0, len(pending))
		for n := range pending {
			names = append(names, n)
		}
		mu.Unlock()
		sort.Strings(names)
		log.Printf("[alma-server] shutdown: still stopping %s after %v; closing the database", strings.Join(names, ", "), budget)
	}
	s.closeDatabase(cutOff)
}

var internalPrefix = lazyre.New(`(?i)^/+__alma_go(/|$)`)

// ServeHTTP routes one request. A keyed one (a phone's send, retried
// after its tunnel dropped) runs once; its retries get the same answer.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if originguard.Refuse(w, r) {
		return // a web page, not a program of this computer
	}
	originguard.Seal(w.Header(), r)
	if idempotent.Applies(r) && !internalPrefix.MatchString(r.URL.Path) {
		idempotent.Default.Serve(w, r, http.HandlerFunc(s.serve))
		return
	}
	s.serve(w, r)
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	// A Node bridge call made for a chat names it as x-session-id: the model
	// calls Go makes for it (skill / tool analysis, memory retrieval) name the
	// same chat, as Node's runInLlmSession does (llm-session.ts).
	if id := r.Header.Get("X-Session-Id"); id != "" && strings.HasPrefix(r.URL.Path, "/__alma_go/") && s.fromNode(r) {
		r = r.WithContext(llmsession.With(r.Context(), id))
	}
	if r.Method == http.MethodPost && r.URL.Path == nodebridge.SyncBroadcastPath && s.fromNode(r) {
		nodebridge.ServeSyncBroadcast(w, r, s.syncBroadcast)
		return
	}
	if s.Bridge != nil && r.Method == http.MethodPost && r.URL.Path == nodebridge.PluginSetPath && s.fromNode(r) {
		s.Bridge.ServePluginSet(w, r)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == systemProxyPath && s.fromNode(r) {
		s.serveSystemProxy(w, r) // G359
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == pluginLivePath && s.fromNode(r) {
		s.servePluginLive(w, r) // G46b
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == herdrsock.Path && s.fromNode(r) {
		herdrsock.Serve(w, r)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == herdrStatePath && s.fromNode(r) {
		s.serveHerdrState(w, r) // G144
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == herdrBoardPath && s.fromNode(r) {
		s.serveHerdrBoard(w, r) // G145
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == leadNodePath && s.fromNode(r) {
		s.serveLeadNode(w, r) // G159
		return
	}
	if s.MCP != nil && r.Method == http.MethodPost && r.URL.Path == mcpclient.BridgePath && s.fromNode(r) {
		s.MCP.ServeBridge(w, r)
		return
	}
	// Node starts its cron and heartbeat services right after listen(),
	// which can beat the child's ready signal (OnReady opens the
	// database): the database Node already migrated is opened here first,
	// or the scheduler would start without settings and threads.
	if s.parkedStop(w, r) { // G240
		return
	}
	if s.Cron != nil && r.Method == http.MethodPost && r.URL.Path == cron.NodeBridgePath && s.fromNode(r) {
		s.openDB()
		s.Cron.ServeNode(w, r)
		return
	}
	if s.Heartbeat != nil && r.Method == http.MethodPost && r.URL.Path == heartbeat.NodeBridgePath && s.fromNode(r) {
		s.openDB()
		s.Heartbeat.ServeNode(w, r)
		return
	}
	if s.Email != nil && r.Method == http.MethodPost && r.URL.Path == email.NodeBridgePath && s.fromNode(r) {
		s.openDB() // Node's startRunners() can beat the ready signal too
		s.Email.ServeNode(w, r)
		return
	}
	if s.Terminal != nil && r.Method == http.MethodPost && r.URL.Path == terminal.NodeBridgePath && s.fromNode(r) {
		s.Terminal.ServeNode(w, r)
		return
	}
	if s.RearviewLedger != nil && r.Method == http.MethodPost && r.URL.Path == rearview.NodeBridgePath && s.fromNode(r) {
		s.RearviewLedger.ServeNode(w, r)
		return
	}
	if s.ClaudeSub != nil && r.Method == http.MethodPost && r.URL.Path == claudesub.NodeBridgePath && s.fromNode(r) {
		s.openDB() // the network settings
		s.ClaudeSub.ServeNode(w, r)
		return
	}
	if s.stopGate != nil && r.Method == http.MethodPost && r.URL.Path == turns.StopGatePath && s.fromNode(r) {
		s.stopGate.ServeStopGate(w, r)
		return
	}
	if s.compactor != nil && r.Method == http.MethodPost && r.URL.Path == turns.CompactManualPath && s.fromNode(r) {
		s.openDB() // the summary call's usage row
		s.compactor.ServeCompactManual(w, r)
		return
	}
	if s.subagents != nil && r.Method == http.MethodPost && (r.URL.Path == turns.SubagentRunPath || r.URL.Path == turns.SubagentReplyPath) && s.fromNode(r) {
		s.openDB()
		if r.URL.Path == turns.SubagentRunPath {
			s.subagents.ServeSubagent(w, r)
		} else {
			s.subagents.ServeSubagentReply(w, r)
		}
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == turns.SubagentControlPath && s.fromNode(r) {
		turns.ServeSubagentControl(w, r)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == turns.ShellNodePath && s.fromNode(r) {
		turns.ServeShellNode(w, r)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == turns.SecretRefsPath && s.fromNode(r) { // G256
		turns.ServeSecretRefs(w, r)
		return
	}
	if s.taskMirror != nil && r.Method == http.MethodPost && r.URL.Path == tasks.MirrorPath && s.fromNode(r) {
		s.taskMirror.ServeHTTP(w, r)
		return
	}
	if s.titles != nil && r.Method == http.MethodPost && r.URL.Path == threadshttp.TitleSchedulePath && s.fromNode(r) {
		s.openDB()
		s.titles.ServeTitleSchedule(w, r)
		return
	}
	if s.slugs != nil && r.Method == http.MethodPost && r.URL.Path == threadshttp.SlugPath && s.fromNode(r) {
		s.openDB()
		s.slugs.ServeSlug(w, r)
		return
	}
	if s.snapshots && r.Method == http.MethodPost && r.URL.Path == threadshttp.SnapshotPath && s.fromNode(r) {
		threadshttp.ServeSnapshot(w, r)
		return
	}
	if s.worktrees != nil && r.Method == http.MethodPost && r.URL.Path == threadshttp.WorktreePath && s.fromNode(r) {
		s.openDB()
		s.worktrees.ServeWorktree(w, r)
		return
	}
	if s.goals != nil && r.Method == http.MethodPost && r.URL.Path == threadshttp.GoalNodePath && s.fromNode(r) {
		s.openDB()
		s.goals.ServeGoalNode(w, r)
		return
	}
	if s.imageGen != nil && r.Method == http.MethodPost && r.URL.Path == threadshttp.ImageGenPath && s.fromNode(r) {
		s.openDB()
		s.imageGen.ServeImageGen(w, r)
		return
	}
	if s.analysis != nil && r.Method == http.MethodPost && r.URL.Path == toolanalysis.NodeBridgePath && s.fromNode(r) {
		s.openDB()
		s.analysis.ServeHTTP(w, r)
		return
	}
	if s.Skills != nil && r.Method == http.MethodPost && r.URL.Path == skills.TurnPath && s.fromNode(r) {
		s.Skills.ServeTurn(w, r)
		return
	}
	if s.turnTools != nil && r.Method == http.MethodPost && r.URL.Path == turnkeys.TurnPath && s.fromNode(r) {
		s.openDB()
		s.turnTools.ServeHTTP(w, r)
		return
	}
	if s.Workspaces != nil && r.Method == http.MethodPost && r.URL.Path == workspaces.TurnProjectPath && s.fromNode(r) {
		s.openDB()
		s.Workspaces.ServeTurnProject(w, r)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == taskresolve.Path && s.fromNode(r) {
		s.openDB()
		s.taskResolver().ServeHTTP(w, r)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == turnrefs.Path && s.fromNode(r) {
		s.openDB()
		(&turnrefs.Service{DB: s.DB, Agents: s.Settings.ManagedAgents}).ServeHTTP(w, r)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == turns.ProviderOptionsPath && s.fromNode(r) {
		turns.ServeProviderOptions(w, r)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == turns.MaxOutputTokensPath && s.fromNode(r) {
		turns.ServeMaxOutputTokens(w, r)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == turns.AttemptCompletionPath && s.fromNode(r) {
		turns.ServeAttemptCompletion(w, r)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == turns.HistoryPath && s.fromNode(r) {
		turns.ServeHistory(w, r)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == turns.HummingbirdPath && s.fromNode(r) {
		turns.ServeHummingbird(w, r)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == ptcstats.RecordPath && s.fromNode(r) {
		ptcstats.ServeRecord(w, r) // G3c step 4b: the file's one writer
		return
	}
	if s.compactPersist != nil && r.Method == http.MethodPost && r.URL.Path == threadshttp.CompactPersistPath && s.fromNode(r) {
		s.compactPersist.ServeCompactPersist(w, r)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == turns.CompactDecidePath && s.fromNode(r) {
		turns.ServeCompactDecide(w, r)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == turns.ThinkingLedgerPath && s.fromNode(r) {
		turns.ServeThinkingLedger(w, r) // G4a
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == activity.TurnContextPath && s.fromNode(r) {
		activity.ServeTurnContext(w, r, s.DB(), time.Now())
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == turnprompt.ChannelPath && s.fromNode(r) {
		turnprompt.ServeChannel(w, r)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == turnprompt.GuidePath && s.fromNode(r) {
		s.openDB()
		g := &turnprompt.Guide{}
		if s.Refs != nil {
			g.Clues = s.Refs.TodayCluePrompt
		}
		g.ServeHTTP(w, r)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == turnprompt.BridgePath && s.fromNode(r) {
		s.openDB()
		(&turnprompt.Bridge{DB: s.DB, Bot: s.threadBotPrompt}).ServeHTTP(w, r)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == mood.BridgePath && s.fromNode(r) {
		s.openDB()
		(&mood.Bridge{DB: s.DB}).ServeHTTP(w, r)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == persona.BridgePath && s.fromNode(r) {
		persona.ServeHTTP(w, r)
		return
	}
	if s.analysis != nil && r.Method == http.MethodPost && r.URL.Path == toolanalysis.SkillBridgePath && s.fromNode(r) {
		s.openDB()
		s.analysis.ServeSkills(w, r)
		return
	}
	if s.memories != nil && r.Method == http.MethodPost && r.URL.Path == memories.RetrievalPath && s.fromNode(r) {
		s.openDB()
		s.memories.ServeRetrieval(w, r)
		return
	}
	if s.Questions != nil && r.Method == http.MethodPost && r.URL.Path == userquestion.NodeBridgePath && s.fromNode(r) {
		s.Questions.ServeNode(w, r)
		return
	}
	if s.Approvals != nil && r.Method == http.MethodPost && r.URL.Path == toolapproval.NodeBridgePath && s.fromNode(r) {
		s.Approvals.ServeNode(w, r)
		return
	}
	if s.ACP != nil && r.Method == http.MethodPost && r.URL.Path == acphost.NodeBridgePath && s.fromNode(r) {
		s.ACP.ServeNode(w, r)
		return
	}
	if s.Copilot != nil && r.Method == http.MethodPost && r.URL.Path == copilot.NodeBridgePath && s.fromNode(r) {
		s.openDB()
		s.Copilot.ServeNode(w, r)
		return
	}
	if s.Relay != nil && r.Method == http.MethodPost && r.URL.Path == mobilerelay.NodeBridgePath && s.fromNode(r) {
		s.openDB() // the relay dial reads the network settings
		s.Relay.ServeNode(w, r)
		return
	}
	if s.TeamHost != nil && r.Method == http.MethodPost && r.URL.Path == teamhost.NodeBridgePath && s.fromNode(r) {
		s.openDB() // the relay dial reads the network settings
		s.TeamHost.ServeNode(w, r)
		return
	}
	if s.TelegramBrain != nil && s.Registry.Enabled(telegram.Group) && r.Method == http.MethodPost && r.URL.Path == telegrambridge.Path && s.fromNode(r) {
		s.openDB()
		s.TelegramBrain.ServeNode(w, r)
		return
	}
	if s.Telegram != nil && s.Registry.Enabled(telegram.Group) && (r.URL.Path == telegram.NodeBridgePath || r.URL.Path == telegram.WirePath) && s.fromNode(r) {
		s.openDB() // the requests read the network settings
		if r.URL.Path == telegram.WirePath {
			s.Telegram.ServeWire(w, r)
		} else if r.Method == http.MethodPost {
			s.Telegram.ServeNode(w, r)
		} else {
			http.NotFound(w, r)
		}
		return
	}
	if s.Crystal != nil && s.Registry.Enabled(crystal.Group) && r.URL.Path == crystal.NodeBridgePath && s.fromNode(r) {
		s.openDB()
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		s.Crystal.ServeNode(w, r)
		return
	}
	if s.Refs != nil && refs.RecipesEnabled() && s.Registry.Enabled(refs.Group) && r.URL.Path == refs.RecipesNodePath && s.fromNode(r) {
		s.openDB()
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		s.Refs.ServeRecipesNode(w, r)
		return
	}
	if s.Briefs != nil && s.Registry.Enabled(threadbriefs.Group) && r.URL.Path == threadbriefs.NodeBridgePath && s.fromNode(r) {
		s.openDB()
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		s.Briefs.ServeNode(w, r)
		return
	}
	if s.Activity != nil && s.Registry.Enabled(activity.Group) && r.URL.Path == activity.NodeBridgePath && s.fromNode(r) {
		s.openDB()
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		s.Activity.ServeNode(w, r)
		return
	}
	if s.Personal != nil && s.Registry.Enabled(personal.Group) && r.URL.Path == personal.NodeBridgePath && s.fromNode(r) {
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		s.Personal.ServeNode(w, r)
		return
	}
	if s.PluginChats != nil && r.Method == http.MethodPost && r.URL.Path == pluginchannels.Path && s.fromNode(r) {
		s.openDB()
		s.PluginChats.ServeNode(w, r)
		return
	}
	if s.WeixinBrain != nil && s.Registry.Enabled(weixin.Group) && r.Method == http.MethodPost && r.URL.Path == weixinbridge.Path && s.fromNode(r) {
		s.openDB()
		s.WeixinBrain.ServeNode(w, r)
		return
	}
	if s.FeishuBrain != nil && s.Registry.Enabled(feishu.Group) && r.Method == http.MethodPost && r.URL.Path == feishubridge.Path && s.fromNode(r) {
		s.openDB()
		s.FeishuBrain.ServeNode(w, r)
		return
	}
	if s.DiscordBrain != nil && s.Registry.Enabled(discord.Group) && r.Method == http.MethodPost && r.URL.Path == discordbridge.Path && s.fromNode(r) {
		s.openDB()
		s.DiscordBrain.ServeNode(w, r)
		return
	}
	if s.Discord != nil && s.Registry.Enabled(discord.Group) && (r.URL.Path == discord.NodeBridgePath || r.URL.Path == discord.WirePath) && s.fromNode(r) {
		s.openDB() // the requests read the network settings
		if r.URL.Path == discord.WirePath {
			s.Discord.ServeWire(w, r)
		} else if r.Method == http.MethodPost {
			s.Discord.ServeNode(w, r)
		} else {
			http.NotFound(w, r)
		}
		return
	}
	if s.Archive != nil && s.Registry.Enabled(archiver.Group) && r.Method == http.MethodPost && r.URL.Path == archiver.NodeBridgePath && s.fromNode(r) {
		s.Archive.ServeNode(w, r)
		return
	}
	if s.Chrome != nil && r.Method == http.MethodPost && r.URL.Path == chromerelay.NodeBridgePath && s.fromNode(r) {
		s.openDB() // the token is in the settings row
		s.Chrome.ServeNode(w, r)
		return
	}
	if s.Iab != nil && r.Method == http.MethodPost && r.URL.Path == iabhost.NodeBridgePath && s.fromNode(r) {
		s.Iab.ServeNode(w, r)
		return
	}
	// The bridge is Go↔Node only.
	if internalPrefix.MatchString(r.URL.Path) {
		http.NotFound(w, r)
		return
	}
	if isWebSocket(r) {
		// Node matched its terminal socket on the URL's pathname prefix.
		if s.termWS != nil && terminal.IsTerminalSocket(r) {
			s.termWS.ServeHTTP(w, r)
			return
		}
		// B33: the output socket of an execution Go started; Node keeps
		// every other id (its PTC tool's) and the revoked-device close.
		if p := terminal.Pathname(r.RequestURI); strings.HasPrefix(p, bun.WSPrefix) && s.Registry.Enabled(bun.Group) {
			if id := strings.Replace(p, bun.WSPrefix, "", 1); s.Bun.Owns(id) && !s.revoked(r.Context(), r.Header) {
				if isPhoneRequest(r.Header) {
					s.Bridge.PhoneSeen()
				}
				s.Bun.ServeWS(w, r, id)
				return
			}
		}
		// B37: Node matched the extension's socket on the URL's pathname.
		if s.Chrome != nil && terminal.Pathname(r.RequestURI) == chromerelay.WSPath {
			if isPhoneRequest(r.Header) {
				s.Bridge.PhoneSeen()
			}
			s.Chrome.ServeHTTP(w, r)
			return
		}
		if s.chromeLiveSocket(w, r) { // G198: the Remote Browser
			return
		}
		if s.simulatorSocket(w, r) { // G199: an iOS simulator's screen
			return
		}
		if s.screenLiveSocket(w, r) { // G201e2: the phone's Screen tab
			return
		}
		if s.iabRTCSocket(w, r) { // G205: the bridge window's socket, refused
			return
		}
		// B66: the native app's in-app browser host, and the phone's live
		// browser while it is connected (Node matched both on the pathname).
		if s.Iab != nil {
			p := terminal.Pathname(r.RequestURI)
			thread, ok := "", p == iabhost.HostPath
			if !ok && strings.HasPrefix(p, iabhost.PhonePrefix) && s.Iab.Connected() {
				thread, ok = iabhost.DecodeComponent(p[len(iabhost.PhonePrefix):])
			}
			if ok {
				if isPhoneRequest(r.Header) {
					s.Bridge.PhoneSeen()
				}
				if p == iabhost.HostPath {
					s.Iab.ServeHost(w, r)
				} else {
					s.Iab.ServePhone(w, r, thread)
				}
				return
			}
		}
		// G23: /ws/team while Node is idle (otherwise Node's, below).
		if s.TeamWS != nil && terminal.Pathname(r.RequestURI) == teamws.Path && s.TeamWS.TryServe(w, r) {
			return
		}
		// handleHerdrRemoteSocket matched the URL's pathname on its prefix
		// (ALMA_NODE_HERDR_REMOTE_WS=1 keeps it in Node).
		if s.herdrRem != nil && herdrremote.WSEnabled() && s.Registry.Enabled(herdrremote.Group) {
			if p := terminal.Pathname(r.RequestURI); herdrremote.OwnsSocket(r, p) {
				if isPhoneRequest(r.Header) {
					s.Bridge.PhoneSeen()
				}
				s.herdrRem.ServeWS(w, r, p, s.revoked(r.Context(), r.Header))
				return
			}
		}
		// A desktop connected from elsewhere browses through this
		// computer's network (nettunnel).
		if terminal.Pathname(r.RequestURI) == nettunnel.Path {
			nettunnel.Serve(w, r, s.revoked(r.Context(), r.Header))
			return
		}
		if rt := s.Registry.LookupWS(r); rt != nil {
			if isPhoneRequest(r.Header) {
				s.Bridge.PhoneSeen()
			}
			rt.Handler.ServeHTTP(w, r)
			return
		}
		if s.herdrSocketGo(w, r) { // G136: herdr on Go
			return
		}
		if s.herdrSocketIdle(w, r) { // G57: /ws/herdr while Node is idle
			return
		}
		if s.pluginsSocketIdle(w, r) { // G46: the plugin UI host while Node is idle
			return
		}
		if s.nodeUnknownSocket(w, r) { // G23: no Node handler takes it
			return
		}
		proxy.Trace("ws", r)
		s.Proxy.ServeHTTP(w, r)
		return
	}
	rt := s.Registry.Lookup(r)
	if rt == nil {
		if s.nodeUnknownRoute(w, r) { // G23: no Node route takes it
			return
		}
		proxy.Trace("unmatched", r)
		s.Proxy.ServeHTTP(w, r)
		return
	}
	var body []byte
	var over bool
	if rt.WantBody {
		var err error
		body, over, err = httpx.ReadBody(r, httpx.BodyLimit)
		if err != nil {
			return // the client went away mid-body
		}
	}
	// The Express middleware every Node route runs behind.
	if s.revoked(r.Context(), r.Header) {
		if isPhoneRequest(r.Header) {
			s.Bridge.PhoneSeen()
		}
		httpx.Error(w, r, http.StatusForbidden, "device_revoked")
		return
	}
	if rt.Group != health.Group { // health answers "starting" itself
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		err := s.goReady(ctx) // G18d: a Go route reaches Node only through the bridge, which waits
		if err == nil {
			if !s.lazyIdleRoute(r, rt.Group) { // G22: reads answered while Node is idle
				err = s.lazyRoute(ctx, rt.Group) // G19: cron, heartbeat, personal wait for Node's start
			}
		}
		cancel()
		if err != nil {
			if r.Context().Err() == nil {
				httpx.Error(w, r, http.StatusServiceUnavailable, "Alma server is starting")
			}
			return
		}
	}
	if isPhoneRequest(r.Header) {
		s.Bridge.PhoneSeen()
	}
	err := rt.Handler(w, r, body, over)
	if errors.Is(err, httpx.ErrDefer) {
		if s.herdrDeferNotFound(w, r, body, over) { // G401: Node mounts no herdr route
			return
		}
		proxy.Trace("defer", r)
		if why := httpx.DeferWhy(err); why != "" { // G349: into the wake reason
			r = r.WithContext(httpx.WithDeferWhy(r.Context(), why))
		}
		s.Proxy.ServeHTTP(w, r)
		return
	}
	if err != nil {
		log.Printf("[alma-server] %s %s: %v", r.Method, r.URL.Path, err)
		httpx.Error(w, r, http.StatusInternalServerError, err.Error())
	}
}

// admitWS runs Node's connection checks for a Go-owned WebSocket.
func (s *Server) admitWS(c *wshub.Client) bool {
	if s.revoked(c.Request.Context(), c.Request.Header) {
		c.Close(4403, "device_revoked")
		return false
	}
	return true
}

func isWebSocket(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket") && headerHasToken(r.Header, "Connection", "upgrade")
}

func headerHasToken(h http.Header, name, token string) bool {
	for _, v := range h.Values(name) {
		for _, t := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(t), token) {
				return true
			}
		}
	}
	return false
}

var (
	iosClientRe = lazyre.New(`(?i)^ios\b`)
	cfNetworkRe = lazyre.New(`\bCFNetwork/[\d.]+ Darwin/`)
	deviceIDRe  = lazyre.New(`^[A-Za-z0-9-]{8,64}$`)
)

// isPhoneRequest ports electron/mobile-client-presence.ts.
func isPhoneRequest(h http.Header) bool {
	if c := h.Values("X-Alma-Client"); len(c) > 0 && iosClientRe.MatchString(strings.Join(c, ", ")) {
		return true
	}
	ua := h.Get("User-Agent")
	return ua != "" && cfNetworkRe.MatchString(ua)
}

// revoked ports mobilePush.isRevoked for the x-alma-device header.
func (s *Server) revoked(ctx context.Context, h http.Header) bool {
	v := h.Values("X-Alma-Device")
	if len(v) == 0 {
		return false
	}
	id := strings.Join(v, ", ")
	if !deviceIDRe.MatchString(id) {
		return false
	}
	db := s.DB()
	if db == nil {
		return false
	}
	var one int
	err := db.QueryRowContext(ctx, `SELECT 1 FROM mobile_revoked_devices WHERE key = ?`, "device:"+id).Scan(&one)
	return err == nil
}

// childEnvValue is process.env[key] in the Node child (the last entry wins,
// as in exec).
func childEnvValue(env []string, key string) string {
	v := ""
	for _, kv := range env {
		if k, val, ok := strings.Cut(kv, "="); ok && k == key {
			v = val
		}
	}
	return v
}

// taskResolver reads the settings and workspaces services when it is
// built (they are set up after the turn runner).
func (s *Server) taskResolver() *taskresolve.Resolver {
	tr := &taskresolve.Resolver{DB: s.DB}
	if s.Settings != nil {
		tr.Agents = s.Settings.ManagedAgents
	}
	if s.Workspaces != nil {
		tr.Boundary = s.Workspaces.AgentBoundary
	}
	return tr
}

// resolveTurnTask is turns.Runner.TaskResolve over taskresolve.
func (s *Server) resolveTurnTask(ctx context.Context, in turns.TaskResolveInput) (*turns.TaskResolveResult, string, error) {
	r, errText, err := s.taskResolver().Resolve(ctx, taskresolve.Input{AgentID: in.AgentID, SubagentType: in.SubagentType, Model: in.Model, ThreadID: in.ThreadID})
	if err != nil {
		return nil, "", turns.ErrTaskResolveNode
	}
	if errText != "" {
		return nil, errText, nil
	}
	out := &turns.TaskResolveResult{SubagentType: r.SubagentType, Model: r.Model, FromCaller: r.FromCaller}
	if a := r.Agent; a != nil {
		out.Agent = &turns.TaskResolveAgent{ID: a.ID, Name: a.Name, ExecutionMode: a.ExecutionMode, ReasoningEffort: a.ReasoningEffort}
	}
	return out, "", nil
}

// autoWorktree adapts workspaces.CreateAutoWorktree to threadshttp's type
// (turn begin S3).
func autoWorktree(ctx context.Context, db *sql.DB, workspaceID string) (*threadshttp.AutoWorktree, error) {
	aw, err := workspaces.CreateAutoWorktree(ctx, db, workspaceID)
	if errors.Is(err, workspaces.ErrNoWorkspace) {
		return nil, threadshttp.ErrNoWorkspace
	}
	if err != nil || aw == nil {
		return nil, err
	}
	return &threadshttp.AutoWorktree{Workspace: aw.Workspace, ID: aw.ID, Path: aw.Path, Branch: aw.Branch, ParentName: aw.ParentName}, nil
}

// afterTurnHost is turns.AfterTurnHost over s.afterTurn, which is built
// after the turn runner.
type afterTurnHost struct{ s *Server }

func (h afterTurnHost) Steps() []string {
	if h.s.afterTurn == nil {
		return nil
	}
	return h.s.afterTurn.Steps()
}

func (h afterTurnHost) Run(threadID string, at *nodebridge.TurnAfterTurn, steps []string) {
	if h.s.afterTurn != nil {
		h.s.openDB()
		h.s.afterTurn.Run(threadID, at, steps)
	}
	if h.s.toolGroupSummaries != nil && at != nil && at.MessageID != "" {
		go h.s.toolGroupSummaries.EnqueueMessage(threadID, at.MessageID)
	}
}

// pendingSendVoice is invokePendingSendVoice: the Telegram brain's pending
// send_voice callback when Go keeps it (G13e), else Node's.
func (s *Server) pendingSendVoice(ctx context.Context, text string) (*jsonx.Object, error) {
	if s.TelegramBrain != nil {
		if out, handled := s.TelegramBrain.PendingSendVoice(ctx, text); handled {
			return out, nil
		}
	}
	if s.idleFor("VOICESEND") {
		return jsonx.NewObject(), nil
	}
	return s.Bridge.PendingSendVoice(ctx, text)
}
