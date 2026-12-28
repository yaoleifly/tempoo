package app

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"syscall/js"
	"time"
)

// A page has one thread for everything, its goroutines too: goja held it
// up for a second or two while a chat's diagrams were laid out (Discord:
// alex). The browser has an engine of its own, and threads to run it in.

// m2BmPatience: a page cannot wait for the diagram, which comes in one of
// the browser's events.
const m2BmPatience = 0

// m2BmThread is the thread's script around the bundle. The bundle finds
// what goja has (m2_bm_vm.go): with a thread's own self or Worker, elkjs
// takes the thread's messages, or starts one more.
const (
	m2BmThreadHead = `const render=(function(self,Worker,window,document,importScripts,global,console,setTimeout,clearTimeout){
`
	m2BmThreadTail = `
;return typeof m2BmRender==="function"?m2BmRender:globalThis.m2BmRender})(undefined,undefined,undefined,undefined,undefined,globalThis,{log(){},warn(){},error(){},info(){},debug(){}},f=>{f();return 0},()=>{});
onmessage=e=>{let svg="",err="";try{svg=String(render(e.data[0],e.data[1]))}catch(x){err=String(x)||"failed"}postMessage([svg,err])};
`
)

type m2BmAnswer struct {
	svg, err string
	broken   bool // the thread itself failed, not this diagram
}

type m2BmThread struct {
	worker  js.Value
	answers chan m2BmAnswer
	funcs   []js.Func
}

func m2BmLoad() (eng m2BmEngine, err error) {
	defer func() {
		if r := recover(); r != nil { // a page that may start no threads
			eng, err = nil, errors.New("m2: no thread")
		}
	}()
	zr, err := gzip.NewReader(bytes.NewReader(m2BmBundle()))
	if err != nil {
		return nil, err
	}
	src, err := io.ReadAll(zr)
	if err != nil {
		return nil, err
	}
	part := js.Global().Get("Uint8Array").New(len(src))
	js.CopyBytesToJS(part, src)
	blob := js.Global().Get("Blob").New([]any{m2BmThreadHead, part, m2BmThreadTail}, map[string]any{"type": "text/javascript"})
	urls := js.Global().Get("URL")
	url := urls.Call("createObjectURL", blob)
	defer urls.Call("revokeObjectURL", url)
	t := &m2BmThread{worker: js.Global().Get("Worker").New(url), answers: make(chan m2BmAnswer, 1)}
	on := func(event string, f func(js.Value) m2BmAnswer) {
		fn := js.FuncOf(func(_ js.Value, args []js.Value) any {
			select {
			case t.answers <- f(args[0]):
			default:
			}
			return nil
		})
		t.funcs = append(t.funcs, fn)
		t.worker.Call("addEventListener", event, fn)
	}
	on("message", func(e js.Value) m2BmAnswer {
		d := e.Get("data")
		return m2BmAnswer{svg: d.Index(0).String(), err: d.Index(1).String()}
	})
	on("error", func(e js.Value) m2BmAnswer {
		e.Call("preventDefault")
		return m2BmAnswer{err: "m2: " + e.Get("message").String(), broken: true}
	})
	return t, nil
}

func (t *m2BmThread) render(code string, streaming bool) (svg string, err error, broken bool) {
	t.worker.Call("postMessage", []any{code, streaming})
	select {
	case a := <-t.answers:
		if a.err == "" {
			return a.svg, nil, false
		}
		if err = errors.New(a.err); !a.broken {
			return "", err, false
		}
	case <-time.After(10 * time.Second):
		err = errors.New("m2: mermaid layout timed out")
	}
	t.worker.Call("terminate")
	for _, f := range t.funcs {
		f.Release()
	}
	return "", err, true
}
