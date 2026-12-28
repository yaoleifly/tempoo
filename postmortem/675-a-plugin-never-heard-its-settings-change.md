# 675: A plugin never heard that the user changed its settings

2026-12-27 · found while writing the QQ example for #382 · plugins

## What happened

The plugin docs offer `settings.onDidChange(listener)`. A plugin that used it was never called when the user changed its settings in Settings → Plugins. A plugin that keeps a connection open went on with the old address and token until it was switched off and on again, or until Alma was restarted.

## Cause

The listeners were a list inside `createPluginContext`, and only `settings.update()`, the plugin's own write, went through it. The settings page takes two other ways, and both only replaced `plugin.settings`:

- the Go server's `PUT /api/plugins/:id/settings`, through the `settings` op of `go-b94-bridge.ts`
- Node's own route, through `pluginManager.updatePluginSettings`

A plugin that reads `settings.get()` each time did get the new value, so the missing call was easy to overlook.

## Fix

Both ways now go through `pluginManager.setPluginSettings`. It compares the old settings with the new ones and calls the listeners once for each key that changed, with the old and the new value. By then `settings.get()` gives the new one. A listener that throws does not keep the others from being called.

## Checks

- `electron/plugins/pluginSettings.test.ts`: changed, added and unchanged keys, a listener that throws, a listener taken away.
- `TestCtPluginSettingsReachThePlugin`: a real plugin on a running server, through the Go route and the Node route.
- `electron/plugins/channels.docs.test.ts`: the example from the docs connects again with a new token.

## Lesson

An event has to be raised where the value is written, not in one of the callers. When a value gets a second writer, look for the listeners of the first. And an example in the docs that a test runs finds what the API's own tests don't ask.

## Not covered

A plugin that does nothing but listen to its settings does not keep the plugin process running. If the process has gone to sleep, the plugin reads the new values when it starts again, and its listener is not called for the change.
