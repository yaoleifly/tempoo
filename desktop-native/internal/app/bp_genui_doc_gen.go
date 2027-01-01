// Code generated from shared/components/generative-ui/assemble-document.ts by
// scratchpad bpg/gendoc.py; DO NOT EDIT.

package app

var bpgThemeCSS = `
:root {
  --background: #ffffff;
  --foreground: #1a1a1a;
  --card: #ffffff;
  --card-foreground: #1a1a1a;
  --popover: #eef2f6;
  --popover-foreground: #1a1a1a;
  --primary: #7299a0;
  --primary-foreground: #f8fafc;
  --secondary: #e8ecf1;
  --secondary-foreground: #1e293b;
  --muted: #f1f5f9;
  --muted-foreground: #64748b;
  --accent: #f1f5f9;
  --accent-foreground: #1e293b;
  --destructive: #c45c5c;
  --destructive-foreground: #ffffff;
  --border: #e2e8f0;
  --input: #e2e8f0;
  --ring: #cbd5e1;
  --radius: 0.625rem;
  --chart-1: #e07a5f;
  --chart-2: #3d9ea0;
  --chart-3: #2d5f6e;
  --chart-4: #d4a843;
  --chart-5: #c98a4f;
  --font-sans: system-ui, -apple-system, "Segoe UI", Roboto, sans-serif;
  --font-mono: "SF Mono", "Fira Code", "Fira Mono", monospace;
}
[data-theme="dark"], html.dark {
  --background: #282c34;
  --foreground: #dcdfe4;
  --card: #21252b;
  --card-foreground: #dcdfe4;
  --popover: #21252b;
  --popover-foreground: #dcdfe4;
  --primary: #61afef;
  --primary-foreground: #0c111a;
  --secondary: #3e4451;
  --secondary-foreground: #f2f4f8;
  --muted: #3b404c;
  --muted-foreground: #8b92a4;
  --accent: #98c379;
  --accent-foreground: #0f141b;
  --destructive: #b56b6f;
  --destructive-foreground: #ffffff;
  --border: #3e4451;
  --input: #4b5263;
  --ring: rgba(97, 175, 239, 0.25);
  --chart-1: #61afef;
  --chart-2: #c678dd;
  --chart-3: #e5c07b;
  --chart-4: #98c379;
  --chart-5: #e06c75;
}
`

var bpgWin98CSS = `
* { border-radius: 0 !important; }
body { font-family: Tahoma, 'MS Sans Serif', Arial, sans-serif; }
button {
  background: #c0c0c0; color: #0a0a0a; border: none;
  box-shadow: inset -1px -1px #0a0a0a, inset 1px 1px #ffffff, inset -2px -2px #808080, inset 2px 2px #dfdfdf;
}
button:hover { background: #c0c0c0; }
button:active {
  transform: none;
  box-shadow: inset -1px -1px #ffffff, inset 1px 1px #0a0a0a, inset -2px -2px #dfdfdf, inset 2px 2px #808080;
}
button.primary {
  background: #c0c0c0; color: #0a0a0a;
  box-shadow: inset -2px -2px #0a0a0a, inset 1px 1px #0a0a0a, inset 2px 2px #ffffff, inset -3px -3px #808080, inset 3px 3px #dfdfdf;
}
button.primary:hover { opacity: 1; }
input[type="text"], input[type="number"], input[type="email"], input[type="search"], textarea, select {
  background: #ffffff; border: none;
  box-shadow: inset -1px -1px #ffffff, inset 1px 1px #808080, inset -2px -2px #dfdfdf, inset 2px 2px #0a0a0a;
}
input:focus, textarea:focus, select:focus { box-shadow: inset -1px -1px #ffffff, inset 1px 1px #808080, inset -2px -2px #dfdfdf, inset 2px 2px #0a0a0a; outline: 1px dotted #0a0a0a; outline-offset: -4px; }
input[type="range"] {
  -webkit-appearance: none; appearance: none;
  height: 21px; background: transparent; border: none; box-shadow: none; padding: 0;
}
input[type="range"]:focus { outline: none; }
input[type="range"]::-webkit-slider-runnable-track {
  height: 2px; background: #000; border-right: 1px solid grey; border-bottom: 1px solid grey;
  box-shadow: 1px 0 0 #fff, 1px 1px 0 #fff, 0 1px 0 #fff, -1px 0 0 #a9a9a9, -1px -1px 0 #a9a9a9, 0 -1px 0 #a9a9a9, -1px 1px 0 #fff, 1px -1px #a9a9a9;
}
input[type="range"]::-webkit-slider-thumb {
  -webkit-appearance: none; appearance: none;
  width: 11px; height: 21px; margin-top: -10px; border: none; border-radius: 0;
  background: url("data:image/svg+xml;charset=utf-8,%3Csvg width='11' height='21' fill='none' xmlns='http://www.w3.org/2000/svg'%3E%3Cpath fill-rule='evenodd' clip-rule='evenodd' d='M0 0v16h2v2h2v2h1v-1H3v-2H1V1h9V0z' fill='%23fff'/%3E%3Cpath fill-rule='evenodd' clip-rule='evenodd' d='M1 1v15h1v1h1v1h1v1h2v-1h1v-1h1v-1h1V1z' fill='%23C0C7C8'/%3E%3Cpath fill-rule='evenodd' clip-rule='evenodd' d='M9 1h1v15H8v2H6v2H5v-1h2v-2h2z' fill='%2387888F'/%3E%3Cpath fill-rule='evenodd' clip-rule='evenodd' d='M10 0h1v16H9v2H7v2H5v1h1v-2h2v-2h2z' fill='%23000'/%3E%3C/svg%3E");
  box-shadow: none;
}
input[type="checkbox"], input[type="radio"] { accent-color: #000080; }
.card { background: #c0c0c0; color: #0a0a0a; border: none;
  box-shadow: inset -1px -1px #0a0a0a, inset 1px 1px #ffffff, inset -2px -2px #808080, inset 2px 2px #dfdfdf; }
.badge { background: #ffffff; color: #0a0a0a; box-shadow: inset -1px -1px #dfdfdf, inset 1px 1px #808080; }
pre, code { background: #ffffff; border: none; box-shadow: inset -1px -1px #ffffff, inset 1px 1px #808080; }
tr:hover td { background: #000080; color: #ffffff; }
`

var bpgWinXPCSS = `
body { font-family: Tahoma, 'Segoe UI', Arial, sans-serif; }
::selection { background: #316ac5; color: #fff; }
button {
  background: linear-gradient(180deg, #fff, #ecebe5 86%, #d8d0c4); color: #1a1815;
  border: 1px solid #003c74; border-radius: 3px; box-shadow: none;
}
button:hover {
  background: linear-gradient(180deg, #fff, #ecebe5 86%, #d8d0c4);
  box-shadow: inset -1px 1px #fff0cf, inset 1px 2px #fdd889, inset -2px 2px #fbc761, inset 2px -2px #e5a01a;
  opacity: 1;
}
button:active {
  transform: none;
  background: linear-gradient(180deg, #cdcac3, #e3e3db 8%, #e5e5de 94%, #f2f2f1);
  box-shadow: none;
}
button.primary {
  background: linear-gradient(180deg, #fff, #ecebe5 86%, #d8d0c4); color: #1a1815;
  box-shadow: inset -1px 1px #cee7ff, inset 1px 2px #98b8ea, inset -2px 2px #bcd4f6, inset 1px -1px #89ade4, inset 2px -2px #89ade4;
}
button.primary:hover { opacity: 1; }
input[type="text"], input[type="number"], input[type="email"], input[type="search"], textarea, select {
  background: #ffffff; border: 1px solid #7f9db9; border-radius: 0; box-shadow: none;
}
input:focus, textarea:focus, select:focus { outline: 1px dotted #000; outline-offset: -4px; }
input[type="range"] {
  -webkit-appearance: none; appearance: none;
  height: 21px; background: transparent; border: none; box-shadow: none; padding: 0;
}
input[type="range"]:focus { outline: none; }
input[type="range"]::-webkit-slider-runnable-track {
  width:100%;
  height:2px;
  box-sizing:border-box;
  background:#ecebe4;
  border-right:1px solid #f3f2ea;
  border-bottom:1px solid #f3f2ea;
  border-radius:2px;
  box-shadow:1px 0 0 #fff,1px 1px 0 #fff,0 1px 0 #fff,-1px 0 0 #9d9c99,-1px -1px 0 #9d9c99,0 -1px 0 #9d9c99,-1px 1px 0 #fff,1px -1px #9d9c99;
}
input[type="range"]::-webkit-slider-thumb {
  -webkit-appearance: none; appearance: none;
  width: 11px; height: 21px; margin-top: -10px; border: none; border-radius: 0;
  background: url("data:image/svg+xml;charset=utf-8,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 -0.5 11 21' shape-rendering='crispEdges'%3E%3Cpath stroke='%23becbd3' d='M1 0h1M0 1h1'/%3E%3Cpath stroke='%23b6c5cd' d='M2 0h1M0 2h1'/%3E%3Cpath stroke='%23b5c4cd' d='M3 0h5M0 3h1M0 4h1M0 5h1M0 6h1M0 7h1M0 8h1M0 9h1m-1 1h1m-1 1h1m-1 1h1m-1 1h1'/%3E%3Cpath stroke='%23afbfc8' d='M8 0h1M0 14h1'/%3E%3Cpath stroke='%239fb2be' d='M9 0h1M0 15h1'/%3E%3Cpath stroke='%23a6d1b1' d='M1 1h1'/%3E%3Cpath stroke='%236fd16e' d='M2 1h1M1 2h1'/%3E%3Cpath stroke='%2367ce65' d='M3 1h1M1 3h1'/%3E%3Cpath stroke='%2366ce64' d='M4 1h3'/%3E%3Cpath stroke='%2362cd61' d='M7 1h1'/%3E%3Cpath stroke='%2345c343' d='M8 1h1M7 2h1'/%3E%3Cpath stroke='%2363ac76' d='M9 1h1M2 16h1m0 1h1m0 1h1'/%3E%3Cpath stroke='%23879aa6' d='M10 1h1'/%3E%3Cpath stroke='%2363cd62' d='M2 2h1'/%3E%3Cpath stroke='%2349c547' d='M3 2h1M2 3h1'/%3E%3Cpath stroke='%2347c446' d='M4 2h3'/%3E%3Cpath stroke='%2321b71f' d='M8 2h1'/%3E%3Cpath stroke='%231da41c' d='M9 2h1'/%3E%3Cpath stroke='%237d8e99' d='M10 2h1'/%3E%3Cpath stroke='%2325b923' d='M3 3h1'/%3E%3Cpath stroke='%2321b81f' d='M4 3h4M2 15h1'/%3E%3Cpath stroke='%231ea71c' d='M8 3h1'/%3E%3Cpath stroke='%231b9619' d='M9 3h1'/%3E%3Cpath stroke='%23778892' d='M10 3h1m-1 1h1m-1 1h1m-1 1h1m-1 1h1m-1 1h1m-1 1h1m-1 1h1m-1 1h1m-1 1h1m-1 1h1'/%3E%3Cpath stroke='%23f7f7f4' d='M1 4h1M1 5h1M1 6h1M1 7h1M1 8h1M1 9h1m-1 1h1m-1 1h1m-1 1h1m-1 1h1'/%3E%3Cpath stroke='%23f5f5f2' d='M2 4h1M2 5h1M2 6h1M2 7h1M2 8h1M2 9h1m-1 1h1m-1 1h1m-1 1h1m-1 1h1'/%3E%3Cpath stroke='%23f3f3ef' d='M3 4h5M3 5h5M3 6h5M3 7h5M3 8h5M3 9h5m-5 1h5m-5 1h5m-5 1h5m-5 1h4m-4 1h3m-2 1h1'/%3E%3Cpath stroke='%23dcdcd9' d='M8 4h1M8 5h1M8 6h1M8 7h1M8 8h1M8 9h1m-1 1h1m-1 1h1m-1 1h1'/%3E%3Cpath stroke='%23c3c3c0' d='M9 4h1M9 5h1M9 6h1M9 7h1M9 8h1M9 9h1m-1 1h1m-1 1h1m-1 1h1'/%3E%3Cpath stroke='%23f1f1ed' d='M7 13h1m-2 1h1m-2 1h1'/%3E%3Cpath stroke='%23dbdbd8' d='M8 13h1'/%3E%3Cpath stroke='%23c4c4c1' d='M9 13h1'/%3E%3Cpath stroke='%234bc549' d='M1 14h1'/%3E%3Cpath stroke='%23f4f4f1' d='M2 14h1'/%3E%3Cpath stroke='%23e6e6e2' d='M7 14h1m-2 1h1'/%3E%3Cpath stroke='%23cececa' d='M8 14h1'/%3E%3Cpath stroke='%231a9319' d='M9 14h1'/%3E%3Cpath stroke='%23788993' d='M10 14h1'/%3E%3Cpath stroke='%2369b17b' d='M1 15h1'/%3E%3Cpath stroke='%23f2f2ee' d='M3 15h1m0 1h1'/%3E%3Cpath stroke='%23d0d0cc' d='M7 15h1m-2 1h1'/%3E%3Cpath stroke='%231a9118' d='M8 15h1m-2 1h1m-2 1h1'/%3E%3Cpath stroke='%234c845a' d='M9 15h1'/%3E%3Cpath stroke='%2372838d' d='M10 15h1'/%3E%3Cpath stroke='%2391a6b2' d='M1 16h1m0 1h1m0 1h1m0 1h1'/%3E%3Cpath stroke='%2321b61f' d='M3 16h1m0 1h1'/%3E%3Cpath stroke='%23e7e7e3' d='M5 16h1'/%3E%3Cpath stroke='%234b8259' d='M8 16h1m-2 1h1m-2 1h1'/%3E%3Cpath stroke='%236e7e88' d='M9 16h1m-2 1h1m-2 1h1m-2 1h1'/%3E%3Cpath stroke='%23d7d7d4' d='M5 17h1'/%3E%3Cpath stroke='%231da21b' d='M5 18h1'/%3E%3Cpath stroke='%23589868' d='M5 19h1'/%3E%3Cpath stroke='%2380929e' d='M5 20h1'/%3E%3C/svg%3E");
  box-shadow: none;
}
input[type="checkbox"], input[type="radio"] { accent-color: #316ac5; }
.card { background: #ffffff; color: #1a1815; border: 1px solid #aca899; border-radius: 3px; box-shadow: none; }
.badge { background: #316ac5; color: #ffffff; border-radius: 3px; }
pre, code { background: #ffffff; border: 1px solid #7f9db9; box-shadow: none; }
tr:hover td { background: #316ac5; color: #ffffff; }
`

var bpgLonghornCSS = `
body { font-family: 'Segoe UI', Tahoma, Arial, sans-serif; }
::selection { background: #86b2e3; color: #fff; }
button {
  background: linear-gradient(180deg, #f4fcfc 20%, #d7e4fb 35%); color: #3a3f4a;
  border: 1px solid #9aa5c0; border-radius: 3px; box-shadow: none;
}
button:hover { background: linear-gradient(180deg, #f4fcfc 20%, #d7e4fb 35%); box-shadow: inset 0 0 3px 4px #d0e2ff; opacity: 1; }
button:active { transform: none; background: linear-gradient(180deg, #d5e0f2, #e4ecf9); box-shadow: none; }
button.primary {
  background: linear-gradient(180deg, #f4fcfc 20%, #d7e4fb 35%); color: #3a3f4a;
  border-color: #7e9cc9; box-shadow: inset 0 0 3px 2px #d0e2ff;
}
button.primary:hover { opacity: 1; }
input[type="text"], input[type="number"], input[type="email"], input[type="search"], textarea, select {
  background: #ffffff; color: #3a3f4a; border: 1px solid #a5b2cf; border-radius: 3px; box-shadow: none;
}
input:focus, textarea:focus, select:focus { outline: none; border-color: #86b2e3; box-shadow: 0 0 0 1px rgba(134,178,227,0.45); }
input[type="range"] {
  -webkit-appearance: none; appearance: none;
  height: 18px; background: transparent; border: none; box-shadow: none; padding: 0;
}
input[type="range"]:focus { outline: none; }
input[type="range"]::-webkit-slider-runnable-track {
  height: 4px; background: #ffffff; border: 1px solid #a5b2cf; border-radius: 2px;
}
input[type="range"]::-webkit-slider-thumb {
  -webkit-appearance: none; appearance: none;
  width: 12px; height: 18px; margin-top: -8px; border-radius: 3px;
  background: linear-gradient(180deg, #cfe3fb, #8db9ef 45%, #70a5e8); border: 1px solid #6b9cd6;
  box-shadow: inset 0 1px rgba(255,255,255,0.6);
}
input[type="checkbox"], input[type="radio"] { accent-color: #4f88d6; }
.card { background: #ffffff; color: #3a3f4a; border: 1px solid #c9d4ea; border-radius: 3px; box-shadow: none; }
.badge { background: #86b2e3; color: #ffffff; border-radius: 3px; }
pre, code { background: #f5f8fd; border: 1px solid #c9d4ea; }
tr:hover td { background: #86b2e3; color: #ffffff; }
`

var bpgLonghornDarkCSS = `
body { font-family: 'Segoe UI', Tahoma, Arial, sans-serif; }
::selection { background: #8578c7; color: #fff; }
button {
  background: linear-gradient(180deg, #2e2e36 20%, #232329 35%); color: #e4e4ea;
  border: 1px solid #45454f; border-radius: 3px; box-shadow: none;
}
button:hover { background: linear-gradient(180deg, #2e2e36 20%, #232329 35%); box-shadow: inset 0 0 3px 4px rgba(133,120,199,0.45); opacity: 1; }
button:active { transform: none; background: linear-gradient(180deg, #1a1a20, #24242b); box-shadow: none; }
button.primary {
  background: linear-gradient(180deg, #2e2e36 20%, #232329 35%); color: #e4e4ea;
  border-color: #6f63ad; box-shadow: inset 0 0 3px 2px rgba(133,120,199,0.4);
}
button.primary:hover { opacity: 1; }
input[type="text"], input[type="number"], input[type="email"], input[type="search"], textarea, select {
  background: #101014; color: #e4e4ea; border: 1px solid #3c3c46; border-radius: 3px; box-shadow: none;
}
input:focus, textarea:focus, select:focus { outline: none; border-color: #8578c7; box-shadow: 0 0 0 1px rgba(133,120,199,0.45); }
input[type="range"] {
  -webkit-appearance: none; appearance: none;
  height: 18px; background: transparent; border: none; box-shadow: none; padding: 0;
}
input[type="range"]:focus { outline: none; }
input[type="range"]::-webkit-slider-runnable-track {
  height: 4px; background: #101014; border: 1px solid #3c3c46; border-radius: 2px;
}
input[type="range"]::-webkit-slider-thumb {
  -webkit-appearance: none; appearance: none;
  width: 12px; height: 18px; margin-top: -8px; border-radius: 3px;
  background: linear-gradient(180deg, #a99fdb, #8578c7 45%, #6f63ad); border: 1px solid #5c5194;
  box-shadow: inset 0 1px rgba(255,255,255,0.25);
}
input[type="checkbox"], input[type="radio"] { accent-color: #8578c7; }
.card { background: #1d1d22; color: #e4e4ea; border: 1px solid #33333c; border-radius: 3px; box-shadow: none; }
.badge { background: #8578c7; color: #ffffff; border-radius: 3px; }
pre, code { background: #17171a; border: 1px solid #2e2e36; }
tr:hover td { background: #8578c7; color: #ffffff; }
`

var bpgQQ2006CSS = `
body { font-family: Tahoma, 'Segoe UI', Arial, sans-serif; color: #0b2545; }
::selection { background: #b6d8ff; color: #0b2545; }
button {
  background: linear-gradient(180deg, #eff7ff, #c2dbf5); color: #0b2545;
  border: 1px solid #5b89bf; border-radius: 2px;
  box-shadow: inset 1px 1px #ffffff, inset -1px -1px #7da2cc;
}
button:hover {
  background: linear-gradient(180deg, #fff8db, #ffe49e); border-color: #e08e00; color: #9e3800; opacity: 1;
}
button:active {
  transform: none; background: linear-gradient(180deg, #c2dbf5, #eff7ff);
  box-shadow: inset 1px 1px #7da2cc, inset -1px -1px #ffffff;
}
button.primary {
  background: linear-gradient(180deg, #6ab5ff, #1e6dd0 55%, #0f4da3); color: #ffffff;
  border: 1px solid #1c4a82;
}
button.primary:hover { opacity: 1; background: linear-gradient(180deg, #7ec2ff, #2678dc 55%, #1458b5); color: #ffffff; }
input[type="text"], input[type="number"], input[type="email"], input[type="search"], textarea, select {
  background: #ffffff; color: #0b2545; border: 1px solid #3a6ca8; border-radius: 2px; box-shadow: none;
}
input:focus, textarea:focus, select:focus { outline: none; border-color: #1560bd; box-shadow: 0 0 0 1px rgba(21,96,189,0.35); }
input[type="checkbox"], input[type="radio"] { accent-color: #1560bd; }
.card { background: #f5faff; color: #0b2545; border: 1px solid #5b89bf; border-radius: 2px; box-shadow: inset 1px 1px #ffffff; }
.badge { background: #fffbe6; color: #664900; border: 1px solid #e2c46d; border-radius: 2px; }
pre, code { background: #f5faff; border: 1px solid #7da2cc; }
tr:hover td { background: #2874d4; color: #ffffff; }
`

var bpgFormCSSHead = `
* { box-sizing: border-box; margin: 0; }
html { background: transparent; overflow: hidden; }
body {
  font-family: var(--font-sans);
  font-size: 14px;
  line-height: 1.6;
  color: var(--foreground);
  background: transparent;
  -webkit-font-smoothing: antialiased;
  padding: 0;
  overflow: hidden;
}
h1, h2, h3, h4, h5, h6 { color: var(--foreground); font-weight: 600; }
h1 { font-size: 1.5rem; margin-bottom: 0.75rem; }
h2 { font-size: 1.25rem; margin-bottom: 0.5rem; }
h3 { font-size: 1.1rem; margin-bottom: 0.5rem; }
p { margin-bottom: 0.5rem; color: var(--foreground); }
small, .text-muted { color: var(--muted-foreground); }

button {
  font-family: inherit;
  font-size: 13px;
  font-weight: 500;
  padding: 6px 14px;
  border: 1px solid var(--border);
  border-radius: var(--radius);
  background: var(--background);
  color: var(--foreground);
  cursor: pointer;
  transition: background 0.15s, border-color 0.15s, transform 0.1s;
}
button:hover { background: var(--muted); border-color: var(--muted-foreground); }
button:active { transform: scale(0.98); }
button.primary {
  background: var(--primary);
  color: var(--primary-foreground);
  border-color: var(--primary);
}
button.primary:hover { opacity: 0.9; }
button.destructive {
  background: transparent;
  color: var(--destructive);
  border-color: var(--destructive);
}
button.destructive:hover { background: var(--destructive); color: var(--destructive-foreground); }

input[type="text"], input[type="number"], input[type="email"], input[type="search"],
textarea, select {
  font-family: inherit;
  font-size: 13px;
  padding: 6px 12px;
  height: 34px;
  border: 1px solid var(--border);
  border-radius: var(--radius);
  background: var(--background);
  color: var(--foreground);
  transition: border-color 0.15s, box-shadow 0.15s;
  width: 100%;
}
input:hover, textarea:hover, select:hover { border-color: var(--muted-foreground); }
input:focus, textarea:focus, select:focus {
  outline: none;
  border-color: var(--primary);
  box-shadow: 0 0 0 2px var(--ring);
}
textarea { height: auto; min-height: 72px; resize: vertical; }
input::placeholder, textarea::placeholder { color: var(--muted-foreground); }

input[type="range"] {
  -webkit-appearance: none; appearance: none;
  height: 4px; background: var(--border); border-radius: 2px; border: none; outline: none;
}
input[type="range"]::-webkit-slider-thumb {
  -webkit-appearance: none; width: 16px; height: 16px; border-radius: 50%;
  background: var(--primary); cursor: pointer;
  box-shadow: 0 1px 3px rgba(0,0,0,0.15);
}
input[type="checkbox"], input[type="radio"] {
  width: 15px; height: 15px; accent-color: var(--primary);
}
label { font-size: 13px; font-weight: 500; color: var(--foreground); }

a { color: var(--primary); text-decoration: none; }
a:hover { text-decoration: underline; }

code {
  font-family: var(--font-mono);
  font-size: 12px;
  background: var(--muted);
  color: var(--foreground);
  padding: 2px 5px;
  border-radius: calc(var(--radius) * 0.6);
}
pre {
  font-family: var(--font-mono);
  font-size: 12px;
  background: var(--muted);
  color: var(--foreground);
  padding: 12px;
  border-radius: var(--radius);
  overflow-x: auto;
  border: 1px solid var(--border);
}

table { width: 100%; border-collapse: collapse; font-size: 13px; }
th { text-align: left; font-weight: 600; padding: 8px 12px; border-bottom: 2px solid var(--border); color: var(--foreground); }
td { padding: 8px 12px; border-bottom: 1px solid var(--border); color: var(--foreground); }
tr:hover td { background: var(--muted); }

.card {
  background: var(--card);
  color: var(--card-foreground);
  border: 1px solid var(--border);
  border-radius: var(--radius);
  padding: 16px;
}
.badge {
  display: inline-flex; align-items: center;
  font-size: 11px; font-weight: 500;
  padding: 2px 8px; border-radius: 9999px;
  background: var(--secondary); color: var(--secondary-foreground);
}
.badge.primary { background: var(--primary); color: var(--primary-foreground); }

hr { border: none; border-top: 1px solid var(--border); margin: 12px 0; }

/* SVG classes */
svg text { font-family: var(--font-sans); fill: var(--foreground); }
svg .node rect, svg .box rect, svg rect.box { fill: var(--muted); stroke: var(--border); rx: 6; }
svg .node:hover { opacity: 0.85; cursor: pointer; }
svg .arr, svg .edge { stroke: var(--muted-foreground); stroke-width: 1.5; fill: none; }
svg .label { font-size: 12px; fill: var(--muted-foreground); }
`

var bpgFormCSSTail = `

/* Chart colors via Alma variables */
.chart-1, [data-chart="1"] { color: var(--chart-1); fill: var(--chart-1); }
.chart-2, [data-chart="2"] { color: var(--chart-2); fill: var(--chart-2); }
.chart-3, [data-chart="3"] { color: var(--chart-3); fill: var(--chart-3); }
.chart-4, [data-chart="4"] { color: var(--chart-4); fill: var(--chart-4); }
.chart-5, [data-chart="5"] { color: var(--chart-5); fill: var(--chart-5); }

@keyframes _fadeIn { from { opacity: 0; transform: translateY(4px); } to { opacity: 1; transform: none; } }
@media (prefers-reduced-motion: reduce) {
  *, *::before, *::after { animation-duration: 0.01ms !important; animation-iteration-count: 1 !important; }
}
`

var bpgBridgeJS = `
window._morphReady = false;
window._pending = null;
window._setContent = function(html) {
  if (!window._morphReady) { window._pending = html; return; }
  var root = document.getElementById('content');
  if (!root) return;
  var target = document.createElement('div');
  target.id = 'content';
  target.innerHTML = html;
  morphdom(root, target, {
    onBeforeElUpdated: function(from, to) {
      if (from.isEqualNode(to)) return false;
      return true;
    },
    onNodeAdded: function(node) {
      if (node.nodeType === 1 && node.tagName !== 'STYLE' && node.tagName !== 'SCRIPT') {
        node.style.animation = '_fadeIn 0.3s ease both';
      }
      return node;
    }
  });
  reportSize();
};
window._runScripts = function() {
  document.querySelectorAll('#content script').forEach(function(old) {
    var s = document.createElement('script');
    if (old.src) { s.src = old.src; } else { s.textContent = old.textContent; }
    old.parentNode.replaceChild(s, old);
  });
  setTimeout(reportSize, 100);
};
function reportSize() {
  var c = document.getElementById('content');
  var h = c ? c.offsetHeight : document.documentElement.scrollHeight;
  var n = c ? c.querySelectorAll('*').length : 0;
  window.parent.postMessage({ type: 'widget-resize', height: h, elementCount: n }, '*');
}
var _ro = new ResizeObserver(reportSize);
// Bridge: sendPrompt — sends a message to chat as if the user typed it
// What is typed in a password field stays on the page: a sent prompt is a chat
// message, kept in its history and read by the model (Discord: fan).
var _pw = [];
document.addEventListener('input', function(e) {
  var f = e.target;
  if (!f || (f.type !== 'password' && _pw.indexOf(f) < 0)) return;
  if (_pw.indexOf(f) < 0) _pw.push(f);
  f._typed = f.value;
}, true);
function _noSecrets(text) {
  if (typeof text !== 'string') return text;
  var dots = Array(7).join(String.fromCharCode(8226));
  _pw.concat([].slice.call(document.querySelectorAll('input[type=password]'))).forEach(function(f) {
    [f.value, f._typed].forEach(function(v) { if (v) text = text.split(v).join(dots); });
  });
  return text;
}
window.sendPrompt = function(text) {
  window.parent.postMessage({ type: 'send-prompt', text: _noSecrets(text) }, '*');
};
// Bridge: openLink — opens a URL in the default browser
window.openLink = function(url) {
  window.parent.postMessage({ type: 'open-link', url: url }, '*');
};
window.addEventListener('message', function(e) {
  var d = e.data;
  if (!d || typeof d !== 'object') return;
  if (d.type === 'set-content' && typeof d.html === 'string') {
    window._setContent(d.html);
  } else if (d.type === 'run-scripts') {
    window._runScripts();
  }
});
document.addEventListener('click', function(e) {
  var a = e.target.closest && e.target.closest('a[href]');
  if (a && a.href && a.href.startsWith('http')) {
    e.preventDefault();
    window.parent.postMessage({ type: 'open-link', url: a.href }, '*');
  }
});
var _ri = setInterval(reportSize, 300);
setTimeout(function() { clearInterval(_ri); }, 15000);
`

// bpgColorRamps is COLOR_RAMPS: stops 50, 100, 200, 600, 800.
var bpgColorRamps = []struct {
	name  string
	stops [5]string
}{
	{"purple", [5]string{"#EEEDFE", "#CECBF6", "#AFA9EC", "#534AB7", "#3C3489"}},
	{"teal", [5]string{"#E1F5EE", "#9FE1CB", "#5DCAA5", "#0F6E56", "#085041"}},
	{"coral", [5]string{"#FAECE7", "#F5C4B3", "#F0997B", "#993C1D", "#712B13"}},
	{"pink", [5]string{"#FBEAF0", "#F4C0D1", "#ED93B1", "#993556", "#72243E"}},
	{"gray", [5]string{"#F1EFE8", "#D3D1C7", "#B4B2A9", "#5F5E5A", "#444441"}},
	{"blue", [5]string{"#E6F1FB", "#B5D4F4", "#85B7EB", "#185FA5", "#0C447C"}},
	{"green", [5]string{"#EAF3DE", "#C0DD97", "#97C459", "#3B6D11", "#27500A"}},
	{"amber", [5]string{"#FAEEDA", "#FAC775", "#EF9F27", "#854F0B", "#633806"}},
	{"red", [5]string{"#FCEBEB", "#F7C1C1", "#F09595", "#A32D2D", "#791F1F"}},
}

// bpgLoadingPhrases is LOADING_PHRASES.
var bpgLoadingPhrases = []string{"Sketching pixels", "Wiring up nodes", "Painting gradients", "Compiling visuals", "Arranging atoms", "Rendering magic", "Polishing edges"}

// bpgThemeVars is WIDGET_THEME_VARS.
var bpgThemeVars = []string{"--background", "--foreground", "--card", "--card-foreground", "--popover", "--popover-foreground", "--primary", "--primary-foreground", "--secondary", "--secondary-foreground", "--muted", "--muted-foreground", "--accent", "--accent-foreground", "--destructive", "--destructive-foreground", "--border", "--input", "--ring", "--chart-1", "--chart-2", "--chart-3", "--chart-4", "--chart-5"}
