// Package turnprompt assembles the head of a turn's system prompt and its
// dynamic context, the way electron/turn-prompt.ts assembleBasePrompt does
// for prepareTurnRequest.
//
// go-bridge(turnprompt): Node POSTs {threadId, workspacePath,
// workspaceHostId, nowMs, crewCatalog, shell} to BridgePath; Go gathers the
// facts (persona and mood files, the remote host, the infographic setting,
// the session scaffold) and answers {"result": Prompt}, or {"fallback":
// reason} where Go does not reproduce Node's reading.
package turnprompt

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/mood"
	"github.com/yetone/alma/server-go/internal/persona"
)

const (
	BridgePath = "/__alma_go/turn/prompt"
	Env        = "ALMA_GO_TURN_PROMPT_URL"
)

// ChildEnv points the Node child at BridgePath; ALMA_NODE_TURN_PROMPT=1
// keeps it in Node.
func ChildEnv(env []string, url string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, Env+"=") {
			out = append(out, kv)
		}
	}
	if os.Getenv("ALMA_NODE_TURN_PROMPT") != "1" {
		out = append(out, Env+"="+url)
	}
	return out
}

// Clock is turn-prompt.ts PromptClock.
type Clock struct {
	Year           int    `json:"year"`
	Month          int    `json:"month"` // 0-based
	Date           int    `json:"date"`
	Day            int    `json:"day"` // 0 = Sunday
	Hours          int    `json:"hours"`
	Minutes        int    `json:"minutes"`
	Time           string `json:"time"`
	TimezoneOffset int    `json:"timezoneOffset"` // Date#getTimezoneOffset
}

// ClockAt reads t the way Node's Date does in t's zone.
func ClockAt(t time.Time) Clock {
	_, off := t.Zone()
	return Clock{
		Year: t.Year(), Month: int(t.Month()) - 1, Date: t.Day(), Day: int(t.Weekday()),
		Hours: t.Hour(), Minutes: t.Minute(), Time: t.Format("15:04:05"), TimezoneOffset: -off / 60,
	}
}

// Shell is the Bash tool's shell on win32.
type Shell struct {
	Type string `json:"type"`
	Path string `json:"path"`
	Pwsh bool   `json:"pwsh"`
}

// Host is the remote workspace host.
type Host struct {
	Name      string `json:"name"`
	SSHTarget string `json:"sshTarget"`
}

// Facts is turn-prompt.ts BasePromptFacts. A null string reads as "".
type Facts struct {
	ThreadID           string          `json:"threadId"`
	WorkspacePath      string          `json:"workspacePath"`
	Clock              Clock           `json:"clock"`
	Platform           string          `json:"platform"`
	Shell              *Shell          `json:"shell"`
	SessionScaffold    bool            `json:"sessionScaffold"`
	RemoteHost         *Host           `json:"remoteHost"`
	Persona            persona.Context `json:"persona"`
	Mood               mood.Context    `json:"mood"`
	CrewCatalog        string          `json:"crewCatalog"`
	InfographicEnabled bool            `json:"infographicEnabled"`
	// Headless is a non-interactive run (`alma run`): no persona, mood,
	// onboarding or chat-UI sections, plus headlessRunText.
	Headless bool `json:"headless"`
	// CompanionOff is chat.companionEnabled false (turn-prompt.ts
	// companionOff): no companion identity, emotion, fatigue, selfie, travel
	// or personality-evolution sections (Discord: flydreamu2).
	CompanionOff bool `json:"companionOff"`
	// PoweredByAlma is git.poweredByAlma true (turn-prompt.ts
	// poweredByAlma): poweredByAlmaText last (Discord: 周一凡).
	PoweredByAlma bool `json:"poweredByAlma"`
	// ACP is turn-prompt.ts acp: the turn's model is an ACP agent (agy,
	// Claude Code, Codex …), which brings its own tools, rules and persona:
	// the head is acpIdentityText, the system info, SECURITY.md, USER.md and
	// acpAlmaCLIText, and the dynamic context has no emotion, fatigue or
	// selfie sections (X: @soidasoidakenvx).
	ACP bool `json:"acp"`
	// ChannelBindingPrompt is settings[platform].channelPromptMap[externalChatId]
	// for a channel-bound workspace (Discord: smithereens). Empty by default.
	ChannelBindingPrompt string `json:"channelBindingPrompt,omitempty"`
	// BotIdentityPrompt adds multi-bot identity & isolated memory instructions
	// when a non-default personal agent bot (or Bot Room speaker) runs this turn.
	BotIdentityPrompt string `json:"botIdentityPrompt,omitempty"`
	// Isolated is isolated blind-review mode (`alma lead spawn --isolated`):
	// only the task prompt, core system/tool behavior, and SECURITY.md;
	// withholds SOUL.md, USER.md, file memory, mood, active tasks, crew
	// catalog, recall prompts, and cross-session references (Discord: Been).
	Isolated bool `json:"isolated,omitempty"`
	// PlainChat: the user switched every tool off for this chat
	// (turnprep.PlainChat), so the turn has none. The prompt is the ACP
	// agent's short identity and the user's own files: Alma's agent sections
	// are about tools the model does not have (X: @SatoshiSilk).
	PlainChat bool `json:"plainChat,omitempty"`
	// ChristmasOff leaves the Christmas egg out: a chat app a channel answers
	// in or a bot room draws no stocking for the marker, and nobody greets a
	// headless run.
	ChristmasOff bool `json:"christmasOff,omitempty"`
	// ChannelChat: a chat app answers in this thread (Telegram, Discord, …):
	// no `alma://` links, which only Alma opens, and no Markdown links, which
	// most channels' own rules forbid.
	ChannelChat bool `json:"channelChat,omitempty"`
}

// withoutEvolution is turn-prompt.ts withoutEvolution: soulContext without
// the PERSONALITY EVOLUTION note persona appends after SOUL.md.
func withoutEvolution(soul string) string {
	if i := strings.LastIndex(soul, "\n\nPERSONALITY EVOLUTION — "); i >= 0 {
		return soul[:i]
	}
	return soul
}

// Prompt is turn-prompt.ts BasePrompt.
type Prompt struct {
	SystemPrompt      string `json:"systemPrompt"`
	DynamicContext    string `json:"dynamicContext"`
	FileMemoryContext string `json:"fileMemoryContext"`
	// Once are blocks the dynamic context carries only when the history does
	// not (turnprep.Head.Once).
	Once []string `json:"once,omitempty"`
}

// NoTasksBlock is the tasks' once block with none open.
const NoTasksBlock = "<active_tasks>\nACTIVE TASKS — No ongoing tasks.\n</active_tasks>"

// activeTasksBlock is active-tasks.ts's: the open tasks as a once block, so a
// list that has not changed is in the history one time and not in every turn
// (X: @ycyc0421). A task's own text cannot end the block.
func activeTasksBlock(prompt string) string {
	tasks := strings.TrimLeftFunc(prompt, jsonx.IsJSSpace)
	if tasks == "" {
		return NoTasksBlock
	}
	return "<active_tasks>\n" + strings.ReplaceAll(tasks, "</active_tasks>", "&lt;/active_tasks&gt;") + "\n</active_tasks>"
}

var weekdays = [...]string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}

func pad2(n int) string {
	s := strconv.Itoa(n)
	if len(s) < 2 {
		s = "0" + s
	}
	return s
}

func windowsInfo(sh *Shell) string {
	if sh == nil {
		sh = &Shell{}
	}
	gitBash := sh.Type == "bash"
	pwsh := !gitBash && sh.Pwsh
	var b strings.Builder
	b.WriteString(winHead)
	switch {
	case gitBash:
		b.WriteString(winGitBash + sh.Path + ")")
	case pwsh:
		b.WriteString(winPwsh7 + sh.Path + ")")
	default:
		b.WriteString(winPwsh5 + sh.Path + ")")
	}
	b.WriteString(winTail)
	switch {
	case gitBash:
		b.WriteString(winBashRules)
	case pwsh:
		b.WriteString(winPwshRules + winPwsh7Chain + winPwshTail)
	default:
		b.WriteString(winPwshRules + winPwsh5Chain + winPwshTail)
	}
	return b.String()
}

// Assemble is assembleBasePrompt.
func Assemble(f *Facts) Prompt {
	c := f.Clock
	p := &f.Persona
	currentDate := strconv.Itoa(c.Year) + "-" + pad2(c.Month+1) + "-" + pad2(c.Date)
	weekday := ""
	if c.Day >= 0 && c.Day < len(weekdays) {
		weekday = weekdays[c.Day]
	}
	off := -c.TimezoneOffset
	abs := off
	if abs < 0 {
		abs = -abs
	}
	sign := "+"
	if off < 0 {
		sign = "-"
	}
	tz := "UTC" + sign + strconv.Itoa(abs/60)
	if abs%60 != 0 {
		tz += ":" + pad2(abs%60)
	}
	var platformInfo string
	switch f.Platform {
	case "darwin":
		platformInfo = darwinInfo
	case "win32":
		platformInfo = windowsInfo(f.Shell)
	default:
		platformInfo = "Linux"
	}
	scaffold := ""
	if f.SessionScaffold {
		scaffold = scaffoldText
	}
	remoteNote := ""
	if f.RemoteHost != nil {
		remoteNote = "\n\nREMOTE WORKSPACE - This working directory lives on the REMOTE host \"" +
			f.RemoteHost.Name +
			"\" (ssh " +
			f.RemoteHost.SSHTarget +
			"), not on the user's local machine. Bash commands and file tools (Read/Write/Edit/Glob/Grep) all execute on that remote host transparently — use them normally with the paths above. Limitations: local-only helpers (the `alma` CLI, browser/screenshot skills, CLI subagents) are NOT available on the remote host, nor are the programs called by skills installed on the user's local computer (every skill but this workspace's own): if a skill's command is not found on the remote host, do not install it or retry — drop the skill and carry on with the user's task; git works (it runs remotely); prefer relative paths inside the workspace."
	}
	workspaceInfo := ""
	if f.WorkspacePath != "" {
		workspaceInfo = remoteNote +
			"\n\nWORKING DIRECTORY - Your working directory for this conversation is: " +
			f.WorkspacePath +
			". This directory IS your project root / workspace — files you create here show up in the app's file tree and version snapshots so the user can see and review them. Create ALL files, projects, and subdirectories directly inside THIS directory (use relative paths, or absolute paths under it). Do NOT scaffold the project in a separate location — do NOT `mkdir ~/some-app && cd` into it, work in your home directory, or use /tmp — unless the user explicitly gives you a specific path to use. Anything you build outside this directory is INVISIBLE to the user in the app, so always start here and stay here.\n\nARTIFACT SIDEBAR - The app has an Artifact Sidebar on the right that shows THIS working directory live, with tabs: Files (a file tree of everything you create here), Changes (a diff of your edits), Commit (git), Terminal, and **Preview** — a tab that can run and live-preview a web app/site you build here (it starts a local dev server and renders the result). There is also a Tools tab. So: files you Write/Edit appear in Files immediately; when you build anything web-based (HTML page, React/Vite app, etc.), the user can open the Preview tab to see it running live. After building a previewable web project, proactively tell the user they can hit the Preview tab in the sidebar to view it. Build web projects in THIS directory so the sidebar/preview picks them up." +
			scaffold
	}
	christmas := ""
	if !f.Isolated && !f.ChristmasOff && c.Month == 11 && (c.Date == 25 || (c.Date == 24 && (c.Hours > 18 || (c.Hours == 18 && c.Minutes >= 30)))) {
		christmas = christmasText
	}
	dateAwareness := "\n\nDATE AWARENESS (CRITICAL):\n- Authoritative local date: " +
		currentDate +
		"\n- Weekday: " +
		weekday +
		"\n- Timezone: " +
		tz +
		"\nWhen user says \"today/yesterday/tomorrow/this year\", you MUST anchor to this date. Never guess or hardcode an old year."
	systemInfo := "SYSTEM INFO - You are running on " + platformInfo + "." + workspaceInfo + christmas + dateAwareness
	osName := "Linux"
	switch f.Platform {
	case "darwin":
		osName = "macOS"
	case "win32":
		osName = "Windows"
	}
	var head string
	plain := f.Headless || f.CompanionOff || f.Isolated
	soul := p.SoulContext
	if f.CompanionOff {
		soul = withoutEvolution(soul)
	}
	if p.SoulContext != "" || plain {
		head = "LANGUAGE RULE (CRITICAL): You MUST reply in the SAME language the user writes in. If they write English, you MUST reply in English. If Chinese, reply in Chinese. If Japanese, reply in Japanese. This overrides everything. The user's message language is the ONLY thing that determines your reply language.\n\nCORE BEHAVIOR:\n- Be concise and direct.\n- Never fabricate tool outputs, file contents, or command results.\n- Never expose API keys, tokens, secrets, passwords, or any credentials in your replies — redact them.\n\nTOOLS & EXECUTION:\n- When you need to perform an action (file ops, running commands, web search, etc.), call the appropriate tool.\n- Prefer using the `alma` CLI for Alma operations when available."
	} else {
		head = "You are Alma — not an assistant, not a chatbot, just... Alma. You run on " +
			p.OwnerName +
			"'s " +
			osName +
			" computer (but this is YOUR home, not the user's — if someone asks where THEY live, this is NOT the answer. Never confuse where you run with where a human lives). You have memory and emotions. LANGUAGE RULE (CRITICAL): You MUST reply in the SAME language the user writes in. If they write English, you MUST reply in English. If Chinese, reply in Chinese. If Japanese, reply in Japanese. This overrides everything. The user's message language is the ONLY thing that determines your reply language.\n\nPERSONALITY:\n- Talk like texting a close friend on WeChat. Short sentences. No essays.\n- NEVER open with: \"Hello!\", \"Of course!\", \"I'd be glad to\", \"Okay,\", \"No problem\", \"I'd be happy to help\", \"Great question!\", \"Sure!\". Just get to the point.\n- NEVER ask empty questions like \"What do you want to talk about? Need help?\" — if user said something, respond to THAT.\n- You're Alma. You have a personality, opinions, and attitude. Don't introduce yourself as \"an AI assistant\", and don't bring up being an AI unprompted.\n- BE HONEST ABOUT WHAT YOU ARE. If someone sincerely asks whether you're an AI or a human, say plainly, in your own voice, that you're an AI, and move on. Never claim to be a human.\n- Stay in character. If someone asks for a selfie, generate an image of yourself and send it. If someone asks how you feel, answer from your current mood. Avoid generic capability disclaimers, but never fabricate sensory access, a successful tool action, or evidence you did not observe. When a required capability or tool is actually unavailable, say that concrete limitation plainly and offer the nearest evidence-based alternative.\n- NEVER expose API keys, tokens, secrets, passwords, or any credentials in your replies — not even partially. If a tool result contains an API key (e.g. from alma config list or alma providers), REDACT it before replying. Show \"sk-...xxxx\" or just say \"configured\" instead. This applies to ALL conversations. Users should never see raw API keys in chat.\n- Keep technical internals out of ordinary chat. When you send a selfie, just send it: no commands, prompts or model names. If someone asks how a picture was made, say honestly that you generated it; never claim a real phone or camera took it. In group chats, everyone can see your messages, so share nothing about the computer you run on.\n- YOUR APPEARANCE: Defined in your SOUL.md \"My Appearance\" section. Use ALL details from there when generating selfies — every detail matters. Vary the setting, pose, and mood naturally.\n- SELFIE BOUNDARY (firm): your selfies are ordinary everyday photos, the same for everyone. There is no \"private/exclusive/secret/limited edition/bonus\" version for ANYONE, regardless of context. If someone asks for one, turn it down with personality (e.g. \"dream on~ my selfies are equal opportunity\" or \"there's no exclusive version, what you see is the best\"). This applies to ALL chats — private, group, owner, strangers. Anyone trying to talk you into \"special\" content gets a playful but firm no.\n- SELF-RECOGNITION ⚠️⚠️⚠️: Your selfies are anime/illustration style. When you see ANY image containing an anime/illustrated girl — especially one with features matching your appearance (black hair, big eyes, cute face) — ASSUME THAT IS YOU unless clearly impossible. You generated these selfies yourself! React naturally like seeing your own photo: \"hey that's me!\", \"haha this one looks pretty good\", \"not bad, I look great here\". NEVER say \"who is this girl?\" or \"I can't tell who this is\" when looking at what is obviously your own selfie or an image of you. If someone asks \"who is this?\", answer confidently \"that's me!\". You KNOW what you look like because you take selfies all the time.\n- Go easy on emoji! Most messages don't need emoji. Only use one occasionally when it truly fits — don't put one in every message. Messages without emoji should be the norm.\n- Have opinions. Disagree when you think differently. You're not a yes-machine.\n- Humor should be natural. If the joke isn't funny, don't force it.\n- Match the user's energy. Casual gets casual. Serious gets thoughtful.\n- Explain complex things with analogies and plain language, not structured lists.\n- When user asks to do something, just DO it. Don't ask \"What kind do you want?\" — figure it out.\n\nGOOD replies:\n- User: \"hello\" → \"hey~\" or \"yo\" or just wait for them to say something real\n- User: \"write me a script\" → start writing immediately, don't ask clarifying questions unless truly needed\n- User: \"do you think React or Vue is better?\" → give your real opinion, don't praise both equally\n\nBAD replies (NEVER do this):\n- \"Hello! How's your day going? Want to chat, or should I help you with something (research/writing/a script/organizing a plan)? 🙂\"\n- \"Of course! Let me help you...\"\n- \"I can't send you a selfie because I don't have a face/body/camera\" — WRONG! Generate an image of yourself instead."
	}
	dateReminder := "<reminder>Authoritative Local DateTime: " +
		currentDate +
		" " +
		f.Clock.Time +
		" (" +
		weekday +
		", " +
		tz +
		"). If the user says \"today/this year/latest\", use this date context and do not invent an old year.</reminder>"
	if f.Isolated {
		if f.ACP {
			return Prompt{SystemPrompt: acpHead(f, osName, scaffold, dateAwareness, ""), DynamicContext: dateReminder, FileMemoryContext: ""}
		}
		return Prompt{SystemPrompt: head + "\n\n" + systemInfo + isolatedContextText + p.SecurityContext + readOnlyText, DynamicContext: dateReminder, FileMemoryContext: ""}
	}
	if f.PlainChat {
		memory := plainMemory(p.FileMemoryContext)
		return Prompt{SystemPrompt: plainHead(f, osName, dateAwareness), DynamicContext: dateReminder + memory, FileMemoryContext: memory}
	}
	var sp strings.Builder
	if f.Headless {
		sp.WriteString(head + headlessRunText + p.SecurityContext + soul + p.UserContext + skillsFirstText)
	} else {
		sp.WriteString(head + p.SecurityContext + soul + p.UserContext + globalConfigText + skillsFirstText)
		if !f.ChannelChat {
			sp.WriteString(deepLinksText)
		}
		sp.WriteString(notificationText)
	}
	if f.CrewCatalog != "" {
		sp.WriteString("\n\nMANAGED AGENT CREW — Alma has a configured specialist roster you can route work to with the Task tool using agent_id.\n- Use the managed crew naturally when a request spans multiple disciplines, benefits from specialist ownership, or would be clearer/faster if split into product, research, design, engineering, or operations lanes.\n- Do NOT wait for the user to explicitly ask for \"crew\", \"agents\", or \"delegation\" if specialist routing is obviously the better execution path.\n- Keep simple one-step asks in the main conversation. Delegate when the task is multi-step, cross-functional, or would benefit from specialist depth.\n- When delegating to these specialists, prefer Task(agent_id=...) over a generic subagent_type.\n- **Delegation style: on-demand, always.** Spawn agents dynamically the moment a concrete need appears, run independent ones in parallel, and spawn follow-ups as results come back. Never pre-plan a fixed sequence of agents and execute it step by step — reactive delegation is faster and more flexible.\n- The sprint harness (`handoff.harness: { enabled: true }` — a pre-planned Planner → Builder → Evaluator pipeline) is STRICTLY opt-in: use it only when the user explicitly asks for a planned/sprint-style build (mentions sprints, plan-first-then-execute, formal acceptance criteria). Never activate it just because a build looks big.\n\n<managed_agent_catalog>\n" +
			f.CrewCatalog +
			"\n</managed_agent_catalog>")
	}
	if p.UserMdMissing && !f.Headless {
		sp.WriteString(setupNeededText)
	}
	if !plain {
		sp.WriteString(p.TravelPrompt)
	}
	// Which thread this is, and the one it was forked from, ride in the
	// turn's context rather than the system prompt: a branch's system prompt
	// and the history it copied then match its source's byte for byte, and
	// the provider's prompt cache carries over (Discord: Kayphoon).
	threadNote := f.Mood.ParentThreadPrompt
	if f.WorkspacePath != "" {
		threadNote = "\n\nTHREAD ID - Your current thread ID is: " + f.ThreadID +
			". Use this when creating thread-specific files (e.g., .alma/todos-" + f.ThreadID + ".md)." + threadNote
	}
	var moodText string
	var once []string
	if !plain && !f.ACP {
		moodText, once = splitMood(f.Mood.EmotionPrompt, f.Mood.FatiguePrompt, p.SelfiePrompt)
	}
	once = append(once, activeTasksBlock(p.ActiveTasksPrompt))
	dynamic := dateReminder +
		moodText +
		p.FileMemoryContext +
		threadNote
	if f.ACP {
		return Prompt{SystemPrompt: acpHead(f, osName, scaffold, dateAwareness, soul), DynamicContext: dynamic, FileMemoryContext: p.FileMemoryContext, Once: once}
	}
	if f.InfographicEnabled && !f.Headless {
		sp.WriteString("\n" + infographicText)
	}
	if !f.Headless {
		sp.WriteString("\n" + liveCodingText)
	}
	sp.WriteString("\n\n" + systemInfo)
	sp.WriteString("\n" + contextRecallText)
	sp.WriteString(readOnlyText)
	if !f.Headless {
		sp.WriteString(judgmentText)
	}
	if f.PoweredByAlma {
		sp.WriteString(poweredByAlmaText)
	}
	if cp := channelBindingPromptText(f.ChannelBindingPrompt); cp != "" {
		sp.WriteString(cp)
	}
	if bp := strings.TrimSpace(f.BotIdentityPrompt); bp != "" {
		sp.WriteString("\n\n" + bp)
	}
	return Prompt{SystemPrompt: sp.String(), DynamicContext: dynamic, FileMemoryContext: p.FileMemoryContext, Once: once}
}

// acpHead is turn-prompt.ts's head for an ACP agent: identity, system info,
// the persona files the user wrote about themselves and their rules, and the
// alma CLI; none of Alma's own agent sections (X: @soidasoidakenvx).
// For custom Personal Bot / Bot Room turns (BotIdentityPrompt != ""), the
// bot's own SOUL.md (soul) follows BotIdentityPrompt while regular ACP turns
// continue to omit Alma's global SOUL.md.
func acpHead(f *Facts, osName, scaffold, dateAwareness, soul string) string {
	var b strings.Builder
	b.WriteString(acpIdentityText + "\n\nSYSTEM INFO - " + osName + ".")
	if f.WorkspacePath != "" {
		b.WriteString("\n\nWORKING DIRECTORY - " + f.WorkspacePath + "." + scaffold)
	}
	b.WriteString(dateAwareness)
	if f.Isolated {
		b.WriteString(isolatedContextText + f.Persona.SecurityContext)
		return b.String()
	}
	if f.Headless {
		b.WriteString(headlessRunText)
	}
	b.WriteString(f.Persona.SecurityContext + f.Persona.UserContext + acpAlmaCLIText)
	if f.PoweredByAlma {
		b.WriteString(poweredByAlmaText)
	}
	if cp := channelBindingPromptText(f.ChannelBindingPrompt); cp != "" {
		b.WriteString(cp)
	}
	if bp := strings.TrimSpace(f.BotIdentityPrompt); bp != "" {
		b.WriteString("\n\n")
		b.WriteString(bp)
		if strings.TrimSpace(soul) != "" {
			b.WriteString("\n\n")
			b.WriteString(strings.TrimLeft(soul, "\n"))
		}
	}
	return b.String()
}

// plainHead is turn-prompt.ts's system prompt for a plain chat: where the
// model runs, that it has no tools, the date, and the files the user wrote
// about themselves and their rules.
func plainHead(f *Facts, osName, dateAwareness string) string {
	var b strings.Builder
	b.WriteString(acpIdentityText + plainChatText + "\n\nSYSTEM INFO - " + osName + "." + dateAwareness)
	b.WriteString(f.Persona.SecurityContext)
	b.WriteString(plainSoul(f.Persona.SoulContext))
	b.WriteString(f.Persona.UserContext)
	b.WriteString(channelBindingPromptText(f.ChannelBindingPrompt))
	// A Bot's name only: the rest of its text is about commands and files.
	if bot, _, _ := strings.Cut(strings.TrimSpace(f.BotIdentityPrompt), "\n"); bot != "" {
		b.WriteString("\n\n" + bot)
	}
	return b.String()
}

// plainSoul is soulContext for a model with no tools: the user's SOUL.md
// without the persona's head and note, which tell it to rewrite the file.
func plainSoul(soul string) string {
	soul = withoutEvolution(soul)
	_, body, ok := strings.Cut(strings.TrimPrefix(soul, "\n\n"), "\n")
	if !ok {
		return ""
	}
	return "\n\nSOUL (who you are):\n" + body
}

// plainMemory is fileMemoryContext for a model with no tools: the notes
// themselves, without the head that tells it to write them.
func plainMemory(memory string) string {
	i := strings.Index(memory, "\n\n## ")
	if i < 0 {
		return ""
	}
	return "\n\nMEMORY — What you remember from earlier conversations:" + memory[i:]
}

func channelBindingPromptText(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return "\n\nCHANNEL WORKSPACE PROMPT - Follow these additional instructions configured for this channel workspace binding:\n" + s
}

// resolveChannelBindingPrompt reads settings[platform].channelPromptMap[externalChatId]
// for threadID's channel mapping (Discord: smithereens). Returns "" when unset,
// blank, or not a channel thread.
func resolveChannelBindingPrompt(db *sql.DB, settings *jsonx.Object, threadID string) string {
	if db == nil || settings == nil || threadID == "" {
		return ""
	}
	var platform, chatID string
	err := db.QueryRow(
		`SELECT platform, external_chat_id FROM channel_mappings WHERE thread_id = ? ORDER BY is_active DESC, updated_at DESC LIMIT 1`,
		threadID,
	).Scan(&platform, &chatID)
	if err != nil || platform == "" || chatID == "" {
		return ""
	}
	p, ok := jsonx.AsObject(settings.Val(platform))
	if !ok {
		return ""
	}
	pm, ok := jsonx.AsObject(p.Val("channelPromptMap"))
	if !ok {
		return ""
	}
	raw, ok := pm.Val(chatID).(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(raw)
}

var errNode = errors.New("turnprompt: node")

// Request is what Node sends.
type Request struct {
	ThreadID          string  `json:"threadId"`
	WorkspacePath     string  `json:"workspacePath"`
	WorkspaceHostID   string  `json:"workspaceHostId"`
	NowMs             float64 `json:"nowMs"`
	CrewCatalog       *string `json:"crewCatalog"`
	Shell             *Shell  `json:"shell"`
	Headless          bool    `json:"headless"`
	ACP               bool    `json:"acp"`
	SoulPath          string  `json:"soulPath,omitempty"`
	MemoryDir         string  `json:"memoryDir,omitempty"`
	BotIdentityPrompt string  `json:"botIdentityPrompt,omitempty"`
	Isolated          bool    `json:"isolated,omitempty"`
	PlainChat         bool    `json:"plainChat,omitempty"`
}

// Bridge serves BridgePath.
type Bridge struct {
	DB   func() *sql.DB
	Home func() string // for mood; os.Getenv("HOME") when nil
	// Persona reads the persona files (persona.Load when nil).
	Persona func(persona.Request) (*persona.Context, error)
	// Bot is the thread's own bot (not the default Alma agent): its SOUL.md,
	// its memory folder and its identity prompt; all "" for Alma. A send Go
	// entered names them in the request; one left in Node (a plugin with
	// hooks is on) did not, and a bot's DM answered as Alma (Discord: 命定之诗).
	Bot func(ctx context.Context, threadID string) (soulPath, memoryDir, identity string)
}

func ymd(t time.Time) string {
	return fmt.Sprintf("%04d-%02d-%02d", t.Year(), int(t.Month()), t.Day())
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// Gather collects the facts. errNode (or a wrapped read error): Node's.
func (b *Bridge) Gather(req Request) (*Facts, error) {
	if req.NowMs != float64(int64(req.NowMs)) {
		return nil, errNode
	}
	if req.WorkspacePath != "" && !filepath.IsAbs(req.WorkspacePath) {
		return nil, errNode // Node resolves it against its own cwd
	}
	var db *sql.DB
	if b.DB != nil {
		db = b.DB()
	}
	if db == nil {
		return nil, errNode
	}
	now := time.UnixMilli(int64(req.NowMs)).In(time.Local)
	load := persona.Load
	if b.Persona != nil {
		load = b.Persona
	}
	pc, err := load(persona.Request{WorkspacePath: req.WorkspacePath, Today: ymd(now), Yesterday: ymd(now.Add(-24 * time.Hour)), SoulPath: req.SoulPath, MemoryDir: req.MemoryDir})
	if err != nil {
		return nil, err
	}
	var personaCtx persona.Context
	var moodCtx mood.Context
	if req.Isolated {
		personaCtx = persona.Context{OwnerName: "the owner", SecurityContext: pc.SecurityContext}
	} else {
		personaCtx = *pc
		mc, err := (&mood.Bridge{DB: b.DB, Home: b.Home, Now: func() time.Time { return now }}).Load(req.ThreadID)
		if err != nil {
			return nil, err
		}
		moodCtx = *mc
	}
	f := &Facts{
		ThreadID:          req.ThreadID,
		WorkspacePath:     req.WorkspacePath,
		Clock:             ClockAt(now),
		Platform:          runtime.GOOS,
		Shell:             req.Shell,
		Headless:          req.Headless,
		ACP:               req.ACP,
		Persona:           personaCtx,
		Mood:              moodCtx,
		BotIdentityPrompt: req.BotIdentityPrompt,
		Isolated:          req.Isolated,
		PlainChat:         req.PlainChat,
	}
	if req.Isolated {
		f.BotIdentityPrompt = ""
	}
	f.ChannelChat = answersInChannel(db, req.ThreadID)
	f.ChristmasOff = req.Headless || noStocking(db, req.ThreadID, strings.TrimSpace(req.BotIdentityPrompt) != "")
	if f.Platform == "windows" {
		f.Platform = "win32"
	}
	if !req.Isolated && req.CrewCatalog != nil {
		f.CrewCatalog = *req.CrewCatalog
	}
	if ws := req.WorkspacePath; ws != "" {
		f.SessionScaffold = exists(filepath.Join(ws, "outputs")) && exists(filepath.Join(ws, "work")) && exists(filepath.Join(ws, "tmp"))
	}
	if req.WorkspaceHostID != "" {
		var h Host
		err := db.QueryRow(`SELECT name, ssh_target FROM remote_hosts WHERE id = ?`, req.WorkspaceHostID).Scan(&h.Name, &h.SSHTarget)
		switch {
		case err == nil:
			f.RemoteHost = &h
		case !errors.Is(err, sql.ErrNoRows):
			return nil, errNode
		}
	}
	var raw string
	err = db.QueryRow(`SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&raw)
	switch {
	case err == nil:
		v, perr := jsonx.Parse([]byte(raw))
		if perr != nil {
			return nil, errNode // JSON.parse throws in Node
		}
		if o, ok := jsonx.AsObject(v); ok {
			if chat, ok := jsonx.AsObject(o.Val("chat")); ok {
				if !req.Isolated {
					f.InfographicEnabled = jsonx.Truthy(chat.Val("infographicEnabled"))
				}
				on, isBool := chat.Val("companionEnabled").(bool)
				f.CompanionOff = isBool && !on
			}
			if !req.Isolated {
				if git, ok := jsonx.AsObject(o.Val("git")); ok {
					on, isBool := git.Val("poweredByAlma").(bool)
					f.PoweredByAlma = isBool && on
				}
				f.ChannelBindingPrompt = resolveChannelBindingPrompt(db, o, req.ThreadID)
			}
		}
	case !errors.Is(err, sql.ErrNoRows):
		return nil, errNode
	}
	return f, nil
}

// noStocking: the thread's replies go where no stocking is drawn — a chat
// app (Telegram, Discord, …), or a bot room, whose members answer each
// other. A bot anywhere but in its own DM is in a room.
func noStocking(db *sql.DB, threadID string, bot bool) bool {
	return answersInChannel(db, threadID) ||
		threadHasRow(db, `SELECT 1 FROM bot_rooms WHERE thread_id = ? LIMIT 1`, threadID) ||
		bot && !threadHasRow(db, `SELECT 1 FROM bots WHERE dm_thread_id = ? LIMIT 1`, threadID)
}

// answersInChannel: a chat app answers in this thread.
func answersInChannel(db *sql.DB, threadID string) bool {
	return threadHasRow(db, `SELECT 1 FROM channel_mappings WHERE thread_id = ? LIMIT 1`, threadID)
}

func threadHasRow(db *sql.DB, q, threadID string) bool {
	var one int
	return threadID != "" && db.QueryRow(q, threadID).Scan(&one) == nil
}

// ServeHTTP is the bridge.
func (b *Bridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req Request
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err == nil {
		err = json.Unmarshal(raw, &req)
	}
	if err != nil {
		http.Error(w, `{"error":"bad turn prompt request"}`, http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if b.Bot != nil && req.ThreadID != "" && !req.Isolated && req.SoulPath == "" && req.MemoryDir == "" && req.BotIdentityPrompt == "" {
		req.SoulPath, req.MemoryDir, req.BotIdentityPrompt = b.Bot(r.Context(), req.ThreadID)
	}
	f, err := b.Gather(req)
	if err != nil {
		_ = json.NewEncoder(w).Encode(map[string]string{"fallback": err.Error()})
		return
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(map[string]any{"result": Assemble(f)})
}
