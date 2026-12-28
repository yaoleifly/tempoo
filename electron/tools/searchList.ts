// A web search's answer given as text: the pages it lists, each with the words
// that follow it. MCP search tools answer this way: "1. Title — URL" and the
// page's text, "Title: … / URL: …" blocks, or prose with a "Sources:" list at
// its end. Twin of server-go/internal/searchlist (one set of cases for both).

export interface ListedPage {
    title: string;
    url: string;
    text: string;
}

const NUMBERED = /^(\d{1,3})[.)][ \t]+(.*)$/;
const TITLE = /^title:[ \t]*(.+)$/i;
const URL_LINE = /^(?:(?:url|link):[ \t]*)?<?(https?:\/\/[^ \t<>]+)>?$/i;
const LINKS = [
    /^\[(.*)\]\(<?(https?:\/\/[^ \t<>]+)>?\)$/i,
    /^(.*?)[ \t]*\(<?(https?:\/\/[^ \t<>]+)>?\)$/i,
    /^(?:(.*?)[ \t]*(?:—|–|-|\||:|\uff1a)[ \t]+)?<?(https?:\/\/[^ \t<>]+)>?$/i,
];
const LABEL = /^(?:content|summary|description|text|snippet|highlights):[ \t]*/i;
const SOURCES = /^(?:#{1,6}[ \t]+)?(?:\*\*)?(?:sources|references|citations|来源|参考来源|参考资料)(?:\*\*)?[ \t]*[:\uff1a]?(?:\*\*)?$/i;
const LISTED = /^(?:[-*•]|\d{1,3}[.)]|\[\d{1,3}\])[ \t]+(.*)$/;

const trim = (s: string) => s.replace(/^[ \t\r\n]+|[ \t\r\n]+$/g, '');

/** `[Title](URL)`, `Title (URL)`, `Title — URL` or a bare URL. */
function linked(s: string): ListedPage | null {
    for (const re of LINKS) {
        const m = re.exec(trim(s));
        if (m) return { title: trim(m[1] ?? '') || m[2], url: m[2], text: '' };
    }
    return null;
}

/** The page numbered n that starts at line i, and how many lines name it. */
function startsPage(lines: string[], i: number, n: number): { page: ListedPage; took: number } | null {
    if (i >= lines.length) return null;
    const num = NUMBERED.exec(lines[i]);
    if (num) {
        if (Number(num[1]) !== n) return null;
        const page = linked(num[2]);
        if (page) return { page, took: 1 };
        const u = i + 1 < lines.length ? URL_LINE.exec(lines[i + 1]) : null;
        return u ? { page: { title: trim(num[2]), url: u[1], text: '' }, took: 2 } : null;
    }
    const title = TITLE.exec(lines[i]);
    if (!title) return null;
    // Its address is a line or a few below, past a date or a description.
    for (let j = i + 1; j < lines.length && j <= i + 5; j++) {
        if (TITLE.test(lines[j])) break;
        const u = URL_LINE.exec(lines[j]);
        if (u) return { page: { title: trim(title[1]), url: u[1], text: trim(lines.slice(i + 1, j).join('\n')) }, took: j - i + 1 };
    }
    return null;
}

/** Each address's first page. */
function once(pages: ListedPage[]): ListedPage[] {
    const seen = new Set<string>();
    return pages.filter(p => !seen.has(p.url) && seen.add(p.url));
}

/** An answer that ends with "Sources:" and a list of pages and nothing else. */
function sourcesAtEnd(raw: string[], lines: string[]): { pages: ListedPage[]; words: string } | null {
    let at = lines.length - 1;
    while (at >= 0 && !SOURCES.test(lines[at])) at--;
    if (at < 0) return null;
    const pages: ListedPage[] = [];
    for (const l of lines.slice(at + 1)) {
        if (!l) continue;
        const m = LISTED.exec(l);
        const page = m && linked(m[1]);
        if (!page) return null;
        pages.push(page);
    }
    return pages.length > 0 ? { pages: once(pages), words: trim(raw.slice(0, at).join('\n')) } : null;
}

/** Pages one after another, each with its text under it. */
function listed(raw: string[], lines: string[]): { pages: ListedPage[]; words: string } {
    const pages: ListedPage[] = [];
    let words = '';
    let body: string[] = [];
    let numbered = false;
    const flush = () => {
        const t = trim(body.join('\n'));
        if (pages.length === 0) words = t;
        else pages[pages.length - 1].text = trim(t.replace(LABEL, ''));
        body = [];
    };
    for (let i = 0; i < lines.length; ) {
        const found = startsPage(lines, i, pages.length + 1);
        // One answer lists its pages one way: another's shape inside a page's
        // text is that page's.
        const byNumber = !!found && NUMBERED.test(lines[i]);
        if (!found || (pages.length > 0 && byNumber !== numbered)) {
            body.push(raw[i]);
            i++;
            continue;
        }
        flush();
        numbered = byNumber;
        pages.push({ ...found.page, text: '' });
        if (found.page.text) body.push(found.page.text);
        i += found.took;
    }
    flush();
    // "Found 10 search results:" is no answer.
    if (pages.length > 0 && !words.includes('\n') && /[:\uff1a]$/.test(words)) words = '';
    return { pages: once(pages), words };
}

/**
 * The pages a text lists, and the words beside them (an answer written from
 * the pages, '' for none). A text that lists none is all words.
 */
export function parseSearchList(text: string): { pages: ListedPage[]; words: string } {
    // raw keeps a page's own indents; lines is what a page is found by.
    const raw = text.replace(/\r\n/g, '\n').split('\n');
    const lines = raw.map(trim);
    const first = Math.max(
        lines.findIndex(l => l !== ''),
        0
    );
    return (startsPage(lines, first, 1) ? null : sourcesAtEnd(raw, lines)) ?? listed(raw, lines);
}
