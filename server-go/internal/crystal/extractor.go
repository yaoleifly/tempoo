package crystal

import (
	"context"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/llmsession"
)

// The turn-end extractor of electron/crystal/extractor.ts (B21).

// extractorSystem is SYSTEM_PROMPT.
const extractorSystem = "You extract names. From the user's message, pick out the words the user uses to refer to specific things: people, projects, products, code names, nicknames, concepts, modules and so on.\n" +
	"Rules:\n" +
	"- Only take words the user wrote, exactly as they wrote them (same language, same case). Never translate them.\n" +
	"- Leave out general words in any language (this, that, thing, problem, feature, plan, code, file and the like).\n" +
	"- Leave out whole sentences, verb phrases and descriptive clauses.\n" +
	"- Each name is 2-24 characters long.\n" +
	"- Answer with a strict JSON array of strings, e.g. [\"Alma\",\"Project Atlas\",\"rear-view mirror\"]. If there is nothing to extract, answer [].\n" +
	"- Answer with JSON only, no explanation."

// maxTurnsPerRun is MAX_TURNS_PER_RUN.
const maxTurnsPerRun = 3

var proseStrip = []*lazyre.Regexp{
	lazyre.New("(?s)```.*?```"),
	lazyre.New(`(?s)<system-reminder>.*?</system-reminder>`),
	lazyre.New(`(?s)<appshot.*?</appshot>`),
	lazyre.New(`(?s)<picked-element>.*?</picked-element>`),
}

// stripToUserProse is stripToUserProse.
func stripToUserProse(text string) string {
	for _, re := range proseStrip {
		text = re.ReplaceAllLiteralString(text, " ")
	}
	var keep []string
	for _, line := range strings.Split(text, "\n") {
		if len16(line) <= 240 {
			keep = append(keep, line)
		}
	}
	return slice16(strings.Join(keep, "\n"), 1500)
}

// parseExtractedTerms is parseExtractedTerms.
func parseExtractedTerms(raw string, ok bool) []string {
	if !ok || raw == "" {
		return nil
	}
	v, err := jsonx.Parse([]byte(stripFence(raw)))
	a, isArr := v.([]any)
	if err != nil || !isArr {
		return nil
	}
	var out []string
	for _, t := range a {
		if s, ok := t.(string); ok {
			out = append(out, s)
			if len(out) == 16 {
				break
			}
		}
	}
	return out
}

type seedVector struct {
	key string
	vec []float64
}

// ServeNode answers Node's POST /__alma_go/crystal-node: {op:'turn-end',
// threadId} is scheduleCrystalExtraction.
func (s *Service) ServeNode(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	v, err := jsonx.Parse(data)
	o, ok := jsonx.AsObject(v)
	if err != nil || !ok || o.Val("op") != "turn-end" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	threadID, ok := o.Val("threadId").(string)
	if !ok {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	s.Schedule(threadID)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"ok":true}`))
}

// Schedule is scheduleCrystalExtraction: one run per thread 400ms after
// the first turn end that finds none pending.
func (s *Service) Schedule(threadID string) {
	s.emu.Lock()
	if s.pending == nil {
		s.pending = map[string]bool{}
	}
	if s.pending[threadID] {
		s.emu.Unlock()
		return
	}
	s.pending[threadID] = true
	s.wg.Add(1)
	s.emu.Unlock()
	d := s.Debounce
	if d == 0 {
		d = 400 * time.Millisecond
	}
	time.AfterFunc(d, func() {
		defer s.wg.Done()
		s.emu.Lock()
		delete(s.pending, threadID)
		s.emu.Unlock()
		// The extractor's model calls name the chat as x-session-id.
		if err := s.extractForThread(llmsession.With(context.Background(), threadID), threadID); err != nil {
			s.logf("[Crystal] extraction failed: %v", err)
		}
	})
}

// Wait blocks until the scheduled runs have finished (tests, shutdown).
func (s *Service) Wait() { s.wg.Wait() }

func (s *Service) extractForThread(ctx context.Context, threadID string) error {
	if s.Bridge == nil {
		return nil
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	turns, err := s.Bridge.CrystalTurns(ctx, threadID)
	if err != nil || !turns.Found {
		return err
	}
	cfg, err := storedConfig(ctx, db)
	if err != nil {
		return err // a config Go does not read the same way: this run is skipped
	}
	broadcast := s.broadcast(ctx)
	rows := turns.Rows
	cut := max(len(rows)-maxTurnsPerRun, 0)
	for _, stale := range rows[:cut] {
		if err := markAnchorProcessed(ctx, db, stale.ID); err != nil {
			return err
		}
	}
	for _, row := range rows[cut:] {
		if err := markAnchorProcessed(ctx, db, row.ID); err != nil {
			return err
		}
		if !row.Read || jsonx.TrimJS(row.Text) == "" {
			continue
		}
		occ := occurrence{threadID, row.ID, row.Day}
		s.mu.Lock()
		missed, err := scanSeedsForTurn(ctx, db, row.Text, occ, broadcast)
		s.mu.Unlock()
		if err != nil {
			return dbErr(err)
		}
		if cfg.Val("semanticScanEnabled") == true {
			if err := s.scanSemantically(ctx, missed, row.Text, occ, broadcast); err != nil {
				return err
			}
		}
		if cfg.Val("passiveEnabled") != true {
			continue
		}
		prose := stripToUserProse(row.Text)
		if len16(jsonx.TrimJS(prose)) < 4 {
			continue
		}
		raw, got, err := s.Bridge.CrystalSmallText(ctx, extractorSystem, prose)
		if err != nil {
			s.logf("[Crystal] small-model call: %v", err)
		}
		terms := parseExtractedTerms(raw, got && err == nil)
		if len(terms) > 0 {
			s.mu.Lock()
			err := recordTermOccurrences(ctx, db, terms, occ, cfg, broadcast)
			s.mu.Unlock()
			if err != nil {
				return err
			}
		}
	}
	dd, _ := cfg.Val("dormantDays").(float64)
	s.mu.Lock()
	defer s.mu.Unlock()
	return sweepIdleNuclei(ctx, db, dd)
}

// scanSemantically is scanSeedsSemantically.
func (s *Service) scanSemantically(ctx context.Context, seeds []*crystalRow, rawText string, occ occurrence, broadcast broadcastFn) error {
	if len(seeds) == 0 {
		return nil
	}
	text := slice16(jsonx.TrimJS(rawText), 800)
	if len16(text) < 8 {
		return nil
	}
	vecs, ready, err := s.Bridge.CrystalEmbedLocal(ctx, []string{text})
	if err != nil || !ready || vecs[0] == nil {
		return nil
	}
	turnVec := vecs[0]
	db, err := s.db()
	if err != nil {
		return err
	}
	for _, seed := range seeds {
		key, ok := seedKey(seed)
		if !ok {
			return errOdd
		}
		s.emu.Lock()
		cached, hit := s.seedVec[seed.ID]
		s.emu.Unlock()
		if !hit || cached.key != key {
			vs, ready, err := s.Bridge.CrystalEmbedLocal(ctx, []string{key})
			if err != nil || !ready || vs[0] == nil {
				continue // one seed failing must not stop the others
			}
			cached = seedVector{key, vs[0]}
			s.emu.Lock()
			if s.seedVec == nil {
				s.seedVec = map[string]seedVector{}
			}
			s.seedVec[seed.ID] = cached
			s.emu.Unlock()
		}
		if cosine(cached.vec, turnVec) >= semanticThreshold {
			s.mu.Lock()
			err := attachSeedMaterial(ctx, db, seed, occ, "auto-semantic", broadcast)
			s.mu.Unlock()
			if err != nil {
				continue
			}
		}
	}
	return nil
}
