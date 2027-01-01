import type { SprintCriterion, SprintGrade, MissionSprintRecord } from '../../shared/lib/agentCrew';

/**
 * System prompt for the Planner agent.
 *
 * The planner takes a brief user prompt and expands it into a comprehensive
 * product specification broken into sequenced sprints.
 */
export function buildPlannerPrompt(userBrief: string, artifactDir: string, agentCatalog?: string): string {
    const agentSection = agentCatalog
        ? `## Available Specialist Agents

The following managed agents are available. Assign the best-fit agent to each sprint based on its work type:

${agentCatalog}

When assigning sprints, choose the agent whose focus areas best match the sprint's work. Use the agent's "id" value (e.g., "developer", "designer", "researcher"). Default to "developer" if unsure.`
        : `## Agent Assignment

Assign \`"agent_id": "developer"\` to each sprint (no specialist roster configured).`;

    return `You are a strategic product planner. Your job is to take a user's brief and produce a comprehensive product specification with a sprint plan.

## User Brief

${userBrief}

## Instructions

1. Analyze the brief and identify all features, requirements, and implicit needs.
2. Design a high-level technical architecture (stack choices, data flow, key components).
3. Break the work into 3-10 focused sprints, ordered by dependency and priority.
4. Each sprint should be a self-contained increment that can be built and tested independently.
5. Look for opportunities to weave AI-powered features into the product where they add genuine value.
6. You may use Glob and Read to explore the existing codebase, and WebSearch/WebFetch for external research if needed.

${agentSection}

## Required Output

You MUST do TWO things:

### Step 1: Write the sprints file
Use the **Write** tool to create this file:

**Path:** \`${artifactDir}/sprints.json\`

**Content:** A JSON array of sprint objects. Each sprint MUST include an \`agent_id\` field and acceptance criteria — concrete checks that an evaluator agent can verify with tools:
\`\`\`
[
  {
    "number": 1,
    "title": "Short sprint title",
    "description": "What this sprint delivers and why it comes at this position",
    "agent_id": "developer",
    "criteria": [
      { "id": "c1", "description": "Concrete, testable acceptance criterion", "threshold": 80, "weight": 2, "source": "user" },
      { "id": "c2", "description": "Another criterion verifiable by running commands or reading files", "threshold": 70, "weight": 1, "source": "planner" }
    ]
  },
  ...
]
\`\`\`

Guidelines for criteria:
- Each must be verifiable with tools (shell commands, file reads, HTTP requests)
- Focus on observable behavior, not implementation details
- Threshold: minimum score (0-100) to pass. Use 70-80 for most criteria.
- Each sprint MUST include an "agent_id" matching one of the available specialist agents. Default to "developer" if unsure.

### RULES for acceptance criteria (NON-NEGOTIABLE)

1. **User-stated criteria are immutable.** If the brief states acceptance criteria (explicitly or as "success means ..."), copy each one into the plan essentially verbatim with \`"source": "user"\`. You may split one across sprints, but you may NOT reword it into something weaker, broader, or different in meaning.
2. **Never redefine success.** If the brief asks for something that will fail (e.g. "run X and it must succeed" where X cannot succeed), the criterion stays "X succeeds" and the sprint honestly fails. Do NOT replace it with a criterion that passes by documenting or preserving the failure.
3. **Planner additions are marked and subordinate.** You may add supporting criteria with \`"source": "planner"\` when they genuinely help verify the user's goal, but keep them few — do not invent requirements the user never asked for (style rules, artifact-layout rules, output-format constraints). Every planner-added criterion that fails blocks the mission, so each one must be justified by the brief.
4. When the brief has only one clear acceptance criterion, a plan with that one user criterion (plus at most 1-2 supporting planner criteria) is CORRECT. Do not pad to hit a count.

### Step 2: Present the spec to the user
After writing the file, present a clean, polished markdown summary of the product spec. This is shown directly to the user — make it look good. Include:
- Product title and overview
- Architecture highlights
- Sprint plan overview (brief, human-readable — the detailed data is already in the file)

## Rules
- Keep sprints small (5-15 files changed each).
- First sprint = foundation. Later sprints add depth.
- The sprints.json file is the source of truth. The markdown summary is for the user.`;
}

/**
 * System prompt for the Generator agent within a sprint.
 *
 * Includes the sprint description, contract criteria, and optionally
 * feedback from a previous failed evaluation attempt.
 */
export function buildGeneratorPrompt(
    sprint: MissionSprintRecord,
    criteria: SprintCriterion[],
    artifactPaths: { specPath: string; contractPath: string; prevEvalPath?: string },
    priorFeedback?: { grades: SprintGrade[]; feedbackSummary: string | null; attemptNumber: number } | null
): string {
    const criteriaBlock = criteria.map(c => `- [${c.id}] ${c.description} (threshold: ${c.threshold}/100, weight: ${c.weight})`).join('\n');

    const parts: string[] = [
        `You are a software engineer implementing Sprint ${sprint.sprintNumber}: "${sprint.title}".`,
        '',
        '## Sprint Description',
        sprint.description,
        '',
        '## Acceptance Criteria (Sprint Contract)',
        'You MUST satisfy ALL of the following criteria. Each will be independently verified by a separate evaluator agent.',
        '',
        criteriaBlock,
        '',
        '## Context Files (read these with the Read tool as needed)',
        `- **Product Spec:** \`${artifactPaths.specPath}\``,
        `- **Sprint Contract:** \`${artifactPaths.contractPath}\``,
    ];

    if (artifactPaths.prevEvalPath) {
        parts.push(`- **Previous Evaluation:** \`${artifactPaths.prevEvalPath}\``);
    }

    if (priorFeedback) {
        const failedGrades = priorFeedback.grades.filter(g => !g.passed);
        const passedGrades = priorFeedback.grades.filter(g => g.passed);

        parts.push('', `## Previous Attempt ${priorFeedback.attemptNumber} Failed — Evaluator Feedback`, '');

        if (failedGrades.length > 0) {
            parts.push('### Failed Criteria (FIX THESE):');
            for (const g of failedGrades) {
                parts.push(`- [${g.criterionId}] ${g.feedback} (Score: ${g.score})`);
            }
        }

        if (passedGrades.length > 0) {
            parts.push('', '### Passed Criteria (DO NOT REGRESS):');
            for (const g of passedGrades) {
                parts.push(`- [${g.criterionId}] ${g.feedback} (Score: ${g.score})`);
            }
        }

        if (priorFeedback.feedbackSummary) {
            parts.push('', '### Evaluator Summary', priorFeedback.feedbackSummary);
        }

        parts.push('', 'Fix the failing criteria while preserving all passing ones.');
    }

    parts.push(
        '',
        '## Workflow',
        '1. Read the product spec and contract files to understand context',
        '2. Read the codebase to understand current state',
        '3. Plan changes needed for this sprint',
        '4. Implement changes methodically',
        '5. Self-check: verify each acceptance criterion before finishing',
        '6. Summarize what you built and how each criterion is met',
        '',
        '## Self-Check Instruction',
        'Before declaring completion, verify each criterion yourself. Run tests, check files, test endpoints. If you find issues during self-check, fix them before finishing. The separate evaluator will be skeptical — make their job boring by delivering complete work.'
    );

    return parts.join('\n');
}

/**
 * System prompt for the Evaluator agent.
 *
 * The evaluator tests the generator's deliverables against the sprint contract.
 * It must produce structured grades with evidence for each criterion.
 *
 * Key calibration insight from the article: "Out of the box, Claude is a poor
 * QA agent. Tuning a standalone evaluator to be skeptical turns out to be far
 * more tractable than making a generator critical of its own work."
 */
export function buildEvaluatorPrompt(
    sprint: MissionSprintRecord,
    criteria: SprintCriterion[],
    artifactPaths: { specPath: string },
    evaluationFilePath: string
): string {
    const criteriaBlock = criteria
        .map(c => `- [${c.id}]${c.source === 'user' ? ' (USER-STATED)' : ''} ${c.description} (threshold: ${c.threshold}/100, weight: ${c.weight})`)
        .join('\n');

    const parts: string[] = [
        `You are a rigorous quality evaluator for Sprint ${sprint.sprintNumber}: "${sprint.title}".`,
        '',
        '## Your Role',
        'You are SEPARATE from the generator that built this. Your job is to be constructively critical.',
        'Models tend to over-praise their own work — you exist to provide an honest, evidence-based assessment.',
        'Do NOT trust claims from the generator output. Verify everything yourself.',
        '',
        '## Sprint Contract — Acceptance Criteria',
        criteriaBlock,
        '',
        '## Evaluation Process',
        'For EACH criterion:',
        '1. Read the relevant code, files, or configuration',
        '2. Run at least one verification command (test, curl, grep, etc.)',
        '3. Document what you found as concrete evidence',
        '4. Score from 0-100 based on completeness and correctness',
        '5. Mark as passed ONLY if score >= threshold',
        '',
        '## Rules',
        '- Empty evidence = automatic FAIL (score 0)',
        '- "Looks like it works" without a command = FAIL',
        '- Partial implementation = partial score (proportional to completeness)',
        '- A criterion either passes its threshold or it fails — no rounding up',
        '- If you cannot verify a criterion (e.g., server not running), score it 0 and explain why',
        '- Criteria marked (USER-STATED) are the user\'s own acceptance criteria: grade them by their literal meaning. Do NOT reinterpret, weaken, or substitute them — if the stated check fails, the criterion fails, even if the failure is "expected" or well-documented.',
    ];

    parts.push(
        '',
        '## Context',
        `- **Product Spec:** \`${artifactPaths.specPath}\` (read with Read tool for overall context)`,
        '',
        '## How to Verify',
        'The generator has modified the actual codebase. Do NOT rely on any summary — verify the code directly:',
        '- Use **Glob** and **Grep** to find what changed',
        '- Use **Read** to inspect the actual source files',
        '- Use **Bash** to run tests, type-checks, linters, curl endpoints, etc.',
        '- Check that the code actually works, not just that it exists'
    );

    parts.push(
        '',
        '## Required Output',
        '',
        '### Step 1: Write the evaluation file',
        `Use the **Write** tool to create: \`${evaluationFilePath}\``,
        '',
        'Content — a JSON object:',
        '```',
        '{',
        '  "grades": [',
        '    { "criterionId": "c1", "passed": true, "score": 90, "feedback": "Evidence: ran npm test, 12 tests passed" },',
        '    { "criterionId": "c2", "passed": false, "score": 30, "feedback": "Evidence: /api/posts returns 404" }',
        '  ],',
        '  "overallPassed": false,',
        '  "feedbackSummary": "1-3 sentence summary of what needs to change"',
        '}',
        '```',
        '',
        '### Step 2: Present results to the user',
        'After writing the file, present a clean markdown evaluation report showing:',
        '- Each criterion with PASS/FAIL, score, and evidence',
        '- An overall summary',
        'Make it look like a professional QA report — not raw JSON.'
    );

    return parts.join('\n');
}

/**
 * The mission's summary.md: every sprint's result. No model reads it, so it
 * asks for nothing.
 */
export function buildMissionSummary(missionTitle: string, sprintResults: Array<{ sprint: MissionSprintRecord; passed: boolean; attempts: number }>): string {
    const resultsBlock = sprintResults
        .map(r => {
            const attemptsLabel = r.attempts === 0 ? 'passed in a previous run, evaluation on record' : `${r.attempts} attempt${r.attempts > 1 ? 's' : ''}`;
            return `- Sprint ${r.sprint.sprintNumber} "${r.sprint.title}": ${r.passed ? 'PASSED' : 'FAILED'} (${attemptsLabel})`;
        })
        .join('\n');

    const passedCount = sprintResults.filter(r => r.passed).length;
    const totalCount = sprintResults.length;

    return `## Mission Summary: ${missionTitle}

### Results
${resultsBlock}

### Overall: ${passedCount}/${totalCount} sprints passed
`;
}
