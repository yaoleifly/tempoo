package me.yetone.alma.markdown

import me.yetone.alma.support.L10n
import me.yetone.alma.support.OrientationLock
import org.commonmark.ext.gfm.tables.TableBlock
import org.commonmark.node.Node
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File

class MarkdownTableFullscreenTest {
    private class FakeDriver(
        override var currentMask: OrientationLock.Mask = OrientationLock.Mask.AllButUpsideDown,
        override var turnsFreely: Boolean = false,
        override var isSideways: Boolean = false,
    ) : TableOrientationDriver {
        val allowed = mutableListOf<OrientationLock.Mask>()
        val pinned = mutableListOf<Pair<OrientationLock.Mask, OrientationLock.Mask>>()

        override fun allow(mask: OrientationLock.Mask) {
            currentMask = mask
            allowed += mask
            when (mask) {
                OrientationLock.Mask.Landscape,
                OrientationLock.Mask.LandscapeLeft,
                OrientationLock.Mask.LandscapeRight,
                -> isSideways = true
                OrientationLock.Mask.Portrait -> isSideways = false
                else -> Unit
            }
        }

        override fun pin(mask: OrientationLock.Mask, toward: OrientationLock.Mask) {
            currentMask = mask
            pinned += mask to toward
            when (toward) {
                OrientationLock.Mask.Landscape,
                OrientationLock.Mask.LandscapeLeft,
                OrientationLock.Mask.LandscapeRight,
                -> isSideways = true
                OrientationLock.Mask.Portrait -> isSideways = false
                else -> Unit
            }
        }
    }

    @After
    fun tearDown() {
        MarkdownTablePresenter.dismiss()
    }

    private fun firstTable(md: String): TableBlock {
        var found: TableBlock? = null
        fun walk(n: Node) {
            var c = n.firstChild
            while (c != null && found == null) {
                if (c is TableBlock) found = c else walk(c)
                c = c.next
            }
        }
        walk(MarkdownParse.parse(md))
        return checkNotNull(found) { "Expected a TableBlock in:\n$md" }
    }

    // MARK: - Extraction & Serialization

    @Test
    fun extractsRowsAndSerializesMarkdownAndTsv() {
        val md = """
            | 指标 | 状态 | 延迟 | 链接 |
            | :--- | :---: | ---: | --- |
            | API | **正常** | `12ms` | [文档](https://example.com) |
            | DB | ~~慢~~ | 48ms | a \| b |
        """.trimIndent()
        val table = firstTable(md)
        val rows = extractTableRows(table)
        assertEquals(3, rows.size)
        assertEquals(4, rows[0].size)

        val serialized = tableToMarkdown(rows)
        assertEquals(
            "| 指标 | 状态 | 延迟 | 链接 |\n" +
                "| :--- | :---: | ---: | --- |\n" +
                "| API | **正常** | `12ms` | [文档](https://example.com) |\n" +
                "| DB | ~~慢~~ | 48ms | a \\| b |",
            serialized,
        )

        // Round-tripped Markdown still parses as a valid 4x3 table.
        val reparsed = extractTableRows(firstTable(serialized))
        assertEquals(3, reparsed.size)
        assertEquals(4, reparsed[0].size)

        val tsv = tableToTsv(rows)
        assertEquals(
            "指标\t状态\t延迟\t链接\n" +
                "API\t正常\t12ms\t文档\n" +
                "DB\t慢\t48ms\ta | b",
            tsv,
        )
    }

    @Test
    fun handlesRaggedRowsInSerialization() {
        val md = """
            | A | B | C |
            | --- | --- | --- |
            | 1 |
            | 2 | 3 | 4 |
        """.trimIndent()
        val rows = extractTableRows(firstTable(md))
        assertEquals(
            "A\tB\tC\n1\t\t\n2\t3\t4",
            tableToTsv(rows),
        )
    }

    // MARK: - Orientation Lifecycle

    @Test
    fun phonePortraitEntersLandscapeAndRestoresPortraitOnExit() {
        val driver = FakeDriver(
            currentMask = OrientationLock.Mask.AllButUpsideDown,
            turnsFreely = false,
            isSideways = false,
        )
        val controller = TableFullscreenOrientationController(driver)

        controller.enter()
        assertTrue(controller.isActive)
        assertEquals(listOf(OrientationLock.Mask.Landscape), driver.allowed)
        assertTrue(driver.isSideways)

        // Duplicate enter is idempotent.
        controller.enter()
        assertEquals(listOf(OrientationLock.Mask.Landscape), driver.allowed)

        // Exiting while sideways actively turns back to portrait while restoring mask.
        controller.exit()
        assertFalse(controller.isActive)
        assertEquals(
            listOf(OrientationLock.Mask.AllButUpsideDown to OrientationLock.Mask.Portrait),
            driver.pinned,
        )
        assertEquals(OrientationLock.Mask.AllButUpsideDown, driver.currentMask)
        assertFalse(driver.isSideways)

        // Duplicate exit is idempotent.
        controller.exit()
        assertEquals(1, driver.pinned.size)
    }

    @Test
    fun phoneExitBeforeRotationSettlesRestoresWithoutForcingPortrait() {
        val driver = FakeDriver(
            currentMask = OrientationLock.Mask.AllButUpsideDown,
            turnsFreely = false,
            isSideways = false,
        )
        val controller = TableFullscreenOrientationController(driver)

        controller.enter()
        // Dismissed before Android finished rotating to landscape.
        driver.isSideways = false
        controller.exit()

        assertTrue(driver.pinned.isEmpty())
        assertEquals(
            listOf(OrientationLock.Mask.Landscape, OrientationLock.Mask.AllButUpsideDown),
            driver.allowed,
        )
    }

    @Test
    fun phoneAlreadyLandscapeDoesNotForcePortraitOnExit() {
        val driver = FakeDriver(
            currentMask = OrientationLock.Mask.AllButUpsideDown,
            turnsFreely = false,
            isSideways = true,
        )
        val controller = TableFullscreenOrientationController(driver)

        controller.enter()
        controller.exit()

        assertTrue(driver.pinned.isEmpty())
        assertEquals(
            listOf(OrientationLock.Mask.Landscape, OrientationLock.Mask.AllButUpsideDown),
            driver.allowed,
        )
        assertTrue(driver.isSideways)
    }

    @Test
    fun portraitLockedParentRestoresPortraitMaskOnExit() {
        val driver = FakeDriver(
            currentMask = OrientationLock.Mask.Portrait,
            turnsFreely = false,
            isSideways = false,
        )
        val controller = TableFullscreenOrientationController(driver)

        controller.enter()
        controller.exit()

        assertTrue(driver.pinned.isEmpty())
        assertEquals(
            listOf(OrientationLock.Mask.Landscape, OrientationLock.Mask.Portrait),
            driver.allowed,
        )
        assertFalse(driver.isSideways)
    }

    @Test
    fun tabletOrFoldableNeverForcesOrientation() {
        val driver = FakeDriver(
            currentMask = OrientationLock.Mask.AllButUpsideDown,
            turnsFreely = true,
            isSideways = false,
        )
        val controller = TableFullscreenOrientationController(driver)

        controller.enter()
        assertTrue(controller.isActive)
        assertTrue(driver.allowed.isEmpty())
        assertTrue(driver.pinned.isEmpty())

        controller.exit()
        assertFalse(controller.isActive)
        assertTrue(driver.allowed.isEmpty())
        assertTrue(driver.pinned.isEmpty())
    }

    // MARK: - Presenter & Localization

    @Test
    fun presenterStoresAndClearsActiveTable() {
        val table = firstTable("| K | V |\n|---|---|\n| a | 1 |\n| b | 2 |")
        assertNull(MarkdownTablePresenter.active)

        MarkdownTablePresenter.present(table, herdrComputer = "mac-mini")
        val item = MarkdownTablePresenter.active
        assertNotNull(item)
        assertEquals(2, item!!.columnCount)
        assertEquals(3, item.totalRowCount)
        assertEquals("mac-mini", item.herdrComputer)

        MarkdownTablePresenter.dismiss()
        assertNull(MarkdownTablePresenter.active)
    }

    /** Who gives way when a table needs more than there is (Discord: 许浩然). */
    @Test
    fun theWidestColumnsGiveWayFirst() {
        fun fit(room: Int, vararg widths: Int) = widths.also { fitTableColumns(it, room, 180) }.toList()
        assertEquals("it fits", listOf(80, 200), fit(360, 80, 200))
        assertEquals("all that is left", listOf(80, 280), fit(360, 80, 2000))
        assertEquals("the wide ones share", listOf(310, 80, 310), fit(700, 2000, 80, 900))
        assertEquals("one that fits its share keeps its own", listOf(100, 200, 400), fit(700, 100, 200, 5000))
        assertEquals("no narrower than words can be read in", listOf(180, 80, 180), fit(360, 2000, 80, 900))
        assertEquals("narrow enough: it scrolls", listOf(170, 170, 170), fit(360, 170, 170, 170))
        assertEquals("no room known", listOf(80, 2000), fit(0, 80, 2000))
    }

    @Test
    fun presenterIgnoresEmptyTableBlock() {
        MarkdownTablePresenter.present(TableBlock())
        assertNull(MarkdownTablePresenter.active)
    }

    @Test
    fun zhHansTranslationsPresentForTableFullscreenStrings() {
        val table = L10n.Table().apply {
            load(File("src/main/assets/l10n/zh-Hans.strings").readText())
        }
        assertEquals("表格", table.lookup("Table"))
        assertEquals("全屏查看表格", table.lookup("Expand table"))
        assertEquals("复制 Markdown", table.lookup("Copy Markdown"))
        assertEquals("复制 TSV", table.lookup("Copy TSV"))
    }
}
