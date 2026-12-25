// Package lazyre is a regexp compiled the first time it is used. The server
// has some 1,600 package-level patterns, and compiling them all was most of
// what its packages did before main ran, at every launch, for patterns most
// launches never match with. Modelled on Go's own internal/lazyregexp.
package lazyre

import (
	"os"
	"regexp"
	"strings"
	"sync"
)

// Regexp is a pattern with the regexp.Regexp methods the app uses; Std is the
// compiled one. Safe for several goroutines at once.
type Regexp struct {
	src  string
	once sync.Once
	rx   *regexp.Regexp
}

// A wrong pattern would only panic where it is first used: in a test binary
// every pattern is compiled at once, so the first test run finds it.
var inTest = len(os.Args) > 0 && strings.HasSuffix(strings.TrimSuffix(os.Args[0], ".exe"), ".test")

// New is regexp.MustCompile put off until the first use.
func New(src string) *Regexp {
	r := &Regexp{src: src}
	if inTest {
		r.Std()
	}
	return r
}

// Std is the compiled pattern.
func (r *Regexp) Std() *regexp.Regexp {
	r.once.Do(func() { r.rx = regexp.MustCompile(r.src) })
	return r.rx
}

func (r *Regexp) String() string { return r.src }

func (r *Regexp) MatchString(s string) bool { return r.Std().MatchString(s) }
func (r *Regexp) Match(b []byte) bool       { return r.Std().Match(b) }

func (r *Regexp) FindString(s string) string             { return r.Std().FindString(s) }
func (r *Regexp) FindStringIndex(s string) []int         { return r.Std().FindStringIndex(s) }
func (r *Regexp) FindStringSubmatch(s string) []string   { return r.Std().FindStringSubmatch(s) }
func (r *Regexp) FindStringSubmatchIndex(s string) []int { return r.Std().FindStringSubmatchIndex(s) }
func (r *Regexp) FindAllString(s string, n int) []string { return r.Std().FindAllString(s, n) }
func (r *Regexp) FindAllStringIndex(s string, n int) [][]int {
	return r.Std().FindAllStringIndex(s, n)
}
func (r *Regexp) FindAllStringSubmatch(s string, n int) [][]string {
	return r.Std().FindAllStringSubmatch(s, n)
}
func (r *Regexp) FindAllStringSubmatchIndex(s string, n int) [][]int {
	return r.Std().FindAllStringSubmatchIndex(s, n)
}

func (r *Regexp) Find(b []byte) []byte             { return r.Std().Find(b) }
func (r *Regexp) FindIndex(b []byte) []int         { return r.Std().FindIndex(b) }
func (r *Regexp) FindSubmatch(b []byte) [][]byte   { return r.Std().FindSubmatch(b) }
func (r *Regexp) FindAll(b []byte, n int) [][]byte { return r.Std().FindAll(b, n) }
func (r *Regexp) FindAllSubmatch(b []byte, n int) [][][]byte {
	return r.Std().FindAllSubmatch(b, n)
}

func (r *Regexp) ReplaceAllString(s, repl string) string { return r.Std().ReplaceAllString(s, repl) }
func (r *Regexp) ReplaceAllLiteralString(s, repl string) string {
	return r.Std().ReplaceAllLiteralString(s, repl)
}
func (r *Regexp) ReplaceAllStringFunc(s string, repl func(string) string) string {
	return r.Std().ReplaceAllStringFunc(s, repl)
}
func (r *Regexp) ReplaceAll(b, repl []byte) []byte { return r.Std().ReplaceAll(b, repl) }

func (r *Regexp) FindSubmatchIndex(b []byte) []int { return r.Std().FindSubmatchIndex(b) }
func (r *Regexp) ExpandString(dst []byte, template, src string, match []int) []byte {
	return r.Std().ExpandString(dst, template, src, match)
}

func (r *Regexp) Split(s string, n int) []string { return r.Std().Split(s, n) }
func (r *Regexp) SubexpNames() []string          { return r.Std().SubexpNames() }
func (r *Regexp) SubexpIndex(name string) int    { return r.Std().SubexpIndex(name) }
func (r *Regexp) NumSubexp() int                 { return r.Std().NumSubexp() }
