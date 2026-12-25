package modelcaps

import (
	"strings"
	"sync"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// The patterns of model-capabilities.ts. They are JS /i regexes without
// the u flag, which fold ASCII letters only (no non-ASCII character
// matches an ASCII one), so each is matched case-sensitively against the
// id with its ASCII letters lowered; lowering keeps byte offsets.

// jsSpace is JS's \s; Go's covers ASCII only.
const jsSpace = `[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`

// jsDot is JS's . without the s flag.
const jsDot = `[^\n\r\x{2028}\x{2029}]`

// memoRegexp remembers MatchString's answers: GET /api/providers and
// /api/models ask the same patterns about the same model ids on every
// read (about a thousand ids, five to ten patterns each), and the
// backtracking matcher was half of the request's CPU.
type memoRegexp struct {
	*lazyre.Regexp
	mu   sync.Mutex
	seen map[string]bool
}

// memoMax bounds each pattern's memo; a full one starts over.
const memoMax = 8192

func memoRe(re *lazyre.Regexp) *memoRegexp { return &memoRegexp{Regexp: re} }

func (r *memoRegexp) MatchString(s string) bool {
	r.mu.Lock()
	hit, ok := r.seen[s]
	r.mu.Unlock()
	if ok {
		return hit
	}
	hit = r.Regexp.MatchString(s)
	r.mu.Lock()
	if r.seen == nil {
		r.seen = make(map[string]bool, 256)
	} else if len(r.seen) >= memoMax {
		clear(r.seen)
	}
	r.seen[strings.Clone(s)] = hit
	r.mu.Unlock()
	return hit
}

func asciiLower(s string) string {
	for i := 0; i < len(s); i++ {
		if c := s[i]; 'A' <= c && c <= 'Z' {
			b := []byte(s)
			for j := i; j < len(b); j++ {
				if c := b[j]; 'A' <= c && c <= 'Z' {
					b[j] = c + 32
				}
			}
			return string(b)
		}
	}
	return s
}

var (
	visionName = memoRe(lazyre.New(`gpt-4o|gpt-4\.1|gpt-4\.5|gpt-4-turbo|gpt-4-vision|gpt-5|(?:^|/)o3(?:-pro)?(?:-\d{4}-\d{2}-\d{2})?$|(?:^|/)o4-mini|claude-3|claude-4|claude-opus|claude-sonnet|claude-haiku|gemini-|grok-4|llama-?4|vision|pixtral|qwen[\w.-]*-?vl|qwen3\.5|qwen[\w.-]*omni|(?:^|[-_/])omni(?:[-_.]|$)|glm-\d+(?:\.\d+)?v|kimi-k2\.5|doubao[\w.-]*seed|minimax-vl|(?:^|/)step-(?:[\d.]+[a-z]?v|r1-v|3(?:$|[-.]))|(?:^|[-_/])vl(?:[-_.]|$)|internvl|llava|minicpm-v|mistral-(?:small|medium)-3|deepseek-(?:v[\d.]+-)?flash`))

	nonFunctionCallingName = memoRe(lazyre.New(`(?:^|[-_/:])(?:embed|embedding|rerank|reranker|tts|asr|whisper|audio|realtime|transcribe|moderation|guard|ocr|imagen|image|dall[-.]?e|diffusion|sdxl|flux|veo|wan|seedream|seedance|cogview|base|math|voice|mt|distill|captioner)(?:$|[-_/:.])|(?:^|[-_/:])o1-(?:preview|mini)(?:$|[-_/:.])|^chatgpt-4o-latest$`))
	functionCallingName    = memoRe(lazyre.New(`gpt-4o|gpt-4\.1|gpt-4\.5|gpt-4-turbo|gpt-5|(?:^|[/:])o[34](?:$|[-_.:/])|claude-3|claude-4|claude-opus|claude-sonnet|claude-haiku|gemini-|grok-[234]|deepseek[-_](?:chat|reasoner|flash|v?[34](?:[._-]\d+)?|r1-0528)|qwen(?:-?2\.5|-?[34](?:\.\d+)?|-(?:plus|max|turbo|flash|coder|long|vl-max|vl-plus))|qwq(?:-32b|-plus|$)|glm-[45]|kimi-k2|moonshot-v1|minimax-m[12]|doubao-(?:seed|1\.5)|mistral-(?:small|medium|large)|devstral|codestral|llama-?3\.[1-9]|llama-?4`))

	chatgpt4oLatest = memoRe(lazyre.New(`^chatgpt-4o-latest$`))
	imageModel      = memoRe(lazyre.New(`^(?:chatgpt-image|gpt-image)|mai-image|seedream|nano-banana|gemini-[\w.-]*image|grok` + jsDot + `*imag(?:e|ine)|dall[-.]?e|dall` + jsSpace + `e|stable(?:-|` + jsSpace + `)?diffusion|\bsdxl\b|\bflux\b`))

	hcNanoBanana  = memoRe(lazyre.New(`nano-banana`))
	hcGeminiImage = memoRe(lazyre.New(`gemini-` + jsDot + `*image`))
	hcGrokImage   = memoRe(lazyre.New(`grok` + jsDot + `*imag(?:e|ine)`))
	hcOpenAIImage = memoRe(lazyre.New(`^(?:chatgpt-image|gpt-image)`))
	hcModelRouter = memoRe(lazyre.New(`^model-router$`))

	acpEffortSuffix = lazyre.New(`/(?:none|minimal|low|medium|high|xhigh|max|ultra|persistent)$`)
	claudeFamily    = lazyre.New(`^(opus|sonnet|haiku|fable)` + jsSpace + `+(\d+(?:\.\d+)?)\b`)
)

// imagenWord is /(?<![a-z])imagen(?![a-z])/ on a lowered id (RE2 has no
// lookaround).
func imagenWord(l string) bool {
	for i := 0; ; {
		j := strings.Index(l[i:], "imagen")
		if j < 0 {
			return false
		}
		j += i
		end := j + len("imagen")
		if (j == 0 || !isLowerASCII(l[j-1])) && (end == len(l) || !isLowerASCII(l[end])) {
			return true
		}
		i = j + 1
	}
}

func isLowerASCII(c byte) bool { return 'a' <= c && c <= 'z' }

func isImageModel(l string) bool { return imageModel.MatchString(l) || imagenWord(l) }

// override is one HARDCODED_CAPABILITY_OVERRIDES entry.
type override struct {
	match func(lowered string) bool
	set   func(o *object)
}

var capabilityOverrides = []override{
	{chatgpt4oLatest.MatchString, func(o *object) { o.Set("functionCalling", false) }},
	{isImageModel, func(o *object) { o.Set("imageOutput", true) }},
}

// hardcoded is one HARDCODED_CAPABILITIES entry; caps builds a fresh copy.
type hardcoded struct {
	re   *memoRegexp
	caps func() *object
}

func kvs(pairs ...any) *object {
	o := newObject()
	for i := 0; i < len(pairs); i += 2 {
		o.Set(pairs[i].(string), pairs[i+1])
	}
	return o
}

var hardcodedCapabilities = []hardcoded{
	{hcNanoBanana, func() *object {
		return kvs("reasoning", true, "imageOutput", true, "streaming", true, "functionCalling", false)
	}},
	{hcGeminiImage, func() *object {
		return kvs("vision", true, "imageOutput", true, "reasoning", true, "streaming", true, "functionCalling", false)
	}},
	{hcGrokImage, func() *object {
		return kvs("imageOutput", true, "streaming", false, "functionCalling", false)
	}},
	{hcOpenAIImage, func() *object {
		return kvs("vision", true, "imageOutput", true, "streaming", false, "functionCalling", false)
	}},
	{hcModelRouter, func() *object {
		return kvs("vision", true, "functionCalling", true, "streaming", true)
	}},
}

// AcpCatalogModelID is acpCatalogModelId: the catalog id of the model
// behind an ACP agent's model entry. The family and version come from the
// description, else the name (Claude Code 2.1.3xx: `haiku` · "Haiku 5.5",
// the description only a tagline; Discord: Kotori0629).
func AcpCatalogModelID(modelID, description, name string) string {
	id := trimJS(modelID)
	if strings.HasSuffix(asciiLower(id), "[1m]") {
		id = id[:len(id)-len("[1m]")]
	}
	if loc := acpEffortSuffix.FindStringIndex(asciiLower(id)); loc != nil {
		id = id[:loc[0]]
	}
	if strings.HasPrefix(asciiLower(id), "claude-") {
		return id
	}
	for _, d := range []string{trimJS(description), trimJS(name)} {
		if m := claudeFamily.FindStringSubmatchIndex(asciiLower(d)); m != nil {
			family := jsLower(d[m[2]:m[3]])
			ver := strings.Replace(d[m[4]:m[5]], ".", "-", 1)
			return "claude-" + family + "-" + ver
		}
	}
	return id
}
