package mcpoauth

import (
	"errors"
	"math"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// The SDK's zod schemas (shared/auth.js), as checks. A value that fails
// one is an error, as with zod; the message is not zod's (deviation).

type kind int

const (
	kStr    kind = iota // z.string()
	kURL                // SafeUrlSchema / z.string().url()
	kOptURL             // OptionalSafeUrlSchema: a URL or ""
	kStrArr             // z.array(z.string())
	kURLArr             // z.array(SafeUrlSchema)
	kBool               // z.boolean()
	kNum                // z.number()
	kAny                // z.any()
)

type field struct {
	name     string
	k        kind
	required bool
}

var schemeRE = lazyre.New(`^[A-Za-z][A-Za-z0-9+.\-]*:`)

// isURL is z.url() plus SafeUrl's scheme refusal. An http(s) URL is held
// to what Go can vouch for; another scheme passes on its shape (deviation:
// WHATWG may refuse some).
func isURL(v any) bool {
	s, ok := v.(string)
	if !ok {
		return false
	}
	if _, ok := parseURL(s); ok {
		return true
	}
	if !schemeRE.MatchString(s) {
		return false
	}
	sc := strings.ToLower(s[:strings.IndexByte(s, ':')])
	switch sc {
	case "http", "https", "javascript", "data", "vbscript":
		return false
	}
	return true
}

func check(o *jsonx.Object, fields []field) error {
	for _, f := range fields {
		v, has := o.Get(f.name)
		if !has {
			if f.required {
				return errors.New(f.name + ": Required")
			}
			continue
		}
		ok := true
		switch f.k {
		case kStr:
			_, ok = v.(string)
		case kURL:
			ok = isURL(v)
		case kOptURL:
			ok = v == "" || isURL(v)
		case kStrArr, kURLArr:
			a, isArr := v.([]any)
			ok = isArr
			for _, e := range a {
				if _, s := e.(string); !s || f.k == kURLArr && !isURL(e) {
					ok = false
				}
			}
		case kBool:
			_, ok = v.(bool)
		case kNum:
			n, isNum := v.(float64)
			ok = isNum && !math.IsInf(n, 0)
		}
		if !ok {
			return errors.New(f.name + ": Invalid input")
		}
	}
	return nil
}

func parseObject(v any, fields []field) (*jsonx.Object, error) {
	o, ok := jsonx.AsObject(v)
	if !ok {
		return nil, errors.New("Invalid input: expected object")
	}
	if err := check(o, fields); err != nil {
		return nil, err
	}
	return o, nil
}

var prmFields = []field{
	{"resource", kURL, true},
	{"authorization_servers", kURLArr, false},
	{"jwks_uri", kURL, false},
	{"scopes_supported", kStrArr, false},
	{"bearer_methods_supported", kStrArr, false},
	{"resource_signing_alg_values_supported", kStrArr, false},
	{"resource_name", kStr, false},
	{"resource_documentation", kStr, false},
	{"resource_policy_uri", kURL, false},
	{"resource_tos_uri", kURL, false},
	{"tls_client_certificate_bound_access_tokens", kBool, false},
	{"authorization_details_types_supported", kStrArr, false},
	{"dpop_signing_alg_values_supported", kStrArr, false},
	{"dpop_bound_access_tokens_required", kBool, false},
}

var oauthMetaFields = []field{
	{"issuer", kStr, true},
	{"authorization_endpoint", kURL, true},
	{"token_endpoint", kURL, true},
	{"registration_endpoint", kURL, false},
	{"scopes_supported", kStrArr, false},
	{"response_types_supported", kStrArr, true},
	{"response_modes_supported", kStrArr, false},
	{"grant_types_supported", kStrArr, false},
	{"token_endpoint_auth_methods_supported", kStrArr, false},
	{"token_endpoint_auth_signing_alg_values_supported", kStrArr, false},
	{"service_documentation", kURL, false},
	{"revocation_endpoint", kURL, false},
	{"revocation_endpoint_auth_methods_supported", kStrArr, false},
	{"revocation_endpoint_auth_signing_alg_values_supported", kStrArr, false},
	{"introspection_endpoint", kStr, false},
	{"introspection_endpoint_auth_methods_supported", kStrArr, false},
	{"introspection_endpoint_auth_signing_alg_values_supported", kStrArr, false},
	{"code_challenge_methods_supported", kStrArr, false},
	{"client_id_metadata_document_supported", kBool, false},
}

var oidcMetaFields = []field{
	{"issuer", kStr, true},
	{"authorization_endpoint", kURL, true},
	{"token_endpoint", kURL, true},
	{"userinfo_endpoint", kURL, false},
	{"jwks_uri", kURL, true},
	{"registration_endpoint", kURL, false},
	{"scopes_supported", kStrArr, false},
	{"response_types_supported", kStrArr, true},
	{"response_modes_supported", kStrArr, false},
	{"grant_types_supported", kStrArr, false},
	{"acr_values_supported", kStrArr, false},
	{"subject_types_supported", kStrArr, true},
	{"id_token_signing_alg_values_supported", kStrArr, true},
	{"id_token_encryption_alg_values_supported", kStrArr, false},
	{"id_token_encryption_enc_values_supported", kStrArr, false},
	{"userinfo_signing_alg_values_supported", kStrArr, false},
	{"userinfo_encryption_alg_values_supported", kStrArr, false},
	{"userinfo_encryption_enc_values_supported", kStrArr, false},
	{"request_object_signing_alg_values_supported", kStrArr, false},
	{"request_object_encryption_alg_values_supported", kStrArr, false},
	{"request_object_encryption_enc_values_supported", kStrArr, false},
	{"token_endpoint_auth_methods_supported", kStrArr, false},
	{"token_endpoint_auth_signing_alg_values_supported", kStrArr, false},
	{"display_values_supported", kStrArr, false},
	{"claim_types_supported", kStrArr, false},
	{"claims_supported", kStrArr, false},
	{"service_documentation", kStr, false},
	{"claims_locales_supported", kStrArr, false},
	{"ui_locales_supported", kStrArr, false},
	{"claims_parameter_supported", kBool, false},
	{"request_parameter_supported", kBool, false},
	{"request_uri_parameter_supported", kBool, false},
	{"require_request_uri_registration", kBool, false},
	{"op_policy_uri", kURL, false},
	{"op_tos_uri", kURL, false},
	{"client_id_metadata_document_supported", kBool, false},
	{"code_challenge_methods_supported", kStrArr, false},
}

var clientInfoFields = []field{
	{"redirect_uris", kURLArr, true},
	{"token_endpoint_auth_method", kStr, false},
	{"grant_types", kStrArr, false},
	{"response_types", kStrArr, false},
	{"client_name", kStr, false},
	{"client_uri", kURL, false},
	{"logo_uri", kOptURL, false},
	{"scope", kStr, false},
	{"contacts", kStrArr, false},
	{"tos_uri", kOptURL, false},
	{"policy_uri", kStr, false},
	{"jwks_uri", kURL, false},
	{"jwks", kAny, false},
	{"software_id", kStr, false},
	{"software_version", kStr, false},
	{"software_statement", kStr, false},
	{"client_id", kStr, true},
	{"client_secret", kStr, false},
	{"client_id_issued_at", kNum, false},
	{"client_secret_expires_at", kNum, false},
}

var errorFields = []field{
	{"error", kStr, true},
	{"error_description", kStr, false},
	{"error_uri", kStr, false},
}

// metadata is the authorization server metadata the flow reads.
type metadata struct {
	authorizationEndpoint string
	tokenEndpoint         string
	registrationEndpoint  string
	responseTypes         []string
	challengeMethods      []string // nil: absent
	authMethods           []string
}

func strs(v any) []string {
	a, _ := v.([]any)
	out := make([]string, 0, len(a))
	for _, e := range a {
		out = append(out, e.(string))
	}
	return out
}

func toMetadata(o *jsonx.Object) *metadata {
	m := &metadata{
		authorizationEndpoint: o.Val("authorization_endpoint").(string),
		tokenEndpoint:         o.Val("token_endpoint").(string),
		responseTypes:         strs(o.Val("response_types_supported")),
		authMethods:           strs(o.Val("token_endpoint_auth_methods_supported")),
	}
	m.registrationEndpoint, _ = o.Val("registration_endpoint").(string)
	if o.Has("code_challenge_methods_supported") {
		m.challengeMethods = strs(o.Val("code_challenge_methods_supported"))
	}
	return m
}

func contains(a []string, s string) bool {
	for _, x := range a {
		if x == s {
			return true
		}
	}
	return false
}

// tokens is OAuthTokensSchema's output.
type tokens struct {
	accessToken  string
	tokenType    string
	expiresIn    float64 // NaN-free; 0 when absent
	hasExpires   bool
	scope        string
	refreshToken string
	hasRefresh   bool
}

// parseTokens is OAuthTokensSchema.parse: expires_in is z.coerce.number().
func parseTokens(v any) (*tokens, error) {
	o, ok := jsonx.AsObject(v)
	if !ok {
		return nil, errors.New("Invalid input: expected object")
	}
	t := &tokens{}
	if t.accessToken, ok = o.Val("access_token").(string); !ok {
		return nil, errors.New("access_token: Invalid input")
	}
	if t.tokenType, ok = o.Val("token_type").(string); !ok {
		return nil, errors.New("token_type: Invalid input")
	}
	for _, k := range []string{"id_token", "scope", "refresh_token"} {
		if x, has := o.Get(k); has {
			if _, s := x.(string); !s {
				return nil, errors.New(k + ": Invalid input")
			}
		}
	}
	t.scope, _ = o.Val("scope").(string)
	t.refreshToken, t.hasRefresh = o.Val("refresh_token").(string)
	if x, has := o.Get("expires_in"); has {
		var n float64
		switch x := x.(type) {
		case float64:
			n = x
		case string, bool, nil:
			n = jsonx.ToNumber(x)
		default:
			return nil, errors.New("expires_in: Invalid input")
		}
		if n != n || math.IsInf(n, 0) {
			return nil, errors.New("expires_in: Invalid input: expected number")
		}
		t.expiresIn, t.hasExpires = n, true
	}
	return t, nil
}
