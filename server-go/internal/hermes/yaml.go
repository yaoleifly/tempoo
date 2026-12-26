package hermes

// YAML.parse (npm yaml 2.x, YAML 1.2 core schema, uniqueKeys) for the
// `<tool_call>` YAML-body recovery. yaml.v3 supplies the syntax tree; plain
// scalars are resolved here by the core-schema rules instead of yaml.v3's
// own, and the tree becomes jsjson values the way yaml's toJS builds plain
// objects (keys stringified, null key -> "").

import (
	"errors"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/internal/lazyre"
	"gopkg.in/yaml.v3"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

var (
	yamlNullRe  = lazyre.New(`^(?:~|[Nn]ull|NULL)?$`)
	yamlBoolRe  = lazyre.New(`^(?:[Tt]rue|TRUE|[Ff]alse|FALSE)$`)
	yamlIntRe   = lazyre.New(`^[-+]?[0-9]+$`)
	yamlOctRe   = lazyre.New(`^0o[0-7]+$`)
	yamlHexRe   = lazyre.New(`^0x[0-9a-fA-F]+$`)
	yamlFloatRe = lazyre.New(`^[-+]?(?:\.[0-9]+|[0-9]+(?:\.[0-9]*)?)(?:[eE][-+]?[0-9]+)?$`)
	yamlInfRe   = lazyre.New(`^[-+]?\.(?:inf|Inf|INF)$`)
	yamlNaNRe   = lazyre.New(`^\.(?:nan|NaN|NAN)$`)
)

var errYamlUnsupported = errors.New("yaml: unsupported construct")

// yamlParse: ok=false is a throw.
func yamlParse(src string) (any, bool) {
	dec := yaml.NewDecoder(strings.NewReader(src))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if err == io.EOF {
			return nil, true // empty document -> null
		}
		return nil, false
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, false // a second document (or a syntax error) throws
	}
	if len(doc.Content) == 0 {
		return nil, true
	}
	v, err := yamlNodeToJS(doc.Content[0], 0)
	if err != nil {
		return nil, false
	}
	return v, true
}

func yamlScalarToJS(n *yaml.Node) any {
	quoted := n.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle|yaml.LiteralStyle|yaml.FoldedStyle) != 0
	if quoted {
		return n.Value
	}
	if n.Style&yaml.TaggedStyle != 0 && n.Tag != "!!int" && n.Tag != "!!float" && n.Tag != "!!bool" && n.Tag != "!!null" {
		return n.Value
	}
	s := n.Value
	switch {
	case yamlNullRe.MatchString(s):
		return nil
	case yamlBoolRe.MatchString(s):
		return s[0] == 't' || s[0] == 'T'
	case yamlOctRe.MatchString(s):
		v, _ := strconv.ParseUint(s[2:], 8, 64)
		return float64(v)
	case yamlIntRe.MatchString(s):
		v, _ := strconv.ParseFloat(s, 64)
		return v
	case yamlHexRe.MatchString(s):
		v, err := strconv.ParseUint(s[2:], 16, 64)
		if err != nil {
			f, _ := strconv.ParseFloat("0x"+s[2:]+"p0", 64)
			return f
		}
		return float64(v)
	case yamlInfRe.MatchString(s):
		if s[0] == '-' {
			return math.Inf(-1)
		}
		return math.Inf(1)
	case yamlNaNRe.MatchString(s):
		return math.NaN()
	case yamlFloatRe.MatchString(s):
		v, _ := strconv.ParseFloat(s, 64)
		return v
	}
	return s
}

func yamlKeyString(v any) (string, error) {
	switch t := v.(type) {
	case nil:
		return "", nil
	case string:
		return t, nil
	case bool:
		if t {
			return "true", nil
		}
		return "false", nil
	case float64:
		switch {
		case math.IsNaN(t):
			return "NaN", nil
		case math.IsInf(t, 1):
			return "Infinity", nil
		case math.IsInf(t, -1):
			return "-Infinity", nil
		}
		return jsonx.FormatNumber(t), nil
	}
	return "", errYamlUnsupported
}

func yamlSameKey(a, b any) bool {
	if fa, ok := a.(float64); ok {
		fb, ok := b.(float64)
		return ok && (fa == fb || (math.IsNaN(fa) && math.IsNaN(fb)))
	}
	return a == b
}

func yamlNodeToJS(n *yaml.Node, depth int) (any, error) {
	if depth > 512 {
		return nil, errYamlUnsupported
	}
	switch n.Kind {
	case yaml.ScalarNode:
		return yamlScalarToJS(n), nil
	case yaml.AliasNode:
		if n.Alias == nil {
			return nil, errYamlUnsupported
		}
		return yamlNodeToJS(n.Alias, depth+1)
	case yaml.SequenceNode:
		out := make([]any, 0, len(n.Content))
		for _, c := range n.Content {
			v, err := yamlNodeToJS(c, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case yaml.MappingNode:
		obj := jsjson.NewObject()
		var seen []any
		for i := 0; i+1 < len(n.Content); i += 2 {
			kn := n.Content[i]
			if kn.Kind == yaml.AliasNode && kn.Alias != nil {
				kn = kn.Alias
			}
			if kn.Kind != yaml.ScalarNode {
				return nil, errYamlUnsupported
			}
			kv := yamlScalarToJS(kn)
			for _, s := range seen {
				if yamlSameKey(s, kv) {
					return nil, errYamlUnsupported // uniqueKeys
				}
			}
			seen = append(seen, kv)
			key, err := yamlKeyString(kv)
			if err != nil {
				return nil, err
			}
			v, err := yamlNodeToJS(n.Content[i+1], depth+1)
			if err != nil {
				return nil, err
			}
			obj.Set(key, v)
		}
		return obj, nil
	case yaml.DocumentNode:
		if len(n.Content) == 0 {
			return nil, nil
		}
		return yamlNodeToJS(n.Content[0], depth+1)
	}
	return nil, errYamlUnsupported
}
