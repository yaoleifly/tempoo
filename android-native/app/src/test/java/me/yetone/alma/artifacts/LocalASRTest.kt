package me.yetone.alma.artifacts

import me.yetone.alma.settings.DictationEngine
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/** What the on-device engines do to the words they hear (iOS LocalASRTests). */
class LocalASRTest {
    private fun lc(s: String) = OfflineASR.lowercasingShouts(s)

    @Test fun fireRedCapitalsAreLowerCasedButAcronymsKept() {
        assertEquals("昨天是 monday today is礼拜二", lc("昨天是 MONDAY TODAY IS礼拜二"))
        assertEquals("讨论一下 PR的事情", lc("讨论一下 PR的事情"))
        assertEquals("spelled-out letters stay", "加了 E S是一般现在时", lc("加了 E S是一般现在时"))
        assertEquals("mixed case is left alone", "用 iPhone 打开 API", lc("用 iPhone 打开 API"))
        assertEquals("the day after tomorrow是星期三", lc("THE DAY AFTER TOMORROW是星期三"))
        assertEquals("a short word alone may be an acronym", "看 DAY 一下", lc("看 DAY 一下"))
        assertEquals("", lc(""))
    }

    @Test fun everyOnDeviceEngineNamesItsModels() {
        assertEquals(listOf(ASRModel.paraformer, ASRModel.punctuation), DictationEngine.Streaming.models)
        assertEquals(listOf(ASRModel.fireRed, ASRModel.punctuation), DictationEngine.FireRed.models)
        assertEquals(listOf(ASRModel.senseVoice), DictationEngine.SenseVoice.models)
        assertTrue(DictationEngine.System.models.isEmpty())
        assertTrue(DictationEngine.Computer.models.isEmpty())
        assertEquals("existing downloads stay where they are", "SenseVoice/int8-2024-07-17", ASRModel.senseVoice.folder)
    }

    @Test fun stretchesJoinBySpaceOnlyBetweenSpacedLanguages() {
        assertEquals("hello world", joinStretches("hello", "world"))
        assertEquals("你好世界", joinStretches("你好", "世界"))
        assertEquals("b", joinStretches("", "b"))
    }
}
