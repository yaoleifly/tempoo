import { generateText } from 'ai';
import * as fs from 'fs';
import * as path from 'path';
import { getEffectiveToolModel } from './tool-model';
import { parseModelString } from './model-utils';
import { getAIModelByProviderId } from './ai-model';
import { skillsManager } from './skills/skillsManager';
import { sanitizeSkillMd } from './skills/frontmatter-repair';

// ─── Types ───────────────────────────────────────────────────────────────────

export interface SkillExtractionAnalysis {
    worthy: boolean;
    skillName: string; // kebab-case
    skillDescription: string;
    reasoning: string;
    existingSkillToUpdate?: string; // existing skill name if this should be an update
}

export interface ExtractedSkill {
    id: string;
    name: string;
    description: string;
    path: string;
    action: 'created' | 'updated';
}

// An extracted skill not saved yet (skillExtraction.autoSave off): the
// message's card creates it or dismisses it.
export interface SuggestedSkill {
    suggested: true;
    name: string;
    description: string;
    content: string;
    existingPath: string;
    action: 'created' | 'updated';
}

export interface SkillExtractionProgress {
    stage: 'analyzing' | 'extracting' | 'saving' | 'done' | 'skipped' | 'suggested' | 'no_tool_model';
    message: string;
    extractedSkill?: ExtractedSkill | SuggestedSkill;
}

export interface SkillExtractionResult {
    analyzed: boolean;
    extracted: boolean;
    skill?: ExtractedSkill;
    reasoning?: string;
}

// ─── Prompts ─────────────────────────────────────────────────────────────────

const SKILL_ANALYSIS_PROMPT = `You are a skill extraction analyst. Your task is to analyze a completed AI conversation and determine if it contains a reusable workflow pattern worth extracting as a reusable "Skill".

## What is a Skill?

A Skill is a reusable instruction set that teaches an AI assistant how to perform a specific type of task. Skills are stored as markdown files and automatically loaded when relevant.

## When to Extract a Skill

**EXTRACT when the conversation demonstrates:**
- A multi-step workflow that could be reused (e.g., "deploy to staging", "set up a new React component with tests")
- Domain-specific procedures with non-obvious steps
- A tool usage pattern combining multiple tools in a specific way
- A process the user is likely to repeat in future conversations
- Specialized knowledge about a codebase, API, or system

**DO NOT extract when:**
- The conversation is a simple Q&A or chat
- The task is highly specific to a one-time situation (e.g., "fix this exact bug")
- The workflow is trivial (1-2 simple steps)
- An existing skill already covers this workflow adequately
- The conversation is mostly debugging/troubleshooting a specific issue
- The task is purely informational (explaining concepts, reading code)

## Guidelines

- Be VERY selective - most conversations should NOT produce a skill
- Only extract genuinely reusable patterns
- Prefer concise, focused skills over broad, vague ones
- The skill name should be kebab-case (e.g., "deploy-staging", "setup-react-component")
- The description should be a single sentence explaining when to use the skill

## Existing Skills

The following skills already exist. If the conversation's workflow overlaps with an existing skill, either skip extraction or suggest updating the existing one:

{existingSkills}

## Response Format

Respond with a JSON object:
{
  "worthy": true/false,
  "skillName": "kebab-case-name",
  "skillDescription": "One sentence describing when to use this skill",
  "reasoning": "Brief explanation of your decision",
  "existingSkillToUpdate": "existing-skill-name or null"
}

If not worthy, still provide skillName/skillDescription as empty strings.`;

const SKILL_GENERATION_PROMPT = `You are a skill author. Your task is to generate a complete, high-quality SKILL.md file based on the conversation below.

## SKILL.md Format

A skill file has YAML frontmatter followed by markdown instructions:

\`\`\`markdown
---
name: {skillName}
description: {skillDescription}
allowed-tools:
  - Bash
  - Read
  - Write
---

# Skill Title

Clear, actionable instructions for the AI assistant...
\`\`\`

## Guidelines for Writing Skills

1. **Be specific and actionable** - Write clear step-by-step instructions
2. **Include tool usage patterns** - Specify which tools to use and how
3. **Add examples** - Include command examples, code snippets, or templates where helpful
4. **Handle edge cases** - Mention common pitfalls and how to handle them
5. **Keep it focused** - One skill = one workflow. Don't try to cover everything
6. **Use imperative mood** - "Run the tests", "Check the output", not "You should run the tests"
7. **allowed-tools** - Only list tools that the skill genuinely needs (Bash, Read, Write, Edit, Glob, Grep, etc.)

## What to Extract From the Conversation

- The core workflow steps that were performed
- Key commands, code patterns, or configurations used
- Decision points and how to handle them
- Error handling patterns observed
- Any domain-specific knowledge demonstrated

## What NOT to Include

- Conversation-specific details (file paths, variable names specific to this task)
- Debugging detours or mistakes made during the conversation
- User-specific preferences (unless they're part of the workflow)
- Redundant explanations

Generate ONLY the complete SKILL.md content (including the --- frontmatter delimiters). No other text.`;

// ─── Core Functions ──────────────────────────────────────────────────────────

/**
 * Analyze a conversation to determine if it contains a skill worth extracting.
 * Uses the tool model for fast, cost-effective analysis.
 */
export async function analyzeConversationForSkill(
    conversationSummary: string,
    toolCallsCount: number,
    onProgress?: (progress: SkillExtractionProgress) => void
): Promise<SkillExtractionAnalysis | null> {
    // Get tool model
    const toolModelResult = await getEffectiveToolModel();
    if (!toolModelResult.model) {
        console.log('[SkillExtraction] No tool model available');
        return null;
    }

    const parsed = parseModelString(toolModelResult.model);
    if (!parsed) {
        console.log('[SkillExtraction] Invalid tool model format');
        return null;
    }

    const aiModel = await getAIModelByProviderId(parsed.providerId, parsed.modelId);
    if (!aiModel) {
        console.log('[SkillExtraction] Tool model provider not available');
        return null;
    }

    onProgress?.({
        stage: 'analyzing',
        message: 'Analyzing conversation for reusable patterns...',
    });

    // Get existing skills for dedup context
    const existingSkills = skillsManager.getAllSkills();
    const existingSkillsList = existingSkills.length > 0 ? existingSkills.map(s => `- ${s.name}: ${s.description}`).join('\n') : '(none)';

    const systemPrompt = SKILL_ANALYSIS_PROMPT.replace('{existingSkills}', existingSkillsList);

    const userPrompt = `The following conversation involved ${toolCallsCount} tool calls. Analyze whether it contains a reusable workflow worth extracting as a skill.

## Conversation:

${conversationSummary}

Respond with JSON only.`;

    try {
        const result = await generateText({
            model: aiModel,
            instructions: systemPrompt,
            prompt: userPrompt,
        });

        const jsonMatch = result.text.match(/\{[\s\S]*\}/);
        if (!jsonMatch) {
            console.log('[SkillExtraction] Failed to parse analysis response');
            return null;
        }

        const analysis = JSON.parse(jsonMatch[0]) as SkillExtractionAnalysis;
        console.log(`[SkillExtraction] Analysis: worthy=${analysis.worthy}, name="${analysis.skillName}", reason="${analysis.reasoning}"`);
        return analysis;
    } catch (error) {
        console.error('[SkillExtraction] Analysis failed:', error);
        return null;
    }
}

/**
 * Generate the full SKILL.md content for an extracted skill.
 * Uses the tool model to generate the skill content.
 */
export async function generateSkillContent(
    conversationSummary: string,
    analysis: SkillExtractionAnalysis,
    existingSkillContent?: string,
    onProgress?: (progress: SkillExtractionProgress) => void
): Promise<string | null> {
    const toolModelResult = await getEffectiveToolModel();
    if (!toolModelResult.model) return null;

    const parsed = parseModelString(toolModelResult.model);
    if (!parsed) return null;

    const aiModel = await getAIModelByProviderId(parsed.providerId, parsed.modelId);
    if (!aiModel) return null;

    onProgress?.({
        stage: 'extracting',
        message: `Crafting skill: ${analysis.skillName}...`,
    });

    let userPrompt: string;
    if (existingSkillContent && analysis.existingSkillToUpdate) {
        userPrompt = `Based on this conversation, UPDATE the existing skill "${analysis.existingSkillToUpdate}".

## Existing Skill Content:
${existingSkillContent}

## New Conversation (contains improvements/additions):
${conversationSummary}

## Skill Details:
- Name: ${analysis.skillName}
- Description: ${analysis.skillDescription}

Generate the complete updated SKILL.md content. Merge the new knowledge with the existing skill, keeping what's still valid and adding what's new.`;
    } else {
        userPrompt = `Based on this conversation, create a new skill.

## Conversation:
${conversationSummary}

## Skill Details:
- Name: ${analysis.skillName}
- Description: ${analysis.skillDescription}

Generate the complete SKILL.md content.`;
    }

    try {
        const result = await generateText({
            model: aiModel,
            instructions: SKILL_GENERATION_PROMPT,
            prompt: userPrompt,
        });

        let content = result.text.trim();
        // Strip markdown code fences if present
        if (content.startsWith('```')) {
            content = content.replace(/^```(?:markdown|md)?\n?/, '').replace(/\n?```$/, '');
        }

        // Validate that the content has proper frontmatter
        if (!content.startsWith('---')) {
            console.log('[SkillExtraction] Generated content missing frontmatter');
            return null;
        }

        return content;
    } catch (error) {
        console.error('[SkillExtraction] Content generation failed:', error);
        return null;
    }
}

/**
 * Save an extracted skill to the personal skills directory.
 * Returns the skill info if successful.
 */
export async function saveExtractedSkill(
    skillName: string,
    skillContent: string,
    existingSkillPath?: string,
    onProgress?: (progress: SkillExtractionProgress) => void,
    // The chat's workspace: a skill saved into its .alma/skills is only in
    // a refresh that scans it (Discord: cgyy).
    workspacePath?: string
): Promise<ExtractedSkill | null> {
    onProgress?.({
        stage: 'saving',
        message: `Saving skill: ${skillName}...`,
    });

    try {
        let skillDir: string;
        let action: 'created' | 'updated';
        let copied = false; // skillDir is a copy of a built-in skill made here

        if (existingSkillPath && fs.existsSync(existingSkillPath)) {
            // Update existing skill
            ({ dir: skillDir, made: copied } = await skillsManager.writableSkillDir(existingSkillPath));
            action = 'updated';
        } else {
            // Create new skill directory
            skillsManager.ensurePersonalSkillsDir();
            skillDir = path.join(skillsManager.getPersonalSkillsPath(), skillName);
            if (fs.existsSync(skillDir)) {
                // Directory already exists, treat as update
                action = 'updated';
            } else {
                fs.mkdirSync(skillDir, { recursive: true });
                action = 'created';
            }
        }

        const skillFilePath = path.join(skillDir, 'SKILL.md');
        // A description holding ": " (its "Trigger: …" list) is quoted, so
        // the file reads as YAML everywhere (alma-releases#730).
        const previous = action === 'updated' && fs.existsSync(skillFilePath) ? fs.readFileSync(skillFilePath, 'utf-8') : null;
        fs.writeFileSync(skillFilePath, sanitizeSkillMd(skillContent), 'utf-8');
        console.log(`[SkillExtraction] ${action} skill at: ${skillFilePath}`);

        // Refresh skills manager to pick up the new/updated skill
        await skillsManager.refresh(workspacePath || undefined);

        // Find the skill by path to get its ID
        const allSkills = skillsManager.getAllSkills();
        const savedSkill = allSkills.find(s => s.path === skillDir);

        if (!savedSkill) {
            // A skill that doesn't load isn't left behind to fail every
            // reload: a new one goes, an update gets its old file back.
            console.error('[SkillExtraction] Saved skill not found after refresh');
            if (action === 'created' || copied) fs.rmSync(skillDir, { recursive: true, force: true });
            else if (previous !== null) fs.writeFileSync(skillFilePath, previous, 'utf-8');
            await skillsManager.refresh(workspacePath || undefined);
            return null;
        }

        const extracted: ExtractedSkill = {
            id: savedSkill.id,
            name: savedSkill.name,
            description: savedSkill.description,
            path: skillDir,
            action,
        };

        onProgress?.({
            stage: 'done',
            message: action === 'created' ? `New skill created: ${savedSkill.name}` : `Skill updated: ${savedSkill.name}`,
            extractedSkill: extracted,
        });

        return extracted;
    } catch (error) {
        console.error('[SkillExtraction] Failed to save skill:', error);
        return null;
    }
}

/**
 * A UI message part for one tool call. AI SDK 5 types tool parts
 * 'tool-<name>' (and 'dynamic-tool' for tools without a static schema);
 * 'tool-invocation' is the AI SDK 4 form older threads may still hold.
 * Server-go's internal/afterturn/skill.go counts the same parts.
 */
export function isToolCallPart(part: unknown): boolean {
    const type = (part as { type?: unknown } | null | undefined)?.type;
    return typeof type === 'string' && (type.startsWith('tool-') || type === 'dynamic-tool');
}

function toolCallPartName(part: any): string {
    if (part.type === 'tool-invocation') return part.toolInvocation?.toolName || part.toolName || '';
    if (part.type === 'dynamic-tool') return part.toolName || '';
    return part.type.slice('tool-'.length);
}

/**
 * Build a conversation summary from messages for analysis.
 * Uses recency weighting: recent messages get full detail, older ones are condensed.
 */
export function buildConversationSummary(
    messages: Array<{ role: string; parts?: Array<{ type: string; text?: string; toolName?: string; result?: unknown }> }>
): string {
    // Split into earlier context and recent conversation
    const RECENT_COUNT = 8;
    const splitAt = Math.max(0, messages.length - RECENT_COUNT);
    const earlier = messages.slice(0, splitAt);
    const recent = messages.slice(splitAt);

    const sections: string[] = [];

    // Earlier context — condensed: short text excerpts + tool names only
    if (earlier.length > 0) {
        const earlyLines: string[] = [];
        for (const msg of earlier) {
            if (!msg.parts) continue;
            for (const part of msg.parts) {
                if (part.type === 'text' && part.text) {
                    const role = msg.role === 'user' ? 'User' : 'Assistant';
                    const text = part.text.length > 300 ? part.text.substring(0, 300) + '...' : part.text;
                    earlyLines.push(`${role}: ${text}`);
                } else if (isToolCallPart(part) && toolCallPartName(part)) {
                    earlyLines.push(`[Tool: ${toolCallPartName(part)}]`);
                }
            }
        }
        if (earlyLines.length > 0) {
            const earlyText = earlyLines.join('\n');
            const capped = earlyText.length > 3000 ? earlyText.substring(0, 3000) + '\n...' : earlyText;
            sections.push(`## Earlier Context (${earlier.length} messages, condensed)\n\n${capped}`);
        }
    }

    // Recent conversation — full detail
    if (recent.length > 0) {
        const recentLines: string[] = [];
        for (const msg of recent) {
            if (!msg.parts) continue;
            for (const part of msg.parts) {
                if (part.type === 'text' && part.text) {
                    const role = msg.role === 'user' ? 'User' : 'Assistant';
                    const text = part.text.length > 3000 ? part.text.substring(0, 3000) + '...' : part.text;
                    recentLines.push(`**${role}:** ${text}`);
                } else if (isToolCallPart(part) && toolCallPartName(part)) {
                    recentLines.push(`**Tool:** ${toolCallPartName(part)}`);
                }
            }
        }
        sections.push(`## Recent Conversation (${recent.length} messages)\n\n${recentLines.join('\n\n')}`);
    }

    const summary = sections.join('\n\n---\n\n');
    if (summary.length > 18000) {
        return summary.substring(0, 18000) + '\n\n...(truncated)';
    }
    return summary;
}
