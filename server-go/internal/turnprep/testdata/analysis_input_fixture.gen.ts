// Generates server-go/internal/turnprep/testdata/analysis_input_fixture.json:
// Node's buildAnalysisInputText on the messages Go's
// TestAnalysisInputTextMatchesNode replays. To regenerate, copy this file to
// electron/analysis-input-fixture.gen.test.ts, run
// `npx vitest run electron/analysis-input-fixture.gen.test.ts` and take the
// JSON line between the AIFIXTURE markers.
import { describe, it } from 'vitest';
import { buildAnalysisInputText } from './analysis-input';

const b64 = (s: string) => Buffer.from(s, 'utf-8').toString('base64');
const long = (n: number, unit = 'abcdefghij') => unit.repeat(Math.ceil(n / unit.length)).slice(0, n);
const cases: Array<{ name: string; message: unknown }> = [
    { name: 'none', message: null },
    { name: 'no parts', message: { role: 'user' } },
    { name: 'parts not array', message: { parts: 'x' } },
    { name: 'empty', message: { parts: [] } },
    { name: 'text', message: { parts: [{ type: 'text', text: 'hello' }] } },
    { name: 'two texts', message: { parts: [{ type: 'text', text: 'a' }, { type: 'reasoning', text: 'r' }, { type: 'text', text: 'b' }] } },
    { name: 'text not string', message: { parts: [{ type: 'text', text: 3 }, 'str', 7, [1], { type: 'text', text: 'ok' }] } },
    { name: 'null part', message: { parts: [{ type: 'text', text: 'a' }, null] } },
    { name: 'long typed', message: { parts: [{ type: 'text', text: long(7000) }] } },
    { name: 'long cjk', message: { parts: [{ type: 'text', text: long(6500, '中文字符测试') }] } },
    { name: 'exact budget', message: { parts: [{ type: 'text', text: long(6000) }] } },
    { name: 'image file', message: { parts: [{ type: 'text', text: 'look' }, { type: 'file', mediaType: 'image/png', filename: 'a.png', url: 'data:image/png;base64,iVBORw0KGgo=' }] } },
    { name: 'file no name', message: { parts: [{ type: 'file', url: 'https://x/y' }] } },
    { name: 'file empty name', message: { parts: [{ type: 'file', filename: '', mediaType: '', url: '' }] } },
    { name: 'text file b64', message: { parts: [{ type: 'text', text: '翻译一下' }, { type: 'file', mediaType: 'text/plain', filename: 'message.txt', url: `data:text/plain;base64,${b64('Hello world\nsecond line')}` }] } },
    { name: 'text file BASE64 upper', message: { parts: [{ type: 'file', mediaType: 'text/plain', filename: 'a.txt', url: `data:text/plain;BASE64,${b64('upper')}` }] } },
    { name: 'urlencoded', message: { parts: [{ type: 'file', mediaType: 'text/markdown', filename: 'n.md', url: 'data:text/markdown,%23%20Title%0Abody%20%E4%B8%AD' }] } },
    { name: 'bad percent', message: { parts: [{ type: 'file', mediaType: 'text/plain', filename: 'n.txt', url: 'data:text/plain,%E4%B8' }] } },
    { name: 'octet ts name', message: { parts: [{ type: 'file', mediaType: 'application/octet-stream', filename: 'x.ts', url: `data:application/octet-stream;base64,${b64('const a = 1;')}` }] } },
    { name: 'binary ts name', message: { parts: [{ type: 'file', mediaType: 'application/octet-stream', filename: 'x.ts', url: `data:;base64,${Buffer.from([0x47, 0, 1, 2]).toString('base64')}` }] } },
    { name: 'pdf named txt', message: { parts: [{ type: 'file', mediaType: 'application/pdf', filename: 'a.txt', url: `data:application/pdf;base64,${b64('text')}` }] } },
    { name: 'json+suffix', message: { parts: [{ type: 'file', mediaType: 'application/ld+json; charset=utf-8', filename: 'a', url: `data:x;base64,${b64('{"a":1}')}` }] } },
    { name: 'Dockerfile', message: { parts: [{ type: 'file', filename: 'dir/Dockerfile', url: `data:;base64,${b64('FROM alpine')}` }] } },
    { name: 'no comma', message: { parts: [{ type: 'file', mediaType: 'text/plain', url: 'data:text/plain;base64' }] } },
    { name: 'invalid utf8 text type', message: { parts: [{ type: 'file', mediaType: 'text/plain', filename: 'a.txt', url: `data:text/plain;base64,${Buffer.from([0x61, 0xe2, 0x82, 0x62, 0xff]).toString('base64')}` }] } },
    { name: 'urlsafe b64', message: { parts: [{ type: 'file', mediaType: 'text/plain', filename: 'a.txt', url: `data:text/plain;base64,${b64('??>>??').replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')}` }] } },
    { name: 'long attachment', message: { parts: [{ type: 'text', text: 'summarize' }, { type: 'file', mediaType: 'text/plain', filename: 'big.log', url: `data:text/plain;base64,${b64(long(5000, 'line of log\n'))}` }] } },
    { name: 'many attachments', message: { parts: [{ type: 'text', text: long(5000) }, ...Array.from({ length: 4 }, (_, i) => ({ type: 'file', mediaType: 'text/csv', filename: `t${i}.csv`, url: `data:text/csv;base64,${b64(long(2000, `${i},x\n`))}` }))] } },
    { name: 'attachment only blank typed', message: { parts: [{ type: 'text', text: '   \n' }, { type: 'file', mediaType: 'image/jpeg', url: 'https://img' }] } },
    { name: 'sent-at note', message: { parts: [{ type: 'text', text: '[Message sent-at: 2026-12-27 23:37:05 Sun (Asia/Shanghai, UTC+08:00) (= 2026-12-27T15:37:05.000Z); message time is not event/due/completion time.]' }, { type: 'text', text: '最近一周我在做什么研发项目' }] } },
    { name: 'sent-at and busy notes', message: { parts: [{ type: 'text', text: ' \n[Message sent-at: x]' }, { type: 'text', text: '[This message arrived while you were busy with another turn.]' }, { type: 'text', text: '[Replying to: a]' }, { type: 'text', text: 'see [Message sent-at: y]' }] } },
    { name: 'sent-at note and a picture', message: { parts: [{ type: 'text', text: '[Message sent-at: x]' }, { type: 'file', mediaType: 'image/png', filename: 'a.png', url: 'https://x/a.png' }] } },
    { name: 'sent-at note alone', message: { parts: [{ type: 'text', text: '[Message sent-at: x]' }] } },
    { name: 'emoji long', message: { parts: [{ type: 'text', text: long(6400, 'ab😀') }] } },
];

describe('analysis input fixture', () => {
    it('prints', () => {
        const out = cases.map(c => {
            try {
                const text = buildAnalysisInputText(c.message as never);
                // A cut between a surrogate pair's halves: Go defers instead.
                const lone = /[\ud800-\udbff](?![\udc00-\udfff])|(?<![\ud800-\udbff])[\udc00-\udfff]/.test(text);
                return { name: c.name, message: c.message, out: lone ? null : text, lone };
            } catch {
                return { name: c.name, message: c.message, out: null, lone: false };
            }
        });
        console.log('AIFIXTURE' + JSON.stringify(out) + 'AIFIXTURE');
    });
});
