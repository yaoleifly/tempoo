import { isCodexAcpCommand } from './codex-model-catalog';
import { databaseService, type Provider } from './database-sqlite';
import { parseStoredSettings } from './services/storedSettings';

/**
 * The scenes whose Codex sessions are not saved under ~/.codex/sessions: the
 * user's chats (chat.codexEphemeralChats) and the runs Alma starts on a
 * schedule (chat.codexEphemeralScheduled). Unset is off: saved, as ever.
 * Mirrors server-go acpsession.EphemeralFromSettings.
 */
export function codexEphemeralFromSettings(settings: unknown): { chats: boolean; scheduled: boolean } {
    const chat = (settings as { chat?: Record<string, unknown> } | null | undefined)?.chat;
    return { chats: chat?.codexEphemeralChats === true, scheduled: chat?.codexEphemeralScheduled === true };
}

/** Check if a thread is a cron job thread (by metadata flag or legacy title prefix) */
export function isCronThread(t: { title: string; metadata: unknown }): boolean {
    return !!(t.metadata as { isCron?: unknown } | null | undefined)?.isCron || t.title.startsWith('⏰ Cron:');
}

/**
 * Whether the thread's Codex sessions are not saved under ~/.codex/sessions:
 * the switch of its scene, the runs Alma starts on a schedule or chats. By
 * the thread, not the turn: a reply typed into a scheduled run's chat stays
 * in the session that has its context, and a subagent's goes by the thread
 * that asked for it. undefined for another agent. Mirrors server-go
 * codexEphemeral.
 */
export function codexEphemeral(provider: Pick<Provider, 'acpCommand' | 'acpArgs'>, threadId?: string): boolean | undefined {
    if (!isCodexAcpCommand(provider.acpCommand, provider.acpArgs)) return undefined;
    const settings = parseStoredSettings(databaseService.getSettings());
    const { chats, scheduled } = codexEphemeralFromSettings(settings);
    if (chats === scheduled || !threadId) return chats || undefined;
    const thread = databaseService.getThreadById(threadId);
    const heartbeat = (settings as { heartbeat?: { threadId?: string } }).heartbeat;
    const onSchedule = heartbeat?.threadId === threadId || (!!thread && isCronThread(thread));
    return (onSchedule ? scheduled : chats) || undefined;
}
