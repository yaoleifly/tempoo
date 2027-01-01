package me.yetone.alma.app

import android.content.pm.PackageManager
import me.yetone.alma.support.L10n
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File

private class FakeAppIconBackend(
    initial: Map<String, Int> = emptyMap(),
) : AppIconComponentBackend {
    data class Call(val className: String, val newState: Int, val flags: Int)

    private val states = initial.toMutableMap()
    val calls = mutableListOf<Call>()

    override fun getEnabledSetting(className: String): Int =
        states[className] ?: PackageManager.COMPONENT_ENABLED_STATE_DEFAULT

    override fun setEnabledSetting(className: String, newState: Int, flags: Int) {
        calls += Call(className, newState, flags)
        states[className] = newState
    }
}

class AppIconManagerTest {
    @Test fun fromKeyMapsKnownAndFallsBackToDefault() {
        assertEquals(AppIconChoice.Default, AppIconChoice.fromKey("default"))
        assertEquals(AppIconChoice.Alt1, AppIconChoice.fromKey("alt1"))
        assertEquals(AppIconChoice.Dark, AppIconChoice.fromKey("dark"))
        assertEquals(AppIconChoice.Default, AppIconChoice.fromKey(null))
        assertEquals(AppIconChoice.Default, AppIconChoice.fromKey("unknown"))
    }

    @Test fun freshInstallResolvesDefaultAndApplyingDefaultIsNoOp() {
        val backend = FakeAppIconBackend()
        val controller = AppIconController(backend)

        assertEquals(AppIconChoice.Default, controller.activeChoice())
        assertTrue(controller.isEffectivelyEnabled(AppIconChoice.Default))
        assertFalse(controller.isEffectivelyEnabled(AppIconChoice.Alt1))
        assertFalse(controller.isEffectivelyEnabled(AppIconChoice.Dark))

        assertFalse(controller.apply(AppIconChoice.Default))
        assertTrue(backend.calls.isEmpty())
    }

    @Test fun applyEnablesTargetBeforeDisablingOthers() {
        val backend = FakeAppIconBackend()
        val controller = AppIconController(backend)

        assertTrue(controller.apply(AppIconChoice.Alt1))
        assertEquals(AppIconChoice.Alt1, controller.activeChoice())
        assertEquals(
            listOf(
                FakeAppIconBackend.Call(
                    AppIconChoice.Alt1.aliasClassName,
                    PackageManager.COMPONENT_ENABLED_STATE_ENABLED,
                    PackageManager.DONT_KILL_APP,
                ),
                FakeAppIconBackend.Call(
                    AppIconChoice.Default.aliasClassName,
                    PackageManager.COMPONENT_ENABLED_STATE_DISABLED,
                    PackageManager.DONT_KILL_APP,
                ),
            ),
            backend.calls,
        )
        assertTrue(controller.isEffectivelyEnabled(AppIconChoice.Alt1))
        assertFalse(controller.isEffectivelyEnabled(AppIconChoice.Default))
        assertFalse(controller.isEffectivelyEnabled(AppIconChoice.Dark))

        // Re-applying the already-active choice is a clean no-op.
        backend.calls.clear()
        assertFalse(controller.apply(AppIconChoice.Alt1))
        assertTrue(backend.calls.isEmpty())
    }

    @Test fun roundTripThroughDarkAndBackToDefault() {
        val backend = FakeAppIconBackend()
        val controller = AppIconController(backend)

        assertTrue(controller.apply(AppIconChoice.Alt1))
        assertEquals(AppIconChoice.Alt1, controller.activeChoice())

        backend.calls.clear()
        assertTrue(controller.apply(AppIconChoice.Dark))
        assertEquals(AppIconChoice.Dark, controller.activeChoice())
        assertEquals(AppIconChoice.Dark.aliasClassName, backend.calls.first().className)
        assertEquals(PackageManager.COMPONENT_ENABLED_STATE_ENABLED, backend.calls.first().newState)

        backend.calls.clear()
        assertTrue(controller.apply(AppIconChoice.Default))
        assertEquals(AppIconChoice.Default, controller.activeChoice())
        assertEquals(AppIconChoice.Default.aliasClassName, backend.calls.first().className)
        assertEquals(PackageManager.COMPONENT_ENABLED_STATE_ENABLED, backend.calls.first().newState)
        assertTrue(controller.isEffectivelyEnabled(AppIconChoice.Default))
        assertFalse(controller.isEffectivelyEnabled(AppIconChoice.Alt1))
        assertFalse(controller.isEffectivelyEnabled(AppIconChoice.Dark))
    }

    @Test fun interruptedSwitchPrefersExplicitlyEnabledAliasAndCleansUp() {
        val backend = FakeAppIconBackend(
            mapOf(
                AppIconChoice.Default.aliasClassName to PackageManager.COMPONENT_ENABLED_STATE_DEFAULT,
                AppIconChoice.Alt1.aliasClassName to PackageManager.COMPONENT_ENABLED_STATE_ENABLED,
            ),
        )
        val controller = AppIconController(backend)

        assertEquals(AppIconChoice.Alt1, controller.activeChoice())
        assertTrue(controller.apply(AppIconChoice.Alt1))
        assertFalse(controller.isEffectivelyEnabled(AppIconChoice.Default))
        assertTrue(controller.isEffectivelyEnabled(AppIconChoice.Alt1))
        assertFalse(controller.isEffectivelyEnabled(AppIconChoice.Dark))
    }

    @Test fun manifestDeclaresAlwaysEnabledActivityAndMatchingAliases() {
        val manifest = File("src/main/AndroidManifest.xml").readText()
        val activityBlock = Regex("""<activity\b[\s\S]*?</activity>""").find(manifest)?.value
        assertNotNull("Expected AlmaActivity block in AndroidManifest.xml", activityBlock)
        assertTrue(activityBlock!!.contains("""android:name=".app.AlmaActivity""""))
        assertFalse(
            "AlmaActivity must stay free of CATEGORY_LAUNCHER so aliases own the launcher entry",
            activityBlock.contains("android.intent.category.LAUNCHER"),
        )

        val aliasBlocks = Regex("""<activity-alias\b[\s\S]*?</activity-alias>""").findAll(manifest).map { it.value }.toList()
        assertEquals(AppIconChoice.entries.size, aliasBlocks.size)

        for (choice in AppIconChoice.entries) {
            val shortName = choice.aliasClassName.removePrefix("me.yetone.alma")
            val block = aliasBlocks.firstOrNull { it.contains("""android:name="$shortName"""") }
            assertNotNull("Missing <activity-alias> for $shortName", block)
            assertTrue(block!!.contains("""android:targetActivity=".app.AlmaActivity""""))
            assertTrue(block.contains("""android:enabled="${choice.defaultEnabled}""""))
            assertTrue(block.contains("android.intent.action.MAIN"))
            assertTrue(block.contains("android.intent.category.LAUNCHER"))
            assertTrue(block.contains("""android:resource="@xml/shortcuts""""))
        }

        val shortcuts = File("src/main/res/xml/shortcuts.xml").readText()
        assertTrue(shortcuts.contains("""android:targetClass="me.yetone.alma.app.AlmaActivity""""))
        assertFalse(shortcuts.contains("""android:targetClass="me.yetone.alma.app.MainActivity""""))
    }

    @Test fun l10nCoversAllAppIconCopy() {
        val table = L10n.Table().apply {
            for (f in listOf("zh-Hans.strings", "zh-Hans.android.strings")) {
                load(File("src/main/assets/l10n/$f").readText())
            }
        }
        val required = buildList {
            add("App icon")
            add("Couldn't change app icon")
            add("Changes Alma's icon on your Home Screen and in the app. Your launcher may take a moment to update.")
            for (choice in AppIconChoice.entries) {
                add(choice.title)
                add(choice.subtitle)
            }
        }
        for (phrase in required) {
            assertNotNull("Missing zh-Hans translation for: $phrase", table.lookup(phrase))
        }
    }
}
