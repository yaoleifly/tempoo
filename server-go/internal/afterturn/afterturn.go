// Package afterturn is G5c: finalizeTurn's after-turn pipelines for a Go
// turn, run by Go once /turn/finish answers instead of by Node's
// finalizeTurn (server.ts). A Go turn's outcome lists the steps Go runs
// (afterTurnByGo); finalizeTurn marks a step due where it would have
// started it, and the finish answers afterTurn {messageId, steps}.
//
// Each step reads what Node read (the settings, the assistant row), makes
// the same tool-model request with the same prompts, and ends with the
// same updateMessageMetadata write and message_updated broadcast
// (threadshttp.UpdateMessageMetadata). A step Go's port cannot run goes
// back to Node over threads-rt `after-turn-node` before anything was
// sent; a result Go cannot write the way Node does goes back over
// `after-turn-write`.
//
// Steps: memory (summarizeAndStoreMemories, memories/extract.go, with its
// always-written memoryExtracted metadata), suggestions
// (generateSuggestionsWithToolModel, suggestions.go), endResources
// (extractEndResources + mergeEndResources, endresources.go), skill
// (analyzeAndExtractSkill: its gate, skill.go, and since G12 the analysis
// and save, skillextract.go), didReceive (the chat.message.didReceive plugin hook: offered only while
// the enabled-plugin set is known to be empty, when no listener can exist
// and Go has nothing to run; with any plugin enabled Node triggers it).
//
// Kill switch: ALMA_NODE_GEN_FINALIZE=1 (or ALMA_NODE_GEN_OWNER=1 /
// ALMA_NODE_GEN_REGISTRY=1) — the turn offers nothing (turns.g5InGo).
package afterturn

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/embeddings"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/toolgen"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

// StepSuggestions is finalizeTurn's quick reply suggestions.
const StepSuggestions = "suggestions"

// StepDidReceive is finalizeTurn's chat.message.didReceive plugin hook.
const StepDidReceive = "didReceive"

// StepMemory is finalizeTurn's memory extraction (runTurnMemory).
const StepMemory = "memory"

// StepSkill is finalizeTurn's analyzeAndExtractSkill (its gate in Go).
const StepSkill = "skill"

// Service runs the steps.
type Service struct {
	DB  func() *sql.DB
	Gen *toolgen.Service
	// Write is updateMessageMetadata plus the message_updated broadcast
	// (threadshttp.UpdateMessageMetadata); an error means nothing was
	// written and Node writes it.
	Write func(ctx context.Context, messageID string, patch *jsonx.Object) (bool, error)
	// WriteWith is Write with the patch built from the stored metadata in
	// the same transaction (threadshttp.UpdateMessageMetadataWith); build's
	// own error comes back as is.
	WriteWith func(ctx context.Context, messageID string, build func(current any) (*jsonx.Object, error)) (bool, error)
	// Node is a threads-rt call.
	Node func(ctx context.Context, body *jsonx.Object) (*jsonx.Object, error)
	// NoPlugins: the enabled-plugin set is known and empty
	// (plugins.ReadSet(...).Empty()); nil never offers didReceive.
	NoPlugins func() bool
	// Memory runs the memory extraction (memories.Service.AfterTurn) and
	// returns its metadata patch; memories.ErrToNode (or any error) before
	// anything was sent hands the step to Node. nil never offers memory.
	Memory func(ctx context.Context, threadID string, at *nodebridge.TurnAfterTurn) (*jsonx.Object, error)
	// G12: skill extraction's analysis. Skills is skillsManager
	// (internal/skills); WriteQuiet is updateMessageMetadata without the
	// broadcast (threadshttp.UpdateMessageMetadataQuiet); Broadcast is
	// broadcastThreadSync. Any of them nil: a passing turn goes to Node.
	Skills     SkillRegistry
	WriteQuiet func(ctx context.Context, messageID string, patch *jsonx.Object) (bool, error)
	Broadcast  func(ctx context.Context, typ string, data any) error
	// SkillAnswersFile keeps how suggested skills were answered
	// (skillquiet.go); "" suggests as if none ever was.
	SkillAnswersFile string
	answersMu        sync.Mutex
}

// SkillRegistry is what skill extraction reads from and writes to
// skillsManager (skills.Service).
type SkillRegistry interface {
	// Cache is the skills map in insertion order and by sortOrder.
	Cache(ctx context.Context) (inOrder, sorted []*jsonx.Object, err error)
	// PersonalDir is ensurePersonalSkillsDir + getPersonalSkillsPath.
	PersonalDir() (string, error)
	// Writable is writableSkillDir: where an update of the skill in dir goes.
	Writable(ctx context.Context, dir string) (own string, made bool, err error)
	// Reload is skillsManager.refresh(workspacePath || undefined).
	Reload(ctx context.Context, workspacePath string) error
	// BroadcastRefreshed is broadcastSkillsSync('skills_refreshed', ...).
	BroadcastRefreshed()
}

// Steps is what a Go turn offers (afterTurnByGo).
func (s *Service) Steps() []string {
	if s == nil || s.DB == nil || s.Gen == nil || s.Write == nil || s.WriteWith == nil || s.Node == nil {
		return nil
	}
	steps := []string{StepSuggestions, StepEndResources}
	if s.NoPlugins != nil && s.NoPlugins() {
		steps = append(steps, StepDidReceive)
	}
	if s.Memory != nil {
		steps = append(steps, StepMemory)
	}
	return append(steps, StepSkill)
}

// Run starts the due steps of a finished turn in the background, as
// finalizeTurn's promises ran.
func (s *Service) Run(threadID string, at *nodebridge.TurnAfterTurn, steps []string) {
	messageID := at.MessageID
	for _, step := range steps {
		switch step {
		case StepMemory:
			go s.memory(threadID, at)
		case StepSuggestions:
			go s.suggestions(threadID, messageID)
		case StepEndResources:
			go s.endResources(threadID, messageID)
		case StepSkill:
			go s.skill(threadID, messageID)
		case StepDidReceive:
			// No enabled plugin: pluginHooks.trigger had no handler to call.
		default:
			log.Printf("[after-turn] message %s: unknown step %q", messageID, step)
		}
	}
}

// errNode: the step is Node's to run (nothing was sent).
var errNode = errors.New("afterturn: Node runs it")

// background is the context a step runs in: none of Node's promises had a
// deadline; this one only bounds a stuck call.
// It names the turn's chat as every model call's x-session-id, as
// finalizeTurn's promises ran inside the turn's llm session.
func background(threadID string) (context.Context, context.CancelFunc) {
	return context.WithTimeout(toolgen.WithSession(context.Background(), threadID), 30*time.Minute)
}

// toNode hands a step back to Node's own code (threads-rt after-turn-node).
func (s *Service) toNode(ctx context.Context, step, threadID, messageID, why string) {
	// G438: the wake names the step, and why when it is a fixed phrase (an
	// error's text never goes into it).
	wakeWhy := ""
	if afterWakeWhys[why] {
		wakeWhy = why
	}
	s.toNodeWake(ctx, step, threadID, messageID, why, wakeWhy)
}

// toNodeWake is toNode with the wake's why given apart from the log's.
func (s *Service) toNodeWake(ctx context.Context, step, threadID, messageID, why, wakeWhy string) {
	log.Printf("[after-turn] message %s: %s to Node (%s)", messageID, step, why)
	wake := "after-turn " + step
	if wakeWhy != "" {
		wake += ": " + wakeWhy
	}
	ctx = httpx.WithDeferWhy(ctx, wake)
	body := jsonx.NewObject()
	body.Set("op", "after-turn-node")
	body.Set("threadId", threadID)
	body.Set("messageId", messageID)
	body.Set("step", step)
	if _, err := s.Node(ctx, body); err != nil {
		log.Printf("[after-turn] message %s: Node's %s failed: %v", messageID, step, err)
	}
}

// memoryWakeWhy is the wake's why for a memory step Go handed back (G467):
// the memory check's own phrase, else "error" (an error's text never goes
// into the wake).
func memoryWakeWhy(err error) string {
	var w interface{ WakeWhy() string }
	if errors.As(err, &w) {
		if why := w.WakeWhy(); why != "" {
			return why
		}
	}
	return "error"
}

// afterWakeWhys are the fixed whys of toNode that may go into the wake.
var afterWakeWhys = map[string]bool{"no database": true, "settings": true, "message": true, "workspace": true, "unported": true, "analysis": true}

// write is updateMessageMetadata(messageID, patch) and its broadcast, in Go
// or (after-turn-write) in Node.
func (s *Service) write(ctx context.Context, threadID, messageID string, patch *jsonx.Object) bool {
	written, err := s.Write(ctx, messageID, patch)
	if err == nil {
		return written
	}
	ctx = httpx.WithDeferWhy(ctx, "after-turn write") // G438
	body := jsonx.NewObject()
	body.Set("op", "after-turn-write")
	body.Set("threadId", threadID)
	body.Set("messageId", messageID)
	body.Set("patch", patch)
	out, err := s.Node(ctx, body)
	if err != nil {
		log.Printf("[after-turn] message %s: Node's write failed: %v", messageID, err)
		return false
	}
	log.Printf("[after-turn] message %s: written by Node", messageID)
	return out != nil && out.Val("written") == true
}

// loneEscape is JSON.stringify's escape of a lone surrogate in stored text.
var loneEscape = lazyre.New(`(?i)\\ud[89a-f]`)

// readMessage is getMessageById(id).message; nil for a missing row.
func readMessage(ctx context.Context, db *sql.DB, id string) (*jsonx.Object, error) {
	var text sql.NullString
	err := db.QueryRowContext(ctx, `SELECT "message" FROM "chat_messages" WHERE "id" = ? LIMIT 1`, id).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil || !text.Valid || loneEscape.MatchString(text.String) {
		return nil, errNode
	}
	v, err := jsonx.Parse([]byte(text.String))
	if err != nil {
		return nil, errNode
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return nil, errNode
	}
	return o, nil
}

// settingEnabled is parsedSettings?.[a]?.[b]?.enabled ?? true, as a
// truthiness.
func settingEnabled(db *sql.DB, a, b string) (bool, error) {
	v, err := toolmodel.Setting(db, a, b)
	if err != nil {
		return false, errNode
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return true, nil
	}
	e := o.Val("enabled")
	if e == nil {
		return true, nil
	}
	return jsonx.Truthy(e), nil
}

// toolModelSkips are a pipeline's log lines for the three ways it skips.
type toolModelSkips struct{ none, invalid, unavailable string }

// toolModel is getEffectiveToolModel → parseModelString →
// getAIModelByProviderId: ok false (and no error) where Node skips with a
// log line.
func (s *Service) toolModel(ctx context.Context, db *sql.DB, skip toolModelSkips) (pid, mid string, ok bool, err error) {
	res, err := toolmodel.Resolve(db, false)
	if err != nil {
		return "", "", false, errNode
	}
	var model string
	switch m := res.Val("model").(type) {
	case string:
		model = m
	case nil:
	default:
		return "", "", false, errNode
	}
	if model == "" {
		logSkip(skip.none)
		return "", "", false, nil
	}
	pid, mid, parsed := embeddings.ParseModelString(model)
	if !parsed {
		logSkip(skip.invalid)
		return "", "", false, nil
	}
	lm, err := s.Gen.Model(ctx, pid, mid, toolgen.Usage{})
	if err != nil {
		return "", "", false, errNode
	}
	if lm == nil {
		logSkip(skip.unavailable)
		return "", "", false, nil
	}
	return pid, mid, true, nil
}

// logSkip logs a skip line; "" is a silent skip.
func logSkip(line string) {
	if line != "" {
		log.Print(line)
	}
}

// memory is runTurnMemory for a Go turn: the extraction, then its
// metadata write (made even when the extraction skipped).
func (s *Service) memory(threadID string, at *nodebridge.TurnAfterTurn) {
	ctx, cancel := background(threadID)
	defer cancel()
	patch, err := s.Memory(ctx, threadID, at)
	if err != nil {
		s.toNodeWake(ctx, StepMemory, threadID, at.MessageID, err.Error(), memoryWakeWhy(err))
		return
	}
	if patch == nil {
		return // nothing could be asked: the message isn't marked as extracted
	}
	s.write(ctx, threadID, at.MessageID, patch)
}
