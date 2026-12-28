package me.yetone.alma.networking

import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File

/** The computer's Alma update as /api/update/status reports it. */
class DesktopUpdateTest {
    @Test fun readsTheComputersUpdate() {
        val u = DesktopUpdate.from(JsonValue.parse("""{"name":"Alma","version":"0.4.1","autoUpdateStatus":{"status":"update-downloaded","version":"0.4.2"}}"""))
        assertEquals("0.4.1", u.current)
        assertEquals("0.4.2", u.version)
        assertTrue(u.ready)
        assertTrue(u.needsAttention)
    }

    @Test fun downloadingCarriesItsPercent() {
        val u = DesktopUpdate.from(JsonValue.parse("""{"version":"0.4.1","autoUpdateStatus":{"status":"downloading","version":"0.4.2","percent":42.5}}"""))
        assertTrue(u.downloading)
        assertEquals(42.5, u.percent!!, 0.0)
        assertFalse(u.needsAttention)
    }

    @Test fun anOlderServerSaysNothing() {
        val u = DesktopUpdate.from(JsonValue.parse("""{"version":"0.4.1"}"""))
        assertEquals("idle", u.status)
        assertFalse(u.needsAttention)
    }

    @Test fun aRestartIsOverOnceTheComputerIsBack() {
        val r = me.yetone.alma.settings.DesktopRestart("0.4.1", java.time.Instant.now())
        // Not gone yet: the old version, the update still waiting.
        assertFalse(r.isOver(DesktopUpdate.from(JsonValue.parse("""{"version":"0.4.1","autoUpdateStatus":{"status":"update-downloaded","version":"0.4.2"}}"""))))
        // Back on the new version.
        assertTrue(r.isOver(DesktopUpdate.from(JsonValue.parse("""{"version":"0.4.2","autoUpdateStatus":{"status":"update-not-available"}}"""))))
        // Back on the old one, the update gone: it didn't take, but it is over.
        assertTrue(r.isOver(DesktopUpdate.from(JsonValue.parse("""{"version":"0.4.1","autoUpdateStatus":{"status":"idle"}}"""))))
    }

    // A standalone alma-server's updater (headless/self-update.ts) answers
    // the same shape; Check for Updates shows wherever the computer says it
    // has an updater, and never for one that hasn't.
    @Test fun checkForUpdatesShowsOnlyWithAnUpdater() {
        fun of(status: String) = DesktopUpdate.from(JsonValue.parse("""{"version":"0.4.1","autoUpdateSupported":true,"autoUpdateStatus":{"status":"$status"}}"""))
        assertTrue(of("idle").canCheck)
        assertTrue(of("update-not-available").canCheck)
        assertTrue(of("update-not-available").upToDate)
        assertTrue(of("error").canCheck)
        assertTrue(of("checking").checking)
        assertFalse(of("update-available").canCheck)
        assertFalse(of("downloading").canCheck)
        assertFalse(of("update-downloaded").canCheck)
        // The server's old answer without an updater, and the Go server's idle one.
        val old = DesktopUpdate.from(JsonValue.parse("""{"name":"Alma","version":"0.4.1","platform":"linux","status":"idle","autoDownload":false}"""))
        assertFalse(old.supported)
        assertFalse(old.canCheck)
        assertFalse(DesktopUpdate.from(JsonValue.parse("""{"version":"0.4.1","autoUpdateSupported":false,"autoUpdateStatus":{"status":"unsupported"}}""")).canCheck)
    }

    @Test fun theNoteIsTranslated() {
        val t = L10n.Table().apply {
            for (f in listOf("zh-Hans.strings", "zh-Hans.android.strings")) load(File("src/main/assets/l10n/$f").readText())
        }
        assertEquals("Alma 0.4.2 已就绪", t.lookup("Alma 0.4.2 is ready"))
        assertEquals("重启电脑上的 Alma 以完成更新？", t.lookup("Restart Alma on the computer to update?"))
        assertEquals("检查更新", t.lookup("Check for Updates"))
        assertEquals("已是最新版本", t.lookup("Up to Date"))
        assertEquals("在你的电脑上", t.lookup("On your computer"))
    }

    @Test fun theNoteNamesTheComputer() {
        assertEquals("On HQ", me.yetone.alma.settings.desktopUpdateWhere("HQ", lang = "en"))
        assertEquals("在 HQ 上", me.yetone.alma.settings.desktopUpdateWhere("HQ", lang = "zh"))
        assertEquals("HQ에서", me.yetone.alma.settings.desktopUpdateWhere("HQ", lang = "ko"))
        assertEquals("On your computer", me.yetone.alma.settings.desktopUpdateWhere(null, lang = "en"))
        assertEquals("On your computer", me.yetone.alma.settings.desktopUpdateWhere(" ", lang = "zh"))
    }
}
