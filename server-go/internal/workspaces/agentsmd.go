package workspaces

// renderAgentsMd of electron/agentsMd.ts in Go: the AGENTS.md files on the way
// down to a project's folder, for the system prompt of Alma's own turns. The
// two render the same text, and the same fixture tests hold them to it.

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	agentsMdName = "AGENTS.md"
	// agentsMdBudget is what all the files together may take, as in Codex.
	agentsMdBudget = 32 * 1024
	// agentsMdMaxFile: a file above it is named, not read.
	agentsMdMaxFile = 1 << 20
	// agentsMdMinCut: less room than this shows nothing useful of a file.
	agentsMdMinCut = 1024
)

type agentsMdFile struct {
	path string
	text string
	cut  bool // text is only its beginning
	left bool // nothing of it fits
}

// readAgentsMd reads one folder's AGENTS.md: ok is false without one, and for
// one that is empty or not UTF-8.
func readAgentsMd(dir string) (f agentsMdFile, ok bool) {
	p := filepath.Join(dir, agentsMdName)
	info, err := os.Stat(p)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return f, false
	}
	f.path = p
	if info.Size() > agentsMdMaxFile {
		f.left = true
		return f, true
	}
	file, err := os.Open(p)
	if err != nil {
		return f, false
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, agentsMdMaxFile))
	if err != nil || !utf8.Valid(raw) {
		return f, false
	}
	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	text := strings.Trim(strings.ReplaceAll(string(raw), "\r\n", "\n"), " \t\r\n")
	// The block ends where Alma ends it.
	f.text = strings.ReplaceAll(text, "</project_instructions", "<\\/project_instructions")
	return f, f.text != ""
}

// sharedDir reports a folder anyone may leave a file in (/tmp): what lies
// there is nobody's rule for the project under it.
func sharedDir(dir string) bool {
	info, err := os.Stat(dir)
	return err == nil && info.Mode()&os.ModeSticky != 0 && info.Mode().Perm()&0o002 != 0
}

// cutText is the beginning of text in at most n bytes, whole lines when it
// has any.
func cutText(text string, n int) string {
	head := text[:n]
	if i := strings.LastIndexByte(head, '\n'); i > 0 {
		return strings.TrimRight(head[:i], " \t\r\n")
	}
	for n > 0 && !utf8.RuneStart(text[n]) {
		n--
	}
	return text[:n]
}

// agentsMdFiles are the files from the outermost folder down to root. The
// nearest get their room first.
func agentsMdFiles(root string) []agentsMdFile {
	var files []agentsMdFile // nearest first
	room := agentsMdBudget
	dir := filepath.Clean(root)
	for first := true; ; first = false {
		parent := filepath.Dir(dir)
		if parent == dir { // the disk itself is no project
			break
		}
		if first || !sharedDir(dir) {
			if f, ok := readAgentsMd(dir); ok {
				same := false
				for _, g := range files {
					same = same || (!g.left && !g.cut && !f.left && g.text == f.text)
				}
				if !same {
					switch {
					case f.left:
					case len(f.text) <= room:
						room -= len(f.text)
					case room >= agentsMdMinCut:
						f.text, f.cut = cutText(f.text, room), true
						room = 0
					default:
						f.left = true
						room = 0
					}
					files = append(files, f)
				}
			}
		}
		dir = parent
	}
	for i, j := 0, len(files)-1; i < j; i, j = i+1, j-1 {
		files[i], files[j] = files[j], files[i]
	}
	return files
}

// renderAgentsMd is the <project_instructions> block; "" when no folder on
// the way has an AGENTS.md.
func renderAgentsMd(root string) string {
	if !filepath.IsAbs(root) {
		return ""
	}
	files := agentsMdFiles(root)
	if len(files) == 0 {
		return ""
	}
	lines := []string{
		"<project_instructions>",
		"The user keeps instructions for work in this folder in AGENTS.md files. They are below, from the outermost folder down to the working directory. " +
			"Follow them; where two disagree, the one further down wins, and what the user says in this conversation wins over all of them. " +
			"A subfolder may have an AGENTS.md of its own: read it before you work there.",
	}
	var left []string
	for _, f := range files {
		if f.left {
			left = append(left, "- "+f.path)
			continue
		}
		lines = append(lines, "", "# "+f.path, "", f.text)
		if f.cut {
			lines = append(lines, "", "(Only its beginning is here. Read the file for the rest.)")
		}
	}
	if len(left) > 0 {
		lines = append(lines, "", "Too long to include. Read them before you change anything here:")
		lines = append(lines, left...)
	}
	lines = append(lines, "</project_instructions>")
	return strings.Join(lines, "\n")
}
