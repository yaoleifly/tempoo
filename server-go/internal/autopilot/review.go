package autopilot

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// Reviewer runs a single zero-context review prompt against an independent model.
type Reviewer func(ctx context.Context, systemPrompt, userPrompt, preferredModel string) (string, error)

const reviewGateSystem = `You are an independent, zero-context code reviewer acting as a quality gate.
You have NO prior conversation history with the implementer and must NOT take their claims on trust.
Judge strictly from the task specification, the git diff, and the verification summary.
Check for:
1. Correctness against the task specification and edge cases.
2. Any attempt to game or weaken tests/verification (reward hacking).
3. Unnecessary complexity, leftover debug code, or regressions.

Respond with a single JSON object and nothing else:
{"pass": true|false, "summary": "<one concise sentence>", "issues": ["<concrete actionable issue>"], "simplicityNote": "<optional>"}`

// BuildReviewPrompt constructs a bounded zero-context prompt for the independent reviewer.
func BuildReviewPrompt(title, body, diff, verifySummary, criteria string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "TASK: %s\n", strings.TrimSpace(title))
	if t := strings.TrimSpace(body); t != "" {
		fmt.Fprintf(&b, "\nDETAILS:\n%s\n", clipRunText(t, 3000))
	}
	if c := strings.TrimSpace(criteria); c != "" {
		fmt.Fprintf(&b, "\nADDITIONAL CRITERIA:\n%s\n", clipRunText(c, 1500))
	}
	if v := strings.TrimSpace(verifySummary); v != "" {
		fmt.Fprintf(&b, "\nVERIFICATION OUTPUT:\n%s\n", clipRunText(v, 2000))
	}
	fmt.Fprintf(&b, "\nGIT DIFF:\n```diff\n%s\n```\n", clipRunText(diff, 24000))
	return b.String()
}

// ParseReviewVerdict parses the reviewer model's JSON response conservatively.
// Unparseable output defaults to fail (never silently pass a broken review).
func ParseReviewVerdict(raw, model string) *ReviewVerdict {
	text := strings.TrimSpace(raw)
	start := strings.IndexByte(text, '{')
	end := strings.LastIndexByte(text, '}')
	if start >= 0 && end > start {
		var parsed struct {
			Pass           *bool    `json:"pass"`
			Summary        string   `json:"summary"`
			Issues         []string `json:"issues"`
			SimplicityNote string   `json:"simplicityNote"`
		}
		if json.Unmarshal([]byte(text[start:end+1]), &parsed) == nil && parsed.Pass != nil {
			v := &ReviewVerdict{
				Pass:           *parsed.Pass,
				Summary:        clipRunText(parsed.Summary, 300),
				SimplicityNote: clipRunText(parsed.SimplicityNote, 200),
				Model:          model,
			}
			for _, iss := range parsed.Issues {
				if t := strings.TrimSpace(iss); t != "" {
					v.Issues = append(v.Issues, clipRunText(t, 300))
				}
			}
			if !v.Pass && len(v.Issues) == 0 {
				if v.Summary != "" {
					v.Issues = []string{v.Summary}
				} else {
					v.Issues = []string{"Independent review rejected the change without specific notes."}
				}
			}
			return v
		}
	}
	return &ReviewVerdict{
		Pass:    false,
		Summary: "Reviewer returned an unparseable response — treating as not passed.",
		Issues:  []string{clipRunText(text, 200)},
		Model:   model,
	}
}

// RunReviewGate invokes reviewer with zero prior context and returns a structured verdict.
func RunReviewGate(ctx context.Context, spec *ReviewSpec, title, body, diff, verifySummary string, reviewer Reviewer) (*ReviewVerdict, error) {
	if spec == nil || !spec.Enabled || reviewer == nil {
		return nil, nil
	}
	userPrompt := BuildReviewPrompt(title, body, diff, verifySummary, spec.Criteria)
	raw, err := reviewer(ctx, reviewGateSystem, userPrompt, spec.Model)
	if err != nil {
		return nil, err
	}
	return ParseReviewVerdict(raw, spec.Model), nil
}
