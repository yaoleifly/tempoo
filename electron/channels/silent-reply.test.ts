import { describe, expect, it } from 'vitest';
import { isChannelSource, isEmptyStreamError, isSilentNotificationOnlyTurn, isSilentReply, joinReplyParts } from './silent-reply';

describe('isSilentReply', () => {
    it.each([
        'NO_REPLY',
        '  NO_REPLY\n',
        'no_reply',
        '`NO_REPLY`',
        '**NO_REPLY**',
        '[NO_REPLY]',
        '(NO_REPLY)',
        '（NO_REPLY）',
        '【NO_REPLY】',
        'NO_REPLY.',
        'NO_REPLY。',
        'SILENT_REPLY',
        'NO_REPLYNO_REPLYNO_REPLY',
        'NO_REPLY\n\n**NO_REPLY**',
    ])('recognizes %j as intentional silence', text => {
        expect(isSilentReply(text)).toBe(true);
    });

    it.each(['', '   ', null, undefined, 'I returned NO_REPLY', 'NO_REPLY — actually wait', 'NO_REPLY_EXTRA', 'NO_REPLYNO_REPLY_EXTRA', 'NO_REPLYHello', '好'])(
        'does not misclassify %j as intentional silence',
        text => {
            expect(isSilentReply(text)).toBe(false);
        }
    );
});

describe('joinReplyParts', () => {
    it.each([
        [['NO_REPLY', 'Here it is.'], 'Here it is.'],
        [['One.', 'NO_REPLY', 'Two.'], 'One.\nTwo.'],
        [['NO_REPLY', '**NO_REPLY**\n'], 'NO_REPLY'],
        [['Say NO_REPLY to stay silent.'], 'Say NO_REPLY to stay silent.'],
        [[], ''],
    ])('joins %j', (texts, want) => {
        expect(joinReplyParts(texts)).toBe(want);
    });
});

describe('isEmptyStreamError', () => {
    it('detects empty-stream retry exhaustion errors', () => {
        expect(isEmptyStreamError('LLM returned empty response after multiple retries. Please try again.')).toBe(true);
        expect(isEmptyStreamError('LLM_EMPTY_STREAM')).toBe(true);
        expect(isEmptyStreamError('Error: 401 Unauthorized')).toBe(false);
        expect(isEmptyStreamError('')).toBe(false);
        expect(isEmptyStreamError(undefined)).toBe(false);
    });
});

describe('isChannelSource', () => {
    it('identifies channel bridge sources only', () => {
        for (const src of ['feishu', 'lark', 'telegram', 'telegram-group', 'discord', 'weixin', 'dingtalk', 'raft']) {
            expect(isChannelSource(src)).toBe(true);
        }
        for (const src of ['', 'chat', 'cron', 'heartbeat', 'background-resume', undefined, null]) {
            expect(isChannelSource(src)).toBe(false);
        }
    });
});

describe('isSilentNotificationOnlyTurn', () => {
    it('treats notification-only stop turns on channels as intentional silence', () => {
        expect(
            isSilentNotificationOnlyTurn({
                finishReason: 'stop',
                outputTokens: 32,
                notificationOverview: '群成员回复“好”，保持静默。',
                isChannel: true,
            })
        ).toBe(true);
    });

    it('accepts an empty closed <alma_notification></alma_notification> tag on a stop channel turn', () => {
        expect(
            isSilentNotificationOnlyTurn({
                finishReason: 'stop',
                outputTokens: 12,
                rawStepText: '<alma_notification></alma_notification>',
                notificationOverview: undefined,
                isChannel: true,
            })
        ).toBe(true);
    });

    it('rejects genuine empty upstream streams (0 output tokens or no internal tag)', () => {
        expect(
            isSilentNotificationOnlyTurn({
                finishReason: 'stop',
                outputTokens: 0,
                notificationOverview: 'anything',
                isChannel: true,
            })
        ).toBe(false);

        expect(
            isSilentNotificationOnlyTurn({
                finishReason: 'stop',
                outputTokens: 0,
                rawStepText: '',
                notificationOverview: undefined,
                isChannel: true,
            })
        ).toBe(false);

        expect(
            isSilentNotificationOnlyTurn({
                finishReason: 'stop',
                outputTokens: 25,
                rawStepText: '',
                notificationOverview: undefined,
                isChannel: true,
            })
        ).toBe(false);
    });

    it('rejects non-stop finish reasons and non-channel turns', () => {
        expect(
            isSilentNotificationOnlyTurn({
                finishReason: 'error',
                outputTokens: 24,
                notificationOverview: 'partial',
                isChannel: true,
            })
        ).toBe(false);

        expect(
            isSilentNotificationOnlyTurn({
                finishReason: 'stop',
                outputTokens: 24,
                notificationOverview: 'done',
                isChannel: false,
            })
        ).toBe(false);
    });
});
