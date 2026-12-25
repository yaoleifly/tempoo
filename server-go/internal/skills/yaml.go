package skills

import (
	"errors"
	"io"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/internal/lazyre"
	"gopkg.in/yaml.v3"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// parseYAML is yaml.parse(src) of the npm yaml package (v2, defaults: YAML
// 1.2 core schema, unique keys, no merge keys) for a SKILL.md frontmatter:
// yaml.v3 builds the node tree and the scalars are resolved here the way
// the core schema does, into jsonx values. Anything it cannot read the same
// way is an error, as a yaml.parse throw is (the skill is skipped).
func parseYAML(src string) (any, error) {
	dec := yaml.NewDecoder(strings.NewReader(src))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, nil // empty source: null
		}
		return nil, err
	}
	var more yaml.Node
	if err := dec.Decode(&more); !errors.Is(err, io.EOF) {
		return nil, errors.New("source contains multiple documents")
	}
	c := &yamlConv{}
	if len(doc.Content) == 0 {
		return nil, nil
	}
	return c.value(doc.Content[0], 0)
}

type yamlConv struct{ work int }

// The npm package caps alias expansion (maxAliasCount); this caps the work.
const yamlMaxWork = 100000

func (c *yamlConv) value(n *yaml.Node, depth int) (any, error) {
	c.work++
	if c.work > yamlMaxWork || depth > 1000 {
		return nil, errors.New("yaml: document too large")
	}
	switch n.Kind {
	case yaml.AliasNode:
		if n.Alias == nil {
			return nil, errors.New("yaml: unresolved alias")
		}
		return c.value(n.Alias, depth+1)
	case yaml.ScalarNode:
		return scalar(n), nil
	case yaml.SequenceNode:
		out := make([]any, 0, len(n.Content))
		for _, e := range n.Content {
			v, err := c.value(e, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case yaml.MappingNode:
		o := jsonx.NewObject()
		var seen []any
		for i := 0; i+1 < len(n.Content); i += 2 {
			kn := n.Content[i]
			for kn.Kind == yaml.AliasNode && kn.Alias != nil {
				kn = kn.Alias
			}
			if kn.Kind != yaml.ScalarNode {
				return nil, errors.New("yaml: collection keys are not supported")
			}
			k := scalar(kn)
			for _, s := range seen {
				if sameKey(s, k) {
					return nil, errors.New("Map keys must be unique")
				}
			}
			seen = append(seen, k)
			v, err := c.value(n.Content[i+1], depth+1)
			if err != nil {
				return nil, err
			}
			o.Set(keyString(k), v)
		}
		return o, nil
	}
	return nil, errors.New("yaml: unexpected node")
}

// sameKey is the npm package's uniqueKeys test for two scalar keys:
// their resolved values are ===.
func sameKey(a, b any) bool {
	switch x := a.(type) {
	case nil:
		return b == nil
	case float64:
		y, ok := b.(float64)
		return ok && x == y
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	case string:
		y, ok := b.(string)
		return ok && x == y
	}
	return false
}

// keyString is how a scalar key becomes a JS object key: null is "",
// anything else String(value).
func keyString(k any) string {
	switch x := k.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		if x {
			return "true"
		}
		return "false"
	case float64:
		switch {
		case math.IsNaN(x):
			return "NaN"
		case math.IsInf(x, 1):
			return "Infinity"
		case math.IsInf(x, -1):
			return "-Infinity"
		}
		return jsonx.FormatNumber(x)
	}
	return ""
}

var (
	reNull   = lazyre.New(`^(?:~|[Nn]ull|NULL)?$`)
	reBool   = lazyre.New(`^(?:[Tt]rue|TRUE|[Ff]alse|FALSE)$`)
	reOct    = lazyre.New(`^0o[0-7]+$`)
	reInt    = lazyre.New(`^[-+]?[0-9]+$`)
	reHex    = lazyre.New(`^0x[0-9a-fA-F]+$`)
	reNaN    = lazyre.New(`^(?:[-+]?\.(?:inf|Inf|INF)|\.nan|\.NaN|\.NAN)$`)
	reExp    = lazyre.New(`^[-+]?(?:\.[0-9]+|[0-9]+(?:\.[0-9]*)?)[eE][-+]?[0-9]+$`)
	reFloat  = lazyre.New(`^[-+]?(?:\.[0-9]+|[0-9]+\.[0-9]*)$`)
	notPlain = yaml.DoubleQuotedStyle | yaml.SingleQuotedStyle | yaml.LiteralStyle | yaml.FoldedStyle
)

// scalar resolves a scalar node: quoted and block scalars, and those tagged
// !!str or with a tag the core schema does not know, are strings; plain ones
// go through the core schema's tests in its order.
func scalar(n *yaml.Node) any {
	if n.Style&yaml.TaggedStyle != 0 {
		switch n.ShortTag() {
		case "!!null", "!!bool", "!!int", "!!float":
			if v, ok := resolvePlain(n.Value); ok {
				return v
			}
		}
		return n.Value
	}
	if n.Style&notPlain != 0 {
		return n.Value
	}
	v, _ := resolvePlain(n.Value)
	return v
}

func resolvePlain(s string) (any, bool) {
	switch {
	case reNull.MatchString(s):
		return nil, true
	case reBool.MatchString(s):
		return s[0] == 't' || s[0] == 'T', true
	case reOct.MatchString(s):
		return bigFloat(s[2:], 8), true
	case reInt.MatchString(s):
		f, _ := strconv.ParseFloat(s, 64)
		return f, true
	case reHex.MatchString(s):
		return bigFloat(s[2:], 16), true
	case reNaN.MatchString(s):
		if strings.HasSuffix(s, "nan") || strings.HasSuffix(s, "NaN") || strings.HasSuffix(s, "NAN") {
			return math.NaN(), true
		}
		if s[0] == '-' {
			return math.Inf(-1), true
		}
		return math.Inf(1), true
	case reExp.MatchString(s), reFloat.MatchString(s):
		f, _ := strconv.ParseFloat(s, 64)
		return f, true
	}
	return s, false
}

func bigFloat(digits string, base int) float64 {
	i, ok := new(big.Int).SetString(digits, base)
	if !ok {
		return math.NaN()
	}
	f, _ := new(big.Float).SetInt(i).Float64()
	return f
}
