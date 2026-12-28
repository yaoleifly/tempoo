import { describe, expect, it, vi } from 'vitest';

vi.mock('../channels/channel-mapping', () => ({
    channelMappingService: {
        getMappingByThreadId: () => ({ platform: 'weixin', chatId: 'wx-1' }),
        getAnyMappingByThreadId: () => ({ platform: 'weixin', chatId: 'wx-1' }),
    },
}));

import { bashTool } from './bash';
import { toolHooksContext } from './toolHooks';

// `alma send photo` goes to ALMA_CHAT_ID first: in a thread that is a
// channel's too, what the user asks for in the app stays in the app
// (Discord: fan).
describe.skipIf(process.platform === 'win32')('the channel chat a Bash call is told', () => {
    const chat = async (source?: string) => {
        const context = { threadId: 'thread1', messageId: 'm1', source } as any;
        const out = (await toolHooksContext.runWithContext(context, () =>
            bashTool.execute!({ command: 'echo "[$ALMA_CHAT_ID|$ALMA_THREAD_ID]"', description: 'd', run_in_background: false }, { toolCallId: 'c1', messages: [] } as any)
        )) as any;
        return out.stdout.trim();
    };
    it('is none for a turn sent in the app', async () => {
        expect(await chat()).toBe('[|thread1]');
    });
    it('is the thread’s for a turn from the channel or one that resumes it', async () => {
        expect(await chat('weixin')).toBe('[wx-1|thread1]');
        expect(await chat('background-resume')).toBe('[wx-1|thread1]');
    });
});
