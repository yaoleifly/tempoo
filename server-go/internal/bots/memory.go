package bots

import (
	"bufio"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// A bot's file memory is its own, the way the default Alma agent's is
// ~/.config/alma: MEMORY.md (long-term), memory/YYYY-MM-DD.md (daily
// notes) and people/<name>.md, in the folder that holds its SOUL.md.

// BotMemoryNote is one daily note.
type BotMemoryNote struct {
	Date string `json:"date"`
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// BotMemoryPerson is one people profile.
type BotMemoryPerson struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// BotMemory is GET /api/bots/:id/memory.
type BotMemory struct {
	Dir        string            `json:"dir"`
	MemoryPath string            `json:"memoryPath"`
	Memory     string            `json:"memory"`
	Notes      []BotMemoryNote   `json:"notes"`
	People     []BotMemoryPerson `json:"people"`
}

// MemoryHit is one search result: a line of a memory file, or one of the
// semantic memories the bot's conversations left.
type MemoryHit struct {
	Source  string  `json:"source"` // file | memory | chat
	Path    string  `json:"path,omitempty"`
	Line    int     `json:"line,omitempty"`
	Text    string  `json:"text,omitempty"`
	ID      string  `json:"id,omitempty"`
	Content string  `json:"content,omitempty"`
	Score   float64 `json:"score,omitempty"`
	// A chat hit: the message (Text is its snippet) and its thread.
	ThreadID    string `json:"threadId,omitempty"`
	ThreadTitle string `json:"threadTitle,omitempty"`
	MessageID   string `json:"messageId,omitempty"`
	Author      string `json:"author,omitempty"`
	Timestamp   string `json:"timestamp,omitempty"`
}

const (
	maxMemoryBytes = 1 << 20
	maxNotesListed = 60
	maxHitText     = 400
)

var noteDateRE = lazyre.New(`^\d{4}-\d{2}-\d{2}$`)

// MemoryDir is the folder a bot keeps its file memory in: the config folder
// for the default bot, the bot's own folder (next to its SOUL.md) for the
// others.
func (r *Registry) MemoryDir(b *BotProfile) string {
	if b == nil || b.IsDefault {
		return r.configDir
	}
	return filepath.Join(r.configDir, "bots", b.ID)
}

// ReadMemory lists a bot's memory: MEMORY.md, its daily notes (newest
// first) and its people profiles.
func (r *Registry) ReadMemory(b *BotProfile) (*BotMemory, error) {
	dir := r.MemoryDir(b)
	out := &BotMemory{Dir: dir, MemoryPath: filepath.Join(dir, "MEMORY.md"), Notes: []BotMemoryNote{}, People: []BotMemoryPerson{}}
	if raw, err := os.ReadFile(out.MemoryPath); err == nil {
		out.Memory = string(raw)
	}
	if ents, err := os.ReadDir(filepath.Join(dir, "memory")); err == nil {
		for _, e := range ents {
			date, ok := strings.CutSuffix(e.Name(), ".md")
			if e.IsDir() || !ok || !noteDateRE.MatchString(date) {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			out.Notes = append(out.Notes, BotMemoryNote{Date: date, Path: filepath.Join(dir, "memory", e.Name()), Size: info.Size()})
		}
		sort.Slice(out.Notes, func(i, j int) bool { return out.Notes[i].Date > out.Notes[j].Date })
		if len(out.Notes) > maxNotesListed {
			out.Notes = out.Notes[:maxNotesListed]
		}
	}
	if ents, err := os.ReadDir(filepath.Join(dir, "people")); err == nil {
		for _, e := range ents {
			name, ok := strings.CutSuffix(e.Name(), ".md")
			if e.IsDir() || !ok || name == "" || strings.EqualFold(name, "README") {
				continue
			}
			out.People = append(out.People, BotMemoryPerson{Name: name, Path: filepath.Join(dir, "people", e.Name())})
		}
		sort.Slice(out.People, func(i, j int) bool { return strings.ToLower(out.People[i].Name) < strings.ToLower(out.People[j].Name) })
	}
	return out, nil
}

// WriteMemory replaces a bot's MEMORY.md.
func (r *Registry) WriteMemory(b *BotProfile, content string) error {
	if b == nil {
		return berr(404, "Bot not found")
	}
	if len(content) > maxMemoryBytes {
		return berr(413, "MEMORY.md is too large (1 MB at most)")
	}
	dir := r.MemoryDir(b)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	p := filepath.Join(dir, "MEMORY.md")
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// ReadNote is one daily note; ok false when the bot has none that day.
func (r *Registry) ReadNote(b *BotProfile, date string) (string, bool, error) {
	if !noteDateRE.MatchString(date) {
		return "", false, berr(400, "date must be YYYY-MM-DD")
	}
	raw, err := os.ReadFile(filepath.Join(r.MemoryDir(b), "memory", date+".md"))
	if os.IsNotExist(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return string(raw), true, nil
}

// SearchMemoryFiles finds the lines of a bot's memory files that hold every
// word of q (case-insensitive), MEMORY.md first, then the daily notes
// newest first, then people. When no line holds them all, lines holding
// any of them are returned.
func (r *Registry) SearchMemoryFiles(b *BotProfile, q string, limit int) []MemoryHit {
	terms := strings.Fields(strings.ToLower(q))
	if len(terms) == 0 {
		return []MemoryHit{}
	}
	if limit <= 0 {
		limit = 20
	}
	mem, _ := r.ReadMemory(b)
	files := []string{mem.MemoryPath}
	for _, n := range mem.Notes {
		files = append(files, n.Path)
	}
	for _, p := range mem.People {
		files = append(files, p.Path)
	}
	all := searchFiles(files, terms, limit, true)
	if len(all) == 0 && len(terms) > 1 {
		all = searchFiles(files, terms, limit, false)
	}
	return all
}

func searchFiles(files []string, terms []string, limit int, every bool) []MemoryHit {
	out := []MemoryHit{}
	for _, p := range files {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64*1024), maxMemoryBytes)
		line := 0
		for sc.Scan() {
			line++
			text := sc.Text()
			low := strings.ToLower(text)
			hit := every
			for _, t := range terms {
				has := strings.Contains(low, t)
				if every && !has {
					hit = false
					break
				}
				if !every && has {
					hit = true
					break
				}
			}
			if !hit {
				continue
			}
			text = strings.TrimSpace(text)
			if len(text) > maxHitText {
				text = truncateUTF8(text, maxHitText) + "…"
			}
			out = append(out, MemoryHit{Source: "file", Path: p, Line: line, Text: text})
			if len(out) >= limit {
				f.Close()
				return out
			}
		}
		f.Close()
	}
	return out
}

func registerMemoryRoutes(reg *router.Registry, deps RoutesDeps) {
	bots := deps.Orchestrator.Registry
	getBot := func(w http.ResponseWriter, r *http.Request) *BotProfile {
		bot, err := bots.GetBot(r.Context(), router.Param(r, "id"))
		if err != nil {
			_ = writeErr(w, r, err)
			return nil
		}
		if bot == nil {
			_ = writeErr(w, r, berr(404, "Bot not found"))
			return nil
		}
		return bot
	}

	reg.Handle("GET", "/api/bots/:id/memory", Group, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		bot := getBot(w, r)
		if bot == nil {
			return nil
		}
		mem, err := bots.ReadMemory(bot)
		if err != nil {
			return writeErr(w, r, err)
		}
		httpx.JSON(w, r, http.StatusOK, mem)
		return nil
	})

	reg.Handle("PUT", "/api/bots/:id/memory", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		m := parseMap(body)
		bot := getBot(w, r)
		if bot == nil {
			return nil
		}
		isTool, id := deps.readTurnAuth(r, m)
		if isTool && (id == nil || id.BotID != bot.ID) && !(bot.IsDefault && deps.plainChatCall(r, m)) {
			return writeErr(w, r, berr(403, "A bot may only update its own memory"))
		}
		content, ok := m["content"].(string)
		if !ok {
			return writeErr(w, r, berr(400, "content is required"))
		}
		if err := bots.WriteMemory(bot, content); err != nil {
			return writeErr(w, r, err)
		}
		mem, err := bots.ReadMemory(bot)
		if err != nil {
			return writeErr(w, r, err)
		}
		bots.emitChange()
		httpx.JSON(w, r, http.StatusOK, mem)
		return nil
	})

	reg.Handle("GET", "/api/bots/:id/memory/notes/:date", Group, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		bot := getBot(w, r)
		if bot == nil {
			return nil
		}
		date := router.Param(r, "date")
		content, ok, err := bots.ReadNote(bot, date)
		if err != nil {
			return writeErr(w, r, err)
		}
		if !ok {
			return writeErr(w, r, berr(404, "No note on "+date))
		}
		httpx.JSON(w, r, http.StatusOK, map[string]any{"date": date, "content": content})
		return nil
	})

	reg.Handle("GET", "/api/bots/:id/memory/search", Group, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		bot := getBot(w, r)
		if bot == nil {
			return nil
		}
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		if q == "" {
			return writeErr(w, r, berr(400, "q is required"))
		}
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit <= 0 || limit > 100 {
			limit = 20
		}
		hits := bots.SearchMemoryFiles(bot, q, limit)
		if deps.SearchMemories != nil {
			hits = append(hits, deps.SearchMemories(r.Context(), bot, q, limit)...)
		}
		// What was said in the bot's own chats, unless chats=0. Fewer than
		// the stores above: they hold what was kept on purpose.
		if deps.SearchChats != nil && r.URL.Query().Get("chats") != "0" {
			hits = append(hits, deps.SearchChats(r.Context(), bot, q, min(limit, 10))...)
		}
		httpx.JSON(w, r, http.StatusOK, map[string]any{"results": hits})
		return nil
	})

	reg.Handle("GET", "/api/bots/:id/routines", Group, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		bot := getBot(w, r)
		if bot == nil {
			return nil
		}
		routines := []any{}
		if deps.ListRoutines != nil {
			list, err := deps.ListRoutines(r.Context(), bot)
			if err != nil {
				return writeErr(w, r, err)
			}
			routines = append(routines, list...)
		}
		httpx.JSON(w, r, http.StatusOK, map[string]any{"routines": routines})
		return nil
	})
}

// RoutineBotID is the bot a cron job belongs to ("" = the default Alma
// agent): payload.botId.
func RoutineBotID(payload map[string]any) string {
	id, _ := payload["botId"].(string)
	id = strings.TrimSpace(id)
	if id == DefaultBotID {
		return ""
	}
	return id
}

// RoutineBelongsTo reports whether a job with payload belongs to bot.
func RoutineBelongsTo(bot *BotProfile, payload map[string]any) bool {
	id := RoutineBotID(payload)
	if bot == nil || bot.IsDefault {
		return id == ""
	}
	return id == bot.ID || id == bot.Slug
}
