//go:build !js

package app

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/dop251/goja"
)

// m2BmPatience: never block the UI thread synchronously waiting for Mermaid's
// background JS layout; render immediately with the native fallback and repaint
// via wake() as soon as beautiful-mermaid finishes.
const m2BmPatience = 0

type m2BmVM struct {
	vm *goja.Runtime
	fn goja.Callable
}

func m2BmLoad() (m2BmEngine, error) {
	zr, err := gzip.NewReader(bytes.NewReader(m2BmBundle()))
	if err != nil {
		return nil, err
	}
	src, err := io.ReadAll(zr)
	if err != nil {
		return nil, err
	}
	vm := goja.New()
	_, _ = vm.RunString("var console={log(){},warn(){},error(){},info(){},debug(){}};var global=globalThis;")
	_ = vm.Set("setTimeout", func(f goja.Callable, _ ...goja.Value) int { _, _ = f(nil); return 0 })
	_ = vm.Set("clearTimeout", func(goja.Value) {})
	_ = vm.Set("atob", func(s string) string { // entities' decode tables
		b, _ := base64.StdEncoding.DecodeString(s)
		r := make([]rune, len(b))
		for i, c := range b {
			r[i] = rune(c)
		}
		return string(r)
	})
	if _, err := vm.RunString(string(src)); err != nil {
		return nil, err
	}
	fn, ok := goja.AssertFunction(vm.Get("m2BmRender"))
	if !ok {
		return nil, errors.New("the bundle has no m2BmRender")
	}
	return &m2BmVM{vm, fn}, nil
}

func (e *m2BmVM) render(code string, streaming bool) (svg string, err error, broken bool) {
	defer func() {
		if r := recover(); r != nil {
			svg, err, broken = "", fmt.Errorf("m2: %v", r), true
		}
	}()
	t := time.AfterFunc(5*time.Second, func() { e.vm.Interrupt("m2: mermaid layout timed out") })
	v, err := e.fn(nil, e.vm.ToValue(code), e.vm.ToValue(streaming))
	t.Stop()
	e.vm.ClearInterrupt()
	if err != nil {
		return "", err, false
	}
	return v.String(), nil, false
}
