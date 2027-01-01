package app

// bpgProseCSS sets a page embedded in a reply in the reply's own type and
// spacing (msgProseTheme, chat_rhythm.go), after the shared form style
// sheet (bp_genui_doc_gen.go), which the phones and shared pages keep. Only
// plain elements: whatever a page styles itself still wins, and so do the
// retro themes' rules, which come later.
const bpgProseCSS = `
/* Embedded in a reply: its type and its spacing */
html { scrollbar-width: none; }
body { font-size: 14px; line-height: 23px; color: color-mix(in srgb, var(--foreground) 90%, transparent); }
h1, h2, h3, h4, h5, h6 { margin: 20px 0 8px; text-wrap: balance; }
:is(h1, h2, h3, h4, h5, h6) + * { margin-top: 0; }
h1 { font-size: 20px; line-height: 27px; }
h2 { font-size: 18px; line-height: 25px; }
h3 { font-size: 16px; line-height: 23px; }
h4, h5, h6 { font-size: 14px; line-height: 21px; }
p { color: inherit; }
p, ul, ol, pre, table, blockquote, figure { margin: 12px 0; }
ul, ol { padding-left: 20px; }
li + li { margin-top: 4px; }
li > :is(p, ul, ol) { margin: 4px 0; }
blockquote { padding: 0 0 0 13px; border: 0; border-left: 2px solid color-mix(in srgb, var(--muted-foreground) 35%, transparent); background: none; border-radius: 0; color: inherit; font-style: normal; }
hr { margin: 12px 0; }
body > :first-child { margin-top: 0; }
body > :last-child { margin-bottom: 0; }
:is(p, ul, ol, pre, table, blockquote, h1, h2, h3, h4, h5, h6):first-child { margin-top: 0; }
:is(p, ul, ol, pre, table, blockquote):last-child { margin-bottom: 0; }
code { font-size: 12px; padding: 1px 5px; border-radius: 5px; }
pre { font-size: 13px; line-height: 20px; padding: 12px 16px; border: 0; border-radius: 8px; background: color-mix(in srgb, var(--foreground) 4%, transparent); }
pre code { font-size: inherit; padding: 0; background: none; border-radius: 0; }
table { font-size: 13px; line-height: 20px; }
th { padding: 7px 12px; border-bottom-width: 1px; }
td { padding: 7px 12px; }
th:first-child, td:first-child { padding-left: 0; }
th:last-child, td:last-child { padding-right: 0; }
thead:first-child tr:first-child th { padding-top: 0; }
tbody:last-child tr:last-child td { padding-bottom: 0; border-bottom: 0; }
tr:hover td { background: none; }
`
