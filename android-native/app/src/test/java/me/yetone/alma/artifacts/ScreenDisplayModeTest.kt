package me.yetone.alma.artifacts

import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import java.io.File
import me.yetone.alma.support.L10n
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** Tests for display scaling modes (Fit / Fill / 1:1), shortcut platform
 *  presets (Auto / macOS / Windows / Linux · Omarchy), and the bottom local
 *  text input bar line/Enter splitting. Mirrors ScreenDisplayModeTests.swift. */
class ScreenDisplayModeTest {
    @Test
    fun scaleModeCycleAndContentSizes() {
        assertEquals(ScreenScaleMode.Fill, ScreenScaleMode.Fit.next())
        assertEquals(ScreenScaleMode.Original, ScreenScaleMode.Fill.next())
        assertEquals(ScreenScaleMode.Fit, ScreenScaleMode.Original.next())

        val room = Size(390f, 844f)
        val desktop = Size(1920f, 1080f)
        val aspect = 16f / 9f

        val fit = ScreenScaleMode.Fit.contentSize(aspect, room, desktop)
        assertEquals(390f, fit.width, 0.5f)
        assertEquals(390f / aspect, fit.height, 0.5f)

        val fill = ScreenScaleMode.Fill.contentSize(aspect, room, desktop)
        assertEquals(844f, fill.height, 0.5f)
        assertEquals(844f * aspect, fill.width, 0.5f)
        assertTrue(fill.width > room.width)

        val oneToOne = ScreenScaleMode.Original.contentSize(aspect, room, desktop)
        assertEquals(1920f, oneToOne.width, 0.5f)
        assertEquals(1080f, oneToOne.height, 0.5f)

        val fallback = ScreenScaleMode.Original.contentSize(aspect, room, Size.Zero)
        assertEquals(fit.width, fallback.width, 0.5f)
        assertEquals(fit.height, fallback.height, 0.5f)

        val landscapeRoom = Size(844f, 390f)
        val fillTall = ScreenScaleMode.Fill.contentSize(4f / 3f, landscapeRoom, Size(1600f, 1200f))
        assertEquals(844f, fillTall.width, 0.5f)
        assertEquals(844f / (4f / 3f), fillTall.height, 0.5f)
        assertTrue(fillTall.height > landscapeRoom.height)
    }

    @Test
    fun defaultZoomCentersOverflowingModesAndPreservesTouchAlignment() {
        val room = Size(390f, 844f)
        val desktop = Size(1920f, 1080f)
        val aspect = desktop.width / desktop.height

        for (mode in ScreenScaleMode.entries) {
            val fit = screenStageContentSize(aspect, room, mode, desktop)
            val viewport = Size(minOf(room.width, fit.width), minOf(room.height, fit.height))
            val zoom = ScreenScaleMode.defaultZoom(fit, viewport)
            assertEquals(1f, zoom.scale, 0.0001f)

            when (mode) {
                ScreenScaleMode.Fit -> assertEquals(Offset.Zero, zoom.offset)
                ScreenScaleMode.Fill -> {
                    assertEquals(room.width, viewport.width, 0.5f)
                    assertEquals(room.height, viewport.height, 0.5f)
                    assertTrue(zoom.offset.x < 0f)
                    assertEquals(0f, zoom.offset.y, 0.5f)
                }
                ScreenScaleMode.Original -> {
                    assertEquals(room.width, viewport.width, 0.5f)
                    assertEquals(room.height, viewport.height, 0.5f)
                    assertEquals((room.width - desktop.width) / 2f, zoom.offset.x, 0.5f)
                    assertEquals((room.height - desktop.height) / 2f, zoom.offset.y, 0.5f)
                }
            }

            // Viewport center maps accurately to desktop center in every mode.
            val centerBox = Offset(viewport.width / 2f, viewport.height / 2f)
            val page = PageTouchSurface.pagePoint(centerBox, viewport, fit, desktop, zoom, perAxis = true)
            assertEquals("$mode x", desktop.width / 2f, page.x, 1.5f)
            assertEquals("$mode y", desktop.height / 2f, page.y, 1.5f)

            // Cursor at desktop center also draws at viewport center.
            val spot = screenCursorSpot(Offset(desktop.width / 2f, desktop.height / 2f), desktop, fit, zoom)
            assertEquals("$mode cursor x", viewport.width / 2f, spot.x, 1.5f)
            assertEquals("$mode cursor y", viewport.height / 2f, spot.y, 1.5f)
        }
    }

    @Test
    fun shortcutPresetResolution() {
        assertEquals(
            ScreenShortcutPlatform.Linux,
            ScreenShortcutPreset.Auto.resolve("linux", "omarchy", null, hasWorkspaces = true, typeToUnlock = true),
        )
        assertEquals(
            ScreenShortcutPlatform.Windows,
            ScreenShortcutPreset.Auto.resolve("windows", null, "windows", hasWorkspaces = false, typeToUnlock = false),
        )
        assertEquals(
            ScreenShortcutPlatform.Mac,
            ScreenShortcutPreset.Auto.resolve("darwin", null, "mac", hasWorkspaces = false, typeToUnlock = false),
        )

        // Legacy server fallbacks.
        assertEquals(
            ScreenShortcutPlatform.Linux,
            ScreenShortcutPreset.Auto.resolve(null, "hyprland", null, hasWorkspaces = false, typeToUnlock = false),
        )
        assertEquals(
            ScreenShortcutPlatform.Windows,
            ScreenShortcutPreset.Auto.resolve(null, null, "windows", hasWorkspaces = false, typeToUnlock = false),
        )
        assertEquals(
            ScreenShortcutPlatform.Linux,
            ScreenShortcutPreset.Auto.resolve(null, null, null, hasWorkspaces = true, typeToUnlock = false),
        )
        assertEquals(
            ScreenShortcutPlatform.Linux,
            ScreenShortcutPreset.Auto.resolve(null, null, null, hasWorkspaces = false, typeToUnlock = true),
        )
        assertEquals(
            ScreenShortcutPlatform.Mac,
            ScreenShortcutPreset.Auto.resolve(null, null, null, hasWorkspaces = false, typeToUnlock = false),
        )

        // Manual overrides ignore host platform.
        assertEquals(
            ScreenShortcutPlatform.Linux,
            ScreenShortcutPreset.Linux.resolve("darwin", null, "mac", hasWorkspaces = false, typeToUnlock = false),
        )
        assertEquals(
            ScreenShortcutPlatform.Mac,
            ScreenShortcutPreset.Mac.resolve("linux", "omarchy", null, hasWorkspaces = true, typeToUnlock = true),
        )
        assertEquals(
            ScreenShortcutPlatform.Windows,
            ScreenShortcutPreset.Windows.resolve("linux", "hyprland", null, hasWorkspaces = true, typeToUnlock = false),
        )
    }

    @Test
    fun linuxOmarchyQuickKeysAndMoreShortcuts() {
        val linuxOther = ScreenQuickKeys.groups(ScreenQuickContext.Other, ScreenShortcutPlatform.Linux).flatten().map { it.key }
        assertTrue(linuxOther.contains("super+space"))
        assertTrue(linuxOther.contains("super+return"))
        assertTrue(linuxOther.contains("super+w"))
        assertTrue(linuxOther.contains("super+f"))
        assertTrue(linuxOther.contains("super+t"))
        assertTrue(linuxOther.contains("super+tab"))
        assertTrue(linuxOther.contains("ctrl+shift+c"))
        assertTrue(linuxOther.contains("ctrl+shift+v"))

        val linuxBrowser = ScreenQuickKeys.groups(ScreenQuickContext.Browser, ScreenShortcutPlatform.Linux).flatten().map { it.key }
        assertEquals(listOf("alt+left", "alt+right"), linuxBrowser.take(2))
        assertTrue(linuxBrowser.contains("super+w"))

        val moreLinux = screenMoreShortcuts(ScreenShortcutPlatform.Linux).map { it.key }
        assertTrue(moreLinux.contains("super+space"))
        assertTrue(moreLinux.contains("super+return"))
        assertTrue(moreLinux.contains("super+1"))
        assertTrue(moreLinux.contains("super+escape"))
        assertTrue(moreLinux.contains("ctrl+alt+l"))

        val moreWin = screenMoreShortcuts(ScreenShortcutPlatform.Windows).map { it.key }
        assertTrue(moreWin.contains("alt+f4"))
        assertTrue(moreWin.contains("super+tab"))
        assertTrue(moreWin.contains("ctrl+y"))

        val moreMac = screenMoreShortcuts(ScreenShortcutPlatform.Mac).map { it.key }
        assertTrue(moreMac.contains("cmd+space"))
        assertTrue(moreMac.contains("cmd+q"))

        assertEquals("super+shift+tab", RemoteKeyMap.join("super+tab", setOf(ScreenModifier.Shift)))
    }

    @Test
    fun localInputActionsSplitLinesAndOptionalEnter() {
        assertEquals(emptyList<ScreenLocalInput.Action>(), ScreenLocalInput.actions("", pressEnter = false))
        assertEquals(emptyList<ScreenLocalInput.Action>(), ScreenLocalInput.actions("", pressEnter = true))

        assertEquals(
            listOf(ScreenLocalInput.Action.Text("你好，世界")),
            ScreenLocalInput.actions("你好，世界", pressEnter = false),
        )
        assertEquals(
            listOf(ScreenLocalInput.Action.Text("ls -la"), ScreenLocalInput.Action.Enter),
            ScreenLocalInput.actions("ls -la", pressEnter = true),
        )
        assertEquals(
            listOf(
                ScreenLocalInput.Action.Text("第一行"),
                ScreenLocalInput.Action.Enter,
                ScreenLocalInput.Action.Text("第二行"),
                ScreenLocalInput.Action.Enter,
                ScreenLocalInput.Action.Enter,
                ScreenLocalInput.Action.Text("第三行"),
                ScreenLocalInput.Action.Enter,
            ),
            ScreenLocalInput.actions("第一行\r\n第二行\r\n\n第三行", pressEnter = true),
        )
        assertEquals(
            listOf(
                ScreenLocalInput.Action.Text("a"),
                ScreenLocalInput.Action.Enter,
                ScreenLocalInput.Action.Text("b"),
            ),
            ScreenLocalInput.actions("a\rb", pressEnter = false),
        )
    }

    @Test
    fun zhHansTranslationsPresentForNewStrings() {
        val table = L10n.Table().apply {
            load(File("src/main/assets/l10n/zh-Hans.strings").readText())
        }
        for (key in listOf(
            "Display Mode",
            "Fit",
            "Fill",
            "Shortcuts",
            "Local Input",
            "Hide Local Input",
            "Close Local Input",
            "Type text to send…",
            "Send + Enter: On",
            "Send + Enter: Off",
            "Launcher",
            "Fullscreen",
            "Toggle Float",
            "Previous Workspace",
            "Next Workspace",
            "Terminal Copy",
            "Terminal Paste",
            "Task View",
        )) {
            assertNotNull("missing zh-Hans translation for $key", table.lookup(key))
        }
    }

    /** HD and Native ask the Mac to stay sharp on a slow link, whichever
     *  menu they were picked in; the others follow the link. */
    @Test
    fun hdAndNativeAreHeld() {
        for (q in ScreenQuality.entries) {
            val held = q == ScreenQuality.Hd || q == ScreenQuality.Native
            assertEquals(q.raw, held, q.json["hold"]?.bool ?: false)
            assertEquals(q.raw, q.maxShort, q.json["maxShort"]?.int)
        }
    }
}
