import type { LanguageModelV3, LanguageModelV3StreamPart } from '@ai-sdk/provider';

/** Each summary owns a temporary ACP session, never the chat's full session. */
export const ACP_SUMMARY_SESSION_MARK = '#alma-summary-';
const SUMMARY_TIMEOUT_MS = 5 * 60_000;
let seq = 0;

export function acpSummarySessionKey(threadId: string): string {
    return `${threadId}${ACP_SUMMARY_SESSION_MARK}${++seq}`;
}

export interface AcpSummaryLifetime {
    /** The generation that asked for this summary; manual compaction may omit it. */
    abortSignal?: AbortSignal;
    timeoutMs?: number;
}

export function acpSummaryLanguageModelV3(
    info: { provider: string; modelId: string; threadId: string },
    build: (sessionKey: string, requestThreadId: string) => Promise<LanguageModelV3>,
    dispose: (sessionKey: string) => Promise<void>,
    lifetime: AcpSummaryLifetime = {}
): LanguageModelV3 {
    const done = (key: string) => {
        try {
            void dispose(key).catch(error => console.warn(`[ACP] Could not stop summary session ${key}:`, error));
        } catch (error) {
            console.warn(`[ACP] Could not stop summary session ${key}:`, error);
        }
    };
    const call = (callerSignal?: AbortSignal) => {
        const key = acpSummarySessionKey(info.threadId);
        const controller = new AbortController();
        const { signal } = controller;
        let finished = false;
        let reader: ReadableStreamDefaultReader<LanguageModelV3StreamPart> | undefined;
        let streamController: ReadableStreamDefaultController<LanguageModelV3StreamPart> | undefined;
        let rejectAbort!: (reason: unknown) => void;
        const aborted = new Promise<never>((_, reject) => {
            rejectAbort = reject;
        });
        void aborted.catch(() => {});
        const parents = Array.from(new Set([lifetime.abortSignal, callerSignal].filter((s): s is AbortSignal => !!s)));
        const onParentAbort = (event: Event) => controller.abort((event.target as AbortSignal).reason);
        const timer = setTimeout(
            () => controller.abort(new DOMException('ACP summarization timed out', 'TimeoutError')),
            lifetime.timeoutMs ?? SUMMARY_TIMEOUT_MS
        );
        timer.unref?.();

        const stop = () => {
            if (finished) return;
            finished = true;
            clearTimeout(timer);
            for (const parent of parents) parent.removeEventListener('abort', onParentAbort);
            signal.removeEventListener('abort', onAbort);
            done(key);
        };
        const onAbort = () => {
            const reason = signal.reason ?? new DOMException('Summary cancelled', 'AbortError');
            stop();
            rejectAbort(reason);
            streamController?.error(reason);
            // A broken adapter may never settle cancel(); cancellation must not wait for it.
            if (reader) void reader.cancel(reason).catch(() => {});
        };
        signal.addEventListener('abort', onAbort, { once: true });
        for (const parent of parents) {
            if (parent.aborted) {
                controller.abort(parent.reason);
                break;
            }
            parent.addEventListener('abort', onParentAbort, { once: true });
        }
        const race = async <T>(operation: () => Promise<T>): Promise<T> => {
            signal.throwIfAborted();
            return Promise.race([operation(), aborted]);
        };
        const model = async () => {
            const model = await build(key, info.threadId);
            if (signal.aborted) {
                // build() may have registered an agent after the first cleanup.
                done(key);
                signal.throwIfAborted();
            }
            return model;
        };
        return {
            signal,
            race,
            model,
            stop,
            stream(r: ReadableStreamDefaultReader<LanguageModelV3StreamPart>, c: ReadableStreamDefaultController<LanguageModelV3StreamPart>) {
                reader = r;
                streamController = c;
                if (signal.aborted) {
                    c.error(signal.reason);
                    void r.cancel(signal.reason).catch(() => {});
                }
            },
        };
    };
    return {
        specificationVersion: 'v3',
        provider: info.provider,
        modelId: info.modelId,
        supportedUrls: {},
        doGenerate: async options => {
            const request = call(options.abortSignal);
            try {
                return await request.race(async () => (await request.model()).doGenerate({ ...options, abortSignal: request.signal }));
            } finally {
                request.stop();
            }
        },
        doStream: async options => {
            const request = call(options.abortSignal);
            try {
                const result = await request.race(async () => {
                    const model = await request.model();
                    const stream = await model.doStream({ ...options, abortSignal: request.signal });
                    if (request.signal.aborted) {
                        void stream.stream.cancel(request.signal.reason).catch(() => {});
                        request.signal.throwIfAborted();
                    }
                    return stream;
                });
                const reader = result.stream.getReader();
                const stream = new ReadableStream<LanguageModelV3StreamPart>({
                    start(controller) {
                        request.stream(reader, controller);
                    },
                    async pull(controller) {
                        try {
                            const { done: end, value } = await request.race(() => reader.read());
                            if (end) {
                                request.stop();
                                controller.close();
                            } else controller.enqueue(value);
                        } catch (error) {
                            request.stop();
                            controller.error(error);
                        }
                    },
                    cancel(reason) {
                        request.stop();
                        void reader.cancel(reason).catch(() => {});
                    },
                });
                return { ...result, stream };
            } catch (error) {
                request.stop();
                throw error;
            }
        },
    };
}
