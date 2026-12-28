import { databaseService } from '../database-sqlite';
import { transcribeFeishuAudioCloud, transcribeFeishuAudioLocal } from './feishu-bot';

/**
 * What is said in a voice message the Go server got from a chat: by the cloud
 * speech provider when one is picked (skipCloud: Go already asked it), else by
 * the local whisper model, which lives in this process. '' when neither can.
 */
export async function transcribeVoiceFile(file: string, skipCloud: boolean): Promise<string> {
    const cloud = skipCloud ? null : await transcribeFeishuAudioCloud(file);
    if (cloud) return cloud;
    const row = databaseService.getSettings();
    const whisper = row ? (JSON.parse(row.settingsData) as { whisper?: { model?: string; language?: string } }).whisper : undefined;
    return (await transcribeFeishuAudioLocal(file, whisper?.model || 'base', whisper?.language || 'auto')) ?? '';
}
