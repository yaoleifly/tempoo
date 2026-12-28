#!/bin/sh
# Copies shared/locales into the native build (go:embed
# cannot reach outside the module). i18n_test.go fails while they differ.
set -eu
cd "$(dirname "$0")/.."
cp ../shared/locales/en.json ../shared/locales/ja.json ../shared/locales/zh.json ../shared/locales/zh-TW.json ../shared/locales/ru.json ../shared/locales/ko.json ../shared/locales/vi.json ../shared/locales/tr.json internal/i18n/locales/
