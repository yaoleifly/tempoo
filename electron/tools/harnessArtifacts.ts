import * as path from 'path';
import * as fs from 'fs';
import * as os from 'os';
import type { SprintCriterion, SprintGrade } from '../../shared/lib/agentCrew';

const MISSIONS_DIR = path.join(os.homedir(), '.config', 'alma', 'missions');

function ensureDir(dirPath: string): void {
    fs.mkdirSync(dirPath, { recursive: true });
}

export function getMissionArtifactDir(missionId: string): string {
    return path.join(MISSIONS_DIR, missionId);
}

function getSprintDir(missionId: string, sprintNumber: number): string {
    return path.join(getMissionArtifactDir(missionId), 'sprints', `sprint-${sprintNumber}`);
}

function getAttemptDir(missionId: string, sprintNumber: number, attempt: number): string {
    return path.join(getSprintDir(missionId, sprintNumber), `attempt-${attempt}`);
}

// --- Spec artifacts ---

export function writeSpecArtifact(missionId: string, content: string): string {
    const dir = getMissionArtifactDir(missionId);
    ensureDir(dir);
    const filePath = path.join(dir, 'spec.md');
    fs.writeFileSync(filePath, content, 'utf-8');
    return filePath;
}

export function readSpecArtifact(missionId: string): string | null {
    const filePath = path.join(getMissionArtifactDir(missionId), 'spec.md');
    if (!fs.existsSync(filePath)) {
        return null;
    }
    return fs.readFileSync(filePath, 'utf-8');
}

// --- Contract artifacts ---

export function writeContractArtifact(missionId: string, sprintNumber: number, version: number, criteria: SprintCriterion[]): string {
    const dir = getSprintDir(missionId, sprintNumber);
    ensureDir(dir);
    const filePath = path.join(dir, `contract-v${version}.json`);
    fs.writeFileSync(filePath, JSON.stringify({ version, criteria }, null, 2), 'utf-8');
    return filePath;
}

export function readContractArtifact(missionId: string, sprintNumber: number, version: number): { version: number; criteria: SprintCriterion[] } | null {
    const filePath = path.join(getSprintDir(missionId, sprintNumber), `contract-v${version}.json`);
    if (!fs.existsSync(filePath)) {
        return null;
    }
    try {
        return JSON.parse(fs.readFileSync(filePath, 'utf-8'));
    } catch {
        return null;
    }
}

// --- Generator output artifacts ---

export function writeGeneratorArtifact(missionId: string, sprintNumber: number, attempt: number, content: string): string {
    const dir = getAttemptDir(missionId, sprintNumber, attempt);
    ensureDir(dir);
    const filePath = path.join(dir, 'generator-output.md');
    fs.writeFileSync(filePath, content, 'utf-8');
    return filePath;
}

export function readGeneratorArtifact(missionId: string, sprintNumber: number, attempt: number): string | null {
    const filePath = path.join(getAttemptDir(missionId, sprintNumber, attempt), 'generator-output.md');
    if (!fs.existsSync(filePath)) {
        return null;
    }
    return fs.readFileSync(filePath, 'utf-8');
}

// --- Evaluation artifacts ---

export function writeEvaluationArtifact(
    missionId: string,
    sprintNumber: number,
    attempt: number,
    grades: SprintGrade[],
    overallPassed: boolean,
    feedbackSummary: string | null
): string {
    const dir = getAttemptDir(missionId, sprintNumber, attempt);
    ensureDir(dir);
    const filePath = path.join(dir, 'evaluation.json');
    fs.writeFileSync(filePath, JSON.stringify({ grades, overallPassed, feedbackSummary }, null, 2), 'utf-8');
    return filePath;
}

export function readEvaluationArtifact(
    missionId: string,
    sprintNumber: number,
    attempt: number
): { grades: SprintGrade[]; overallPassed: boolean; feedbackSummary: string | null } | null {
    const filePath = path.join(getAttemptDir(missionId, sprintNumber, attempt), 'evaluation.json');
    if (!fs.existsSync(filePath)) {
        return null;
    }
    try {
        return JSON.parse(fs.readFileSync(filePath, 'utf-8'));
    } catch {
        return null;
    }
}

// --- Summary artifact ---

export function writeSummaryArtifact(missionId: string, content: string): string {
    const dir = getMissionArtifactDir(missionId);
    ensureDir(dir);
    const filePath = path.join(dir, 'summary.md');
    fs.writeFileSync(filePath, content, 'utf-8');
    return filePath;
}
