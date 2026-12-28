package app

// Inline code that names a file, as async-code-block.tsx's AsyncCode shows
// it: a link (text-primary, no background; hover bg-primary/10 and an
// underline) titled "Preview in sidebar", which opens the file in the
// dock's Files tab (fileReference.ts's openFileReferenceLive), or says it
// is not in the workspace.

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"golang.org/x/text/unicode/norm"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// tsFileRefScheme marks a link made of inline code naming a file.
const tsFileRefScheme = "alma-fileref:"

var (
	tsLineSuffix  = lazyre.New(`:(\d+)(?::\d+)?$`)
	tsAbsolute    = lazyre.New(`^(/|[A-Za-z]:/)`)
	tsCodeish     = lazyre.New("[\\s()<>{}\\[\\]\"'`;=|*?!$%^&@,]")
	tsExt         = lazyre.New(`\.[A-Za-z][A-Za-z0-9]{0,7}$`)
	tsNonFilename = lazyre.New("[<>\"|?*`]")
	tsCodeURL     = lazyre.New(`^https?://\S+$`)
	// tsBareDomain is a host name ending in a web top-level domain that is
	// not also a common file extension (course.educg.net, www.example.com):
	// its "extension" is the domain's, so its shape alone names no file.
	tsBareDomain = lazyre.New(`(?i)^(?:[a-z0-9](?:[a-z0-9-]*[a-z0-9])?\.)+(?:com|net|org|cn|edu|gov|io|dev|app|ai|co|me|xyz|top|uk|jp|de|fr|ru|tech|site|tv|now|cloud|online|biz|us|hk|tw|kr|eu|gg|fm|page|link|work|space|shop|store|blog|news|wiki|email|tools)$`)
)

// tsLooksLikeFilePath is looksLikeFilePath: a path-shaped string whose
// last segment has a letter-initial extension. A bare domain name is not
// one (Discord: sukkk): `course.educg.net` in a reply is a site, and its
// click said "course.educg.net is not in this workspace"; a file that
// really has such a name still links through the workspace's tree.
func tsLooksLikeFilePath(raw string) bool {
	s := tsLineSuffix.ReplaceAllString(strings.TrimSpace(raw), "")
	if s == "" || len([]rune(s)) > 256 || tsCodeish.MatchString(s) || tsBareDomain.MatchString(s) {
		return false
	}
	base := s
	if i := strings.LastIndexAny(s, `/\`); i >= 0 {
		base = s[i+1:]
	}
	return tsExt.MatchString(base)
}

func tsLooksLikeAbsoluteFilePath(p string) bool {
	if len([]rune(p)) > 512 || tsNonFilename.MatchString(p) {
		return false
	}
	base := p[strings.LastIndex(p, "/")+1:]
	return tsExt.MatchString(strings.TrimSpace(base))
}

func tsFoldPath(p string) string { return strings.ToLower(norm.NFC.String(p)) }

// tsResolveFileRef is resolveFileReference: raw as a workspace-relative
// path in tree (exact, else the one path it is a suffix of, else the same
// ignoring case and normalisation), or an absolute path outside ws; ""
// when it names no file.
func tsResolveFileRef(raw string, tree []*api.ArtFileNode, ws string) string {
	text := fileLinkClean(raw) // lead_filelinks.go: \\?\C:\…
	if text == "" || len([]rune(text)) > 512 || strings.Contains(text, "\n") {
		return ""
	}
	if m := tsLineSuffix.FindStringIndex(text); m != nil {
		text = text[:m[0]]
	}
	if text == "" {
		return ""
	}
	cand := strings.TrimPrefix(strings.ReplaceAll(text, `\`, "/"), "./")
	if tsAbsolute.MatchString(cand) {
		w := strings.TrimRight(strings.ReplaceAll(ws, `\`, "/"), "/")
		switch {
		case w != "" && cand == w:
			return ""
		case w != "" && strings.HasPrefix(cand, w+"/"):
			cand = cand[len(w)+1:]
		case tsLooksLikeAbsoluteFilePath(cand):
			return cand
		default:
			return ""
		}
	}
	if cand == "" || len(tree) == 0 {
		return ""
	}
	ix := tsTreeIndexOf(tree)
	if _, ok := ix.exact[cand]; ok {
		return cand
	}
	if p := ix.suffix[cand]; p != "" {
		return p // "" also when it is ambiguous
	}
	if _, ok := ix.suffix[cand]; ok {
		return ""
	}
	return ix.folded[tsFoldPath(cand)]
}

// tsTreeIndex is a tree's files for tsResolveFileRef: the paths, and the
// one path each "/"-bounded suffix ends (as is and folded; "" when more
// than one does). Every inline code span of a reply asked the tree, and
// each ask walked it, copying and NFC-folding all its paths: in a
// workspace of 20,000 files a long reply's code spans held the UI thread
// for seconds and Windows said Alma was not responding (Discord: Sloan).
type tsTreeIndex struct {
	exact          map[string]struct{}
	suffix, folded map[string]string
}

var tsTreeCache struct {
	mu    sync.Mutex
	first *api.ArtFileNode
	n     int
	ix    *tsTreeIndex
}

// tsTreeIndexOf is tree's index, built once per tree (a new tree is a new
// slice: artSetTree, c1ArtStreamTree).
func tsTreeIndexOf(tree []*api.ArtFileNode) *tsTreeIndex {
	c := &tsTreeCache
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ix != nil && c.first == tree[0] && c.n == len(tree) {
		return c.ix
	}
	ix := &tsTreeIndex{exact: map[string]struct{}{}, suffix: map[string]string{}, folded: map[string]string{}}
	add := func(m map[string]string, p, key string) {
		for i := 0; i < len(key); i++ {
			if key[i] != '/' {
				continue
			}
			k := key[i+1:]
			if q, ok := m[k]; ok && q != p {
				m[k] = "" // ambiguous
			} else if !ok {
				m[k] = p
			}
		}
	}
	var walk func([]*api.ArtFileNode)
	walk = func(ns []*api.ArtFileNode) {
		for _, n := range ns {
			if n.Type == "file" {
				p := strings.ReplaceAll(n.Path, `\`, "/")
				ix.exact[p] = struct{}{}
				add(ix.suffix, p, p)
				add(ix.folded, p, tsFoldPath(p))
			}
			walk(n.Children)
		}
	}
	walk(tree)
	c.first, c.n, c.ix = tree[0], len(tree), ix
	return ix
}

// tsMdOptions makes inline code naming a file a link in the reply's
// prose and its thinking (and so the Task result, which copies the
// prose's), as AsyncCode does: shape alone, or a match in the workspace's
// tree, makes it one; the click resolves it against the tree then.
func (a *App) tsMdOptions(p *theme.Palette, s *msgUIState) {
	codeLink := func(code string) (string, string) {
		if dest := a.tsCodeAddress(code); dest != "" {
			return dest, "" // ts_codelink.go
		}
		t := strings.TrimSpace(code)
		if t == "" || tsCodeURL.MatchString(t) {
			return "", ""
		}
		st := a.artS()
		abs, dir := a.tsLocalPath(st, t)
		if dir {
			return tsFileRefScheme + code, mxDirActionLabel(abs)
		}
		if abs == "" && !tsLooksLikeFilePath(t) && !hdcRemoteLooksLikeAbsFile(t) && tsResolveFileRef(t, st.files.tree, st.wsPath) == "" {
			return "", ""
		}
		return tsFileRefScheme + code, i18n.T("chat.endResource.reviewInSidebar", "Preview in sidebar")
	}
	wrap := func(prev func(string, ui.Element)) func(string, ui.Element) {
		return func(dest string, l ui.Element) {
			if raw, ok := strings.CutPrefix(dest, tsFileRefScheme); ok {
				a.tsFileRefElement(p, raw, l)
				return
			}
			if prev != nil {
				prev(dest, l)
			}
		}
	}
	s.prose.CodeLink, s.think.CodeLink = codeLink, codeLink
	s.prose.CodeLinkRev, s.think.CodeLinkRev = pathLateFinds.Load, pathLateFinds.Load
	s.prose.LinkElement, s.think.LinkElement = wrap(s.prose.LinkElement), wrap(s.think.LinkElement)
	a.tsCodeLinkOptions(p, &s.prose) // ts_codelink.go
	a.tsCodeLinkOptions(p, &s.think)
}

// tsFileRefElement styles and wires a file reference's link: rounded,
// hover bg-primary/10 with the link's underline, and the click.
func (a *App) tsFileRefElement(p *theme.Palette, raw string, l ui.Element) {
	l.LinkTarget(tsFileRefScheme + raw) // its right-click menu (ts_fileref_menu.go), not the message's
	if l.Hovered() {
		l.Background(p.Primary.Alpha(.1))
	}
	if l.Clicked() {
		a.tsOpenFileRef(raw)
	}
}

// tsOpenFileRef is openFileReferenceLive: open what raw names in the
// dock's Files tab; when the tree has no such file, look for it in the
// folders of the threads the chat leads (lead_filelinks.go), then read
// the tree again (it lags a file written moments ago) before saying where
// it was looked for.
// tsEffectiveWS returns the workspace to resolve file references against.
// When the dock is still bound to another thread (e.g. a closed dock after
// switching to a new thread whose session workspace was provisioned lazily),
// it falls back to the current thread's workspace instead of the stale dock
// binding and kicks off artBind when requested (Discord: dalek).
func (a *App) tsEffectiveWS(s *artState, triggerBind bool) (wsID, wsPath string, tree []*api.ArtFileNode) {
	if s == nil {
		return "", "", nil
	}
	if !s.hd && a.current != "" {
		if w := a.cvThreadWorkspace(); w != nil && w.Path != "" && (s.threadID != a.current || s.wsID != w.ID || s.wsPath == "") {
			if triggerBind && !s.binding && a.client != nil {
				a.artBind(a.current)
			}
			return w.ID, w.Path, nil
		}
		if s.threadID != "" && s.threadID != a.current {
			if triggerBind && !s.binding && a.client != nil {
				a.artBind(a.current)
			}
			return "", "", nil
		}
	}
	return s.wsID, s.wsPath, s.files.tree
}

func (a *App) tsOpenFileRef(raw string) {
	defer pathsPatient()() // slow_paths.go
	s := a.artS()
	name := raw
	_, line, _ := hdcSplitLoc(fileLinkClean(raw))
	if abs, dir := a.tsLocalPath(s, raw); dir { // a folder: Finder / File Explorer (a .app bundle reveals rather than launches)
		mxOpenDirOrReveal(abs)
		return
	}
	raw = fileLinkClean(a.tsHomePath(s, raw)) // ~/… is the chat computer's home folder, wherever the workspace is
	if p := strings.TrimSpace(raw); artIsHTML(p) && c1ArtIsAbs(p) && a.c1ArtFilePath(p) == p && a.artOpenAbsHTML(p) {
		return // a page outside the workspace renders, as its file card does
	}
	wsID, wsPath, tree := a.tsEffectiveWS(s, true)
	if wsID != "" && wsID == s.wsID {
		if p := tsResolveFileRef(raw, tree, wsPath); p != "" {
			a.tsOpenFileAt(s, p, line)
			return
		}
	}
	abs, dirs := a.tsLeadFileRef(s, raw)
	if abs != "" {
		if wsID == "" || wsID != s.wsID { // no workspace or dock bind still catching up: preview absolute path in dock (Discord: Lifesign, dalek)
			if !s.hd && !hdcRunsWhenOpened(abs) {
				a.artOpenChatFile(abs)
				a.artSetExplorerCollapsed(s, true)
				a.w5().res.foldOnOpen = s.files.pending
				if line > 0 {
					s.files.gotoPath, s.files.gotoLine = s.files.pending, line
				}
				return
			}
			a.hdcOpenLocalFile(abs, line, 0, 0)
			return
		}
		a.tsOpenFileAt(s, tsDockPath(wsPath, abs), line)
		return
	}
	// In a remote chat, local disk probes are skipped (tsLeadFileRef returns
	// empty). Open absolute file paths directly in the right sidebar via the
	// remote server's /api/files-abs(-binary) route, even when the chat has
	// no workspace or the dock bind is still in flight.
	if a.artSide(s).remote {
		if p := tsResolveFileRef(raw, nil, ""); p != "" && c1ArtIsAbs(p) {
			a.artOpenChatFile(p)
			a.artSetExplorerCollapsed(s, true)
			a.w5().res.foldOnOpen = s.files.pending
			if line > 0 {
				s.files.gotoPath, s.files.gotoLine = s.files.pending, line
			}
			return
		}
	}
	notFound := func() {
		a.showError(a.tsFileRefNotFound(name, dirs))
	}
	if wsID == "" {
		if len(dirs) > 1 || fileLinkRooted(fileLinkClean(raw)) {
			notFound()
		}
		return
	}
	c := s.cl(a)
	if c == nil {
		notFound()
		return
	}
	id := wsID
	go func() {
		ctx, cancel := context.WithTimeout(artCtx(a), 10*time.Second)
		defer cancel()
		files, _, err := c.ArtFiles(ctx, id, true) // ga1: hidden folders too (an agent's .scratch/…)
		a.update(func() {
			curID, curPath, _ := a.tsEffectiveWS(s, false)
			if err == nil && curID == id {
				if s.wsID == id && s.wsHidden { // ga1: the tree the explorer shows only
					a.artSetTree(s, files)
				}
				if p := tsResolveFileRef(raw, files, curPath); p != "" {
					if s.wsID != id {
						target := p
						if !c1ArtIsAbs(p) && curPath != "" {
							target = rcJoin(curPath, p)
						}
						a.artOpenChatFile(target)
						a.artSetExplorerCollapsed(s, true)
						a.w5().res.foldOnOpen = s.files.pending
						if line > 0 {
							s.files.gotoPath, s.files.gotoLine = s.files.pending, line
						}
						return
					}
					a.tsOpenFileAt(s, p, line)
					return
				}
				if abs, _ := a.tsLeadFileRef(s, raw); abs != "" { // written since
					if s.wsID != id {
						a.artOpenChatFile(abs)
						a.artSetExplorerCollapsed(s, true)
						a.w5().res.foldOnOpen = s.files.pending
						if line > 0 {
							s.files.gotoPath, s.files.gotoLine = s.files.pending, line
						}
						return
					}
					a.tsOpenFileAt(s, tsDockPath(curPath, abs), line)
					return
				}
			}
			notFound()
		})
	}()
}

// tsLeadFileRef is the file raw names on this computer when the chat's
// tree has none: under the chat's folder, a folder of a thread it leads,
// or the git checkout one of those is in, the first that has it; an
// absolute path as written. dirs is where a relative one was looked for.
// A chat on another computer has its files there: none.
func (a *App) tsLeadFileRef(s *artState, raw string) (abs string, dirs []string) {
	if s == nil || a.artSide(s).remote {
		return "", nil
	}
	p := fileLinkClean(raw)
	if m := tsLineSuffix.FindStringIndex(p); m != nil {
		p = p[:m[0]]
	}
	if p == "" || strings.Contains(p, "\n") {
		return "", nil
	}
	_, wsPath, _ := a.tsEffectiveWS(s, false)
	var kids []string
	if !s.hd {
		id := a.current
		if id == "" {
			id = s.threadID
		}
		kids = a.leadChildFolders(leadAlmaRef(id))
	}
	dirs = fileLinkPlaces(wsPath, kids)
	abs, _ = fileLinkFind(p, dirs, hdcHome())
	return abs, dirs
}

// tsLocalPath is what raw names on this computer by where it is, raw
// being absolute or in the home folder (~, ~/…, ~\…, perhaps with a
// :line): a file, or a folder (dir). "" for a relative path, one that is
// not there, and in a chat whose files are on another computer.
func (a *App) tsLocalPath(s *artState, raw string) (abs string, dir bool) {
	p := fileLinkClean(raw)
	if m := tsLineSuffix.FindStringIndex(p); m != nil {
		p = p[:m[0]]
	}
	if p == "" || len(p) > 1024 || strings.Contains(p, "\n") || !fileLinkRooted(p) || a.artWorkspaceIsRemote(s) {
		return "", false
	}
	if d := fileLinkFolder(p, hdcHome()); d != "" {
		return d, true
	}
	abs, _ = fileLinkFind(p, nil, hdcHome())
	return abs, false
}

// tsHomePath is raw with its ~ (the home folder: ~/…, ~\… as Windows
// writes it) spelled out, as the path an absolute reference opens by; raw
// as it is otherwise, and in a chat on another computer (its ~ is there).
// Before, ~/… was looked for as a path of the workspace, and a click said
// it was not in it (X: @Xezn_w).
func (a *App) tsHomePath(s *artState, raw string) string {
	p := fileLinkClean(raw)
	if !fileLinkHomeRel(p) {
		return raw
	}
	if a.artWorkspaceIsRemote(s) {
		_, wsPath, _ := a.tsEffectiveWS(s, false)
		if home := rcInferHome(wsPath); home != "" {
			rest := strings.TrimLeft(p[1:], `/\`)
			if rest == "" {
				return home
			}
			return rcJoin(home, rest)
		}
		return raw
	}
	if x := hdcResolvePath(p, "", hdcHome()); x != "" {
		return x
	}
	return raw
}

// tsDockPath is how the dock opens abs: as a path of the workspace ws
// when it is in it (the tree lags a file written moments ago), else as
// it is, with / between its folders.
func tsDockPath(ws, abs string) string {
	if ws != "" {
		if rel, err := filepath.Rel(ws, abs); err == nil && rel != "." && !filepath.IsAbs(rel) &&
			rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.ToSlash(abs)
}

// tsFileRefNotFound is what a click on a file reference no folder has
// says: the folders it was looked for in, when the chat leads threads.
func (a *App) tsFileRefNotFound(raw string, dirs []string) string {
	return fileLinkNotFound(raw, dirs, func() string {
		return i18n.T("chat.fileReference.notFound", "{{name}} is not in this workspace", "name", strings.TrimSpace(raw))
	})
}

// tsOpenFile is the open action fileReference.ts is given: the dock open
// on Files with the explorer folded away, the file's folders expanded in
// the tree, the file in the preview.
func (a *App) tsOpenFile(s *artState, p string) { a.tsOpenFileAt(s, p, 0) }

func (a *App) tsOpenFileAt(s *artState, p string, line int) {
	if artIsHTML(p) && s.cl(a) != nil && s.wsID != "" { // a page renders, as its file card does (Discord: Lifesign)
		a.artOpen(artTabPreview)
		a.artBrowserOpenHTML(s, p)
		return
	}
	a.artOpen(artTabFiles)
	st := &s.files
	if st.expanded == nil {
		st.expanded = map[string]bool{}
	}
	for _, d := range artParentDirs(p) {
		st.expanded[d] = true
	}
	st.reveal = p
	if line > 0 {
		st.gotoPath, st.gotoLine = p, line
	}
	a.artSetExplorerCollapsed(s, true)
	a.artSelectFile(s, p)
}
