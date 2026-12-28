package nupdate

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// ReleasesURL lists the published releases with their notes: the GitHub
// releases of the repo the feeds are built from.
// One page of maxNotesVersions: every release carries its ~34 assets, so a
// page of 100 was 6.6 MB to read for a few lines of notes each.
const ReleasesURL = "https://api.github.com/repos/yetone/alma-releases/releases?per_page=30"

// ReleasesAtomURL is the same releases' Atom feed (the latest 10, notes as
// HTML). github.com serves it outside the API's 60-an-hour limit per
// address, which a proxy's or a campus's shared address runs out of, so it
// stands in when the API refuses (Discord: tangcuyu, 0.4.903).
const ReleasesAtomURL = "https://github.com/yetone/alma-releases/releases.atom"

// NotesListFile is the releases' notes beside the feed (updates.alma.now),
// in ReleasesURL's JSON: the tag and body of the latest 30, translations
// included, written by the release workflow before the feeds go live.
// GitHub is out of reach for many users in China, who then saw the feed's
// English notes only, in a Chinese UI (Discord: 光明).
const NotesListFile = "release-notes.json"

func listsVersion(rels []release, v string) bool {
	for _, r := range rels {
		if strings.TrimPrefix(strings.TrimSpace(r.TagName), "v") == v && !r.Draft {
			return true
		}
	}
	return false
}

// notesCacheFile keeps the last releases list read, under CacheDir, for a
// check that can reach neither.
const notesCacheFile = "release-notes.json"

// maxNotesVersions caps how many versions' notes one update shows.
const maxNotesVersions = 30

type release struct {
	TagName    string `json:"tag_name"`
	Body       string `json:"body"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
}

// notesSince fetches the notes of every version after from up to to,
// newest first. A feed only carries the notes of the version it offers,
// so someone several versions behind would otherwise see one version's
// changes (Discord: tangcuyu).
func (u *Updater) notesSince(ctx context.Context, feedURL *url.URL, from, to string) (string, error) {
	// near: the list beside the feed when it has not caught up with to,
	// better than the cache when GitHub is out of reach too.
	var near []release
	if u.NotesBesideFeed && feedURL != nil {
		nearURL := feedURL.ResolveReference(&url.URL{Path: NotesListFile}).String()
		rels, err := u.fetchReleases(ctx, nearURL, decodeReleasesJSON)
		switch {
		case err != nil:
			log.Printf("nupdate: release notes: %v; trying GitHub", err)
		case listsVersion(rels, to):
			u.saveNotesCache(rels)
			return mergeNotes(rels, from, to, u.language()), nil
		default:
			log.Printf("nupdate: release notes: %s lists no %s yet; trying GitHub", nearURL, to)
			near = rels
		}
	}
	if u.NotesURL == "" {
		if near != nil {
			return mergeNotes(near, from, to, u.language()), nil
		}
		return "", nil
	}
	rels, err := u.fetchReleases(ctx, u.NotesURL, decodeReleasesJSON)
	if err != nil && u.NotesFeedURL != "" {
		log.Printf("nupdate: release notes: %v; trying %s", err, u.NotesFeedURL)
		var ferr error
		if rels, ferr = u.fetchReleases(ctx, u.NotesFeedURL, decodeReleasesAtom); ferr == nil {
			err = nil
		} else {
			err = fmt.Errorf("%v; %v", err, ferr)
		}
	}
	if err != nil && near != nil {
		log.Printf("nupdate: release notes: %v; using %s", err, NotesListFile)
		rels, err = near, nil
	}
	if err != nil {
		cached, cerr := u.loadNotesCache()
		if cerr != nil || len(cached) == 0 {
			return "", err
		}
		log.Printf("nupdate: release notes: %v; using the cached list", err)
		rels = cached
	} else {
		u.saveNotesCache(rels)
	}
	return mergeNotes(rels, from, to, u.language()), nil
}

func (u *Updater) language() string {
	if u.Language == nil {
		return "en"
	}
	return u.Language()
}

func (u *Updater) fetchReleases(ctx context.Context, rawURL string, decode func(io.Reader) ([]release, error)) ([]release, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	if strings.Contains(rawURL, "api.github.com") {
		req.Header.Set("Accept", "application/vnd.github+json")
	}
	resp, err := u.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("nupdate: %s: %s", rawURL, resp.Status)
	}
	return decode(io.LimitReader(resp.Body, 16<<20))
}

func decodeReleasesJSON(r io.Reader) ([]release, error) {
	var rels []release
	err := json.NewDecoder(r).Decode(&rels)
	return rels, err
}

type atomFeed struct {
	Entries []struct {
		ID      string `xml:"id"`
		Content string `xml:"content"`
	} `xml:"entry"`
}

// decodeReleasesAtom reads GitHub's releases.atom: the tag ends each
// entry's id (tag:github.com,2008:Repository/1109049119/v0.4.907) and the
// notes are the release's markdown rendered to HTML.
func decodeReleasesAtom(r io.Reader) ([]release, error) {
	var f atomFeed
	if err := xml.NewDecoder(r).Decode(&f); err != nil {
		return nil, err
	}
	var rels []release
	for _, e := range f.Entries {
		id := strings.TrimSpace(e.ID)
		tag := id[strings.LastIndex(id, "/")+1:]
		if tag == "" {
			continue
		}
		rels = append(rels, release{TagName: tag, Body: htmlNotesToMarkdown(e.Content)})
	}
	if len(rels) == 0 {
		return nil, fmt.Errorf("nupdate: releases feed lists no releases")
	}
	return rels, nil
}

var (
	atomDetails = lazyre.New(`(?i)<details[^>]*>`)
	atomSummary = lazyre.New(`(?is)<summary[^>]*>(.*?)</summary>`)
	atomDetEnd  = lazyre.New(`(?i)</details\s*>`)
	atomHeading = lazyre.New(`(?is)<h([1-6])[^>]*>(.*?)</h[1-6]>`)
	atomItem    = lazyre.New(`(?is)<li[^>]*>(.*?)</li>`)
	atomStrong  = lazyre.New(`(?is)<(?:strong|b)>(.*?)</(?:strong|b)>`)
	atomCode    = lazyre.New(`(?is)<code>(.*?)</code>`)
	atomBreak   = lazyre.New(`(?i)<br\s*/?>|</p>`)
	atomTag     = lazyre.New(`(?s)<[^>]*>`)
	atomBlank   = lazyre.New(`\n{3,}`)
	atomTable   = lazyre.New(`(?is)<table[^>]*>(.*?)</table\s*>`)
	atomRow     = lazyre.New(`(?is)<tr[^>]*>(.*?)</tr\s*>`)
	atomCell    = lazyre.New(`(?is)<t[hd][^>]*>(.*?)</t[hd]\s*>`)
	atomSpace   = lazyre.New(`\s+`)
	atomRule    = lazyre.New(`(?i)<hr\s*/?>`)
)

// atomTableMarkdown turns a <table> back into a pipe table, its first row
// the header: the release notes' before/after numbers are tables, and their
// cells read as one run of text once the tags were gone.
func atomTableMarkdown(m string) string {
	var lines []string
	for _, r := range atomRow.FindAllStringSubmatch(atomTable.FindStringSubmatch(m)[1], -1) {
		var cells []string
		for _, cm := range atomCell.FindAllStringSubmatch(r[1], -1) {
			cell := atomBreak.ReplaceAllString(cm[1], " ")
			cell = strings.TrimSpace(atomSpace.ReplaceAllString(cell, " "))
			cells = append(cells, strings.ReplaceAll(cell, "|", `\|`))
		}
		if len(cells) == 0 {
			continue
		}
		lines = append(lines, "| "+strings.Join(cells, " | ")+" |")
		if len(lines) == 1 {
			lines = append(lines, strings.TrimSuffix(strings.Repeat("| --- ", len(cells)), " ")+" |")
		}
	}
	if len(lines) == 0 {
		return "\n"
	}
	return "\n\n" + strings.Join(lines, "\n") + "\n\n"
}

// htmlNotesToMarkdown turns the notes' HTML back into the markdown the
// update dialog reads: headings, list items, tables, bold and code. A release's
// translations (<details><summary>中文</summary>…</details>, see
// localizeNotes) keep their details and summary tags, as in the markdown
// the API returns. The \x00 marks can't come from XML, so tags in the text
// itself stay text.
func htmlNotesToMarkdown(s string) string {
	s = atomDetails.ReplaceAllString(s, "\n\x00details\x00\n")
	s = atomSummary.ReplaceAllStringFunc(s, func(m string) string {
		return "\x00summary\x00" + atomTag.ReplaceAllString(atomSummary.FindStringSubmatch(m)[1], "") + "\x00/summary\x00\n\n"
	})
	s = atomDetEnd.ReplaceAllString(s, "\n\x00/details\x00\n")
	s = atomTable.ReplaceAllStringFunc(s, atomTableMarkdown)
	s = atomHeading.ReplaceAllStringFunc(s, func(m string) string {
		g := atomHeading.FindStringSubmatch(m)
		return "\n" + strings.Repeat("#", int(g[1][0]-'0')) + " " + strings.TrimSpace(g[2]) + "\n\n"
	})
	s = atomItem.ReplaceAllString(s, "- $1\n")
	s = atomStrong.ReplaceAllString(s, "**$1**")
	s = atomCode.ReplaceAllString(s, "`$1`")
	s = atomRule.ReplaceAllString(s, "\n\n---\n\n")
	s = atomBreak.ReplaceAllString(s, "\n")
	s = atomTag.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = strings.NewReplacer("\x00details\x00", "<details>", "\x00/details\x00", "</details>", "\x00summary\x00", "<summary>", "\x00/summary\x00", "</summary>").Replace(s)
	var out []string
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimRight(l, " \t")
		// A list's items sit on consecutive lines.
		if n := len(out); strings.HasPrefix(l, "- ") && n >= 2 && out[n-1] == "" && strings.HasPrefix(out[n-2], "- ") {
			out = out[:n-1]
		}
		out = append(out, l)
	}
	return strings.TrimSpace(atomBlank.ReplaceAllString(strings.Join(out, "\n"), "\n\n"))
}

func (u *Updater) loadNotesCache() ([]release, error) {
	if u.CacheDir == "" {
		return nil, os.ErrNotExist
	}
	b, err := os.ReadFile(filepath.Join(u.CacheDir, notesCacheFile))
	if err != nil {
		return nil, err
	}
	var rels []release
	return rels, json.Unmarshal(b, &rels)
}

// saveNotesCache merges rels into the cached list, so versions an Atom
// feed's 10 leave out stay known.
func (u *Updater) saveNotesCache(rels []release) {
	if u.CacheDir == "" {
		return
	}
	old, _ := u.loadNotesCache()
	byTag := map[string]bool{}
	merged := append([]release(nil), rels...)
	for _, r := range rels {
		byTag[r.TagName] = true
	}
	for _, r := range old {
		if !byTag[r.TagName] {
			merged = append(merged, r)
		}
	}
	sort.SliceStable(merged, func(i, j int) bool {
		return Compare(strings.TrimPrefix(merged[i].TagName, "v"), strings.TrimPrefix(merged[j].TagName, "v")) > 0
	})
	if len(merged) > 2*maxNotesVersions {
		merged = merged[:2*maxNotesVersions]
	}
	b, err := json.Marshal(merged)
	if err != nil {
		return
	}
	if err := os.MkdirAll(u.CacheDir, 0o755); err != nil {
		return
	}
	tmp := filepath.Join(u.CacheDir, notesCacheFile+".tmp")
	if os.WriteFile(tmp, b, 0o644) == nil {
		os.Rename(tmp, filepath.Join(u.CacheDir, notesCacheFile))
	}
}

// mergeNotes joins the notes of the releases in (from, to], newest first,
// each under a "## <version>" heading, in lang where a release has it.
func mergeNotes(rels []release, from, to, lang string) string {
	type entry struct{ version, body string }
	var picked []entry
	seen := map[string]bool{}
	for _, r := range rels {
		v := strings.TrimPrefix(strings.TrimSpace(r.TagName), "v")
		if v == "" || r.Draft || r.Prerelease || seen[v] {
			continue
		}
		if Compare(v, from) <= 0 || Compare(v, to) > 0 {
			continue
		}
		seen[v] = true
		body := localizeNotes(r.Body, lang)
		picked = append(picked, entry{v, body})
	}
	sort.SliceStable(picked, func(i, j int) bool { return Compare(picked[i].version, picked[j].version) > 0 })
	if len(picked) > maxNotesVersions {
		picked = picked[:maxNotesVersions]
	}
	var b strings.Builder
	for _, e := range picked {
		// Some releases carry the heading themselves, under what was added
		// above their notes.
		head := "## " + e.version
		lines := slices.DeleteFunc(strings.Split(e.body, "\n"), func(l string) bool { return strings.TrimSpace(l) == head })
		body := strings.TrimSpace(strings.Join(lines, "\n"))
		body = strings.TrimSpace(head + "\n\n" + atomBlank.ReplaceAllString(body, "\n\n"))
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(body)
	}
	return b.String()
}

// A release's notes are English, followed by a collapsed section for each
// translation the release workflow (yetone/alma-releases,
// publish-platform.yml) wrote:
//
//	## Features
//	- …
//
//	<details lang="zh-CN">
//	<summary>中文</summary>
//
//	## 新功能
//	- …
//
//	</details>
//
// GitHub shows the English with the translations folded under it, and its
// Atom feed keeps <details> and <summary> but not their attributes, so the
// summary names the language (lang is only a hint). Releases from before
// carry English alone.
var notesSection = lazyre.New(`(?is)<details([^>]*)>\s*<summary[^>]*>(.*?)</summary>(.*?)</details\s*>`)

// atomCodeSpan is inline code: names and commands, in no language.
var atomCodeSpan = lazyre.New("`[^`\n]*`")

var notesLangAttr = lazyre.New(`(?i)\blang\s*=\s*["']?([a-z]{2})`)

// notesSectionLang names the translation a section holds: "zh", "ja", or
// "" for a <details> that is part of the notes themselves.
func notesSectionLang(attrs, summary string) string {
	switch strings.ToLower(strings.TrimSpace(atomTag.ReplaceAllString(summary, ""))) {
	case "中文", "简体中文", "簡體中文", "chinese", "simplified chinese":
		return "zh"
	case "日本語", "japanese":
		return "ja"
	}
	if m := notesLangAttr.FindStringSubmatch(attrs); m != nil {
		if l := strings.ToLower(m[1]); l == "zh" || l == "ja" {
			return l
		}
	}
	return ""
}

// A rule cuts a release's notes into parts: numbers added above the notes by
// hand stand in one part per language, the English first. The blank line
// before it is what tells a rule from a heading's underline.
var notesRule = lazyre.New(`\n[ \t]*\n[ \t]*-{3,}[ \t]*(?:\n|$)`)

// notesPart is one part of a release's notes, with its translations.
type notesPart struct {
	text string
	lang string
	in   map[string]string
}

// notesParts cuts a release's notes at their rules (one inside a <details>
// belongs to it), and puts each part written in another language with the
// English part before it.
func notesParts(body string) []notesPart {
	var parts []notesPart
	add := func(s string) {
		p := notesPart{in: map[string]string{}}
		s = notesSection.ReplaceAllStringFunc(s, func(m string) string {
			g := notesSection.FindStringSubmatch(m)
			l := notesSectionLang(g[1], g[2])
			if l == "" {
				return m
			}
			if t := strings.TrimSpace(g[3]); t != "" && p.in[l] == "" {
				p.in[l] = t
			}
			return ""
		})
		p.text = strings.TrimSpace(atomBlank.ReplaceAllString(s, "\n\n"))
		p.lang = notesWrittenIn(p.text)
		if p.text == "" && len(p.in) == 0 {
			return
		}
		if n := len(parts); n > 0 && parts[n-1].lang == "" {
			last := parts[n-1]
			if p.lang != "" && last.in[p.lang] == "" && len(p.in) == 0 {
				last.in[p.lang] = p.text
				return
			}
			if p.text == "" {
				for l, t := range p.in {
					if last.in[l] == "" {
						last.in[l] = t
					}
				}
				return
			}
		}
		parts = append(parts, p)
	}
	folded := notesSection.FindAllStringIndex(body, -1)
	from := 0
	for _, r := range notesRule.FindAllStringIndex(body, -1) {
		inside := false
		for _, f := range folded {
			inside = inside || f[0] <= r[0] && r[1] <= f[1]
		}
		if !inside {
			add(body[from:r[0]])
			from = r[1]
		}
	}
	add(body[from:])
	return parts
}

// notesWrittenIn names the language a part is written in: "zh", "ja", or ""
// for English and what can't be told. English notes quote Chinese names and
// Chinese ones are full of English words, so it goes by how much there is of
// each: a Chinese character stands for about as much as three letters.
func notesWrittenIn(s string) string {
	var latin, han, kana int
	for _, r := range atomCodeSpan.ReplaceAllString(s, "") {
		switch {
		case r < 0x80 && unicode.IsLetter(r):
			latin++
		case unicode.Is(unicode.Han, r):
			han++
		case unicode.In(r, unicode.Hiragana, unicode.Katakana):
			kana++
		}
	}
	switch {
	case 3*(han+kana) <= latin:
		return ""
	case kana*4 > han:
		return "ja"
	}
	return "zh"
}

// localizeNotes picks lang's translation out of a release's notes, part by
// part; a part without one stays in English.
func localizeNotes(body, lang string) string {
	var picked []string
	for _, p := range notesParts(strings.ReplaceAll(body, "\r\n", "\n")) {
		t := p.in[lang]
		if t == "" {
			t = p.text
		}
		if t != "" {
			picked = append(picked, t)
		}
	}
	return strings.Join(picked, "\n\n---\n\n")
}
