package sidecar

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Options says how StartWith starts a backend.
type Options struct {
	// Port to use (0: Port()).
	Port int
	// Attach to a backend that already answers on Port instead of
	// starting one (the app does; --self-test does not).
	Attach bool
	// DataDir overrides DataDir() for the started server.
	DataDir string
	// Env is added to the server's environment, after everything else.
	Env []string
	// EnvLater, when set, is called once a server is to be started, and
	// what it returns is added after Env: a slow lookup (the keychain)
	// runs while StartWith looks for a running server and the login
	// shell's PATH, not before.
	EnvLater func() []string
	// Output takes the server's stdout and stderr (default: os.Stderr).
	Output io.Writer
	// OnSpawn is told of the server as soon as it is started, before it
	// answers, so that a quit while it starts can stop it.
	OnSpawn func(*Server)
	// AppVersion is the current desktop app version, used to detect and
	// restart a stale background daemon after an app update.
	AppVersion string
	// KeychainService is the OS credential-store service name (e.g.
	// com.yetone.alma) written into refreshed daemon definitions.
	KeychainService string
}

// Launch is how to start the backend.
type Launch struct {
	Name string
	Args []string
	// Env is added to the server's environment.
	Env []string
	// Bundled is true for the server packaged inside the app.
	Bundled bool
	// BundleDir is the alma-server bundle root when Bundled is true.
	BundleDir string
	// GoServer is true when Name is the bundled go/alma-server binary.
	GoServer bool
	// GoMissing is true when the bundle should have a Go server and has none
	// (an antivirus took it, an update was cut short): Name is Node alone.
	GoMissing bool
	// Source says where Launch came from, for logs and --self-test.
	Source string
}

// BundleDir is the alma-server directory packaged with the app
// (cmd/almapack): Contents/Resources/alma-server on macOS, alma-server next
// to the executable elsewhere. It holds
//
//	runtime/node[.exe]  the Node runtime the native modules were built for
//	lib/server.mjs      the headless server (pnpm build:server)
//	go/alma-server[.exe] the Go server, in front of Node (server-go)
//	lib/node_modules    its native and external modules
//	resources/          bundled skills, the alma CLI, tts, vendor tools
func BundleDir(exe string) string {
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	dir := filepath.Dir(exe)
	if runtime.GOOS == "darwin" && filepath.Base(dir) == "MacOS" {
		return filepath.Join(filepath.Dir(dir), "Resources", "alma-server")
	}
	return filepath.Join(dir, "alma-server")
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// Resolve returns how to start the backend, first found of:
//   - ALMA_SERVER_CMD, a command line split on spaces;
//   - the bundled server: BundleDir's runtime/node lib/server.mjs;
//   - a bundled alma-server launcher (bin/alma-server[.cmd], the Linux
//     server package's layout);
//   - node <repo>/bin/server.mjs in a development checkout, found walking
//     up from the working directory, then from the executable.
func Resolve() (*Launch, error) {
	if v := strings.TrimSpace(os.Getenv("ALMA_SERVER_CMD")); v != "" {
		f := strings.Fields(v)
		return &Launch{Name: f[0], Args: f[1:], Source: "ALMA_SERVER_CMD"}, nil
	}
	exe, _ := os.Executable()
	if exe != "" {
		if l := resolveBundle(BundleDir(exe)); l != nil {
			return l, nil
		}
	}
	var starts []string
	if wd, err := os.Getwd(); err == nil {
		starts = append(starts, wd)
	}
	if exe != "" {
		starts = append(starts, filepath.Dir(exe))
	}
	for _, start := range starts {
		for d := start; ; d = filepath.Dir(d) {
			mjs := filepath.Join(d, "bin", "server.mjs")
			if isFile(mjs) {
				return &Launch{Name: "node", Args: []string{mjs}, Source: "dev: " + mjs}, nil
			}
			if filepath.Dir(d) == d {
				break
			}
		}
	}
	return nil, errors.New("no Alma backend found: run the Alma app or alma-server, set ALMA_SERVER_CMD, or run `pnpm build:server` in the repo")
}

func resolveBundle(dir string) *Launch {
	node := filepath.Join(dir, "runtime", "node")
	if runtime.GOOS == "windows" {
		node += ".exe"
	}
	node = Z1BundleNode(dir, node) // z1_runtime.go: runtime/alma-server
	server := filepath.Join(dir, "lib", "server.mjs")
	if isFile(node) && isFile(server) {
		env := []string{
			"ALMA_RESOURCES_PATH=" + filepath.Join(dir, "resources"),
			// The server spawns `node` for the alma CLI and skills: the
			// bundled one, which the native modules match.
			"PATH=" + filepath.Dir(node) + string(os.PathListSeparator) + os.Getenv("PATH"),
			"ALMA_NATIVE_BUNDLE=1",
			// getAppPath() of the headless server: where it looks for
			// caltool/CalTool.app (calendarDateSources.ts) and dev fallbacks.
			"ALMA_APP_PATH=" + dir,
		}
		// The Go server (server-go's alma-server) answers in front of Node
		// and runs it as its child; ALMA_GO_SERVER=0 starts Node alone.
		goServer := GoServerPath(dir)
		goOff := os.Getenv("ALMA_GO_SERVER") == "0"
		if goServer == "" || goOff {
			return &Launch{Name: node, Args: []string{server}, Env: env, Bundled: true, BundleDir: dir, GoMissing: !goOff, Source: "bundle: " + dir}
		}
		goEnv := append(append([]string(nil), env...), "ALMA_NODE_BIN="+node, "ALMA_NODE_SERVER="+server)
		return &Launch{Name: goServer, Env: goEnv, Bundled: true, BundleDir: dir, GoServer: true, Source: "bundle (Go): " + dir}
	}
	for _, name := range []string{"alma-server", "alma-server.cmd"} {
		if p := filepath.Join(dir, "bin", name); isFile(p) {
			return &Launch{Name: p, Bundled: true, BundleDir: dir, Source: "bundle: " + p}
		}
	}
	return nil
}

// GoServerPath is the bundle's Go server, go/alma-server[.exe], or "" when
// the bundle has none.
func GoServerPath(dir string) string {
	p := filepath.Join(dir, "go", "alma-server")
	if runtime.GOOS == "windows" {
		p += ".exe"
	}
	if isFile(p) {
		return p
	}
	return ""
}

// ServerScriptVersion reads lib/server.mjs's "// alma-version: X.Y.Z" header
// from a bundle directory, or "" if absent.
func ServerScriptVersion(dir string) string {
	if dir == "" {
		return ""
	}
	f, err := os.Open(filepath.Join(dir, "lib", "server.mjs"))
	if err != nil {
		return ""
	}
	defer f.Close()
	buf := make([]byte, 1024)
	n, _ := io.ReadFull(f, buf)
	for _, line := range strings.SplitN(string(buf[:n]), "\n", 8) {
		if v, ok := strings.CutPrefix(strings.TrimRight(line, "\r"), "// alma-version: "); ok {
			if v = strings.TrimSpace(v); v != "" {
				return v
			}
		}
	}
	return ""
}

// BundleVersion reads the server version from a bundle directory: VERSION
// ("alma-server X.Y.Z") first, then lib/server.mjs's "// alma-version: X.Y.Z"
// header. Returns "" if neither exists.
func BundleVersion(dir string) string {
	if dir == "" {
		return ""
	}
	if b, err := os.ReadFile(filepath.Join(dir, "VERSION")); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(line), "alma-server "); ok {
				if v = strings.TrimSpace(v); v != "" {
					return v
				}
			}
		}
		if first := strings.TrimSpace(strings.SplitN(string(b), "\n", 2)[0]); first != "" && !strings.ContainsAny(first, " \t") {
			return first
		}
	}
	return ServerScriptVersion(dir)
}
