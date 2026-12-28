package me.yetone.alma.support

import android.os.Build
import android.os.VibrationEffect
import me.yetone.alma.support.Haptics.Cue
import me.yetone.alma.support.Haptics.Impact
import me.yetone.alma.support.Haptics.Notify
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

// GitHub #258: VibrationEffect.createPredefined was added in API 29 (Android 10),
// so Android 9 (API 28) crashed with NoSuchMethodError on button taps.
class HapticsTest {
    @Test fun android9NeverPlansApi29OrNewerCues() {
        var queriedPrimitives = false
        val selection = Haptics.planSelection(Build.VERSION_CODES.P) {
            queriedPrimitives = true
            true
        }
        assertFalse(queriedPrimitives)
        assertTrue("selection on API 28 uses OneShot: $selection", selection is Cue.OneShot)
        val selShot = selection as Cue.OneShot
        assertTrue(selShot.durationMs > 0)
        assertTrue(selShot.amplitude in 1..255)

        for (style in Impact.entries) {
            val cue = Haptics.planImpact(style, Build.VERSION_CODES.P) {
                queriedPrimitives = true
                true
            }
            assertTrue("impact($style) on API 28 uses OneShot: $cue", cue is Cue.OneShot)
            val shot = cue as Cue.OneShot
            assertTrue(shot.durationMs > 0)
            assertTrue(shot.amplitude in 1..255)
        }
        assertFalse(queriedPrimitives)

        for (type in Notify.entries) {
            val cue = Haptics.planNotify(type, Build.VERSION_CODES.P)
            assertTrue("notify($type) on API 28 uses Waveform: $cue", cue is Cue.Waveform)
            val wave = cue as Cue.Waveform
            assertTrue(wave.timings.isNotEmpty())
            assertEquals(wave.timings.size, wave.amplitudes.size)
        }
    }

    @Test fun android10UsesPredefinedEffects() {
        assertEquals(
            Cue.Predefined(VibrationEffect.EFFECT_TICK),
            Haptics.planSelection(Build.VERSION_CODES.Q) { true },
        )
        assertEquals(
            Cue.Predefined(VibrationEffect.EFFECT_HEAVY_CLICK),
            Haptics.planImpact(Impact.Heavy, Build.VERSION_CODES.Q) { true },
        )
        for (style in listOf(Impact.Light, Impact.Soft, Impact.Medium, Impact.Rigid)) {
            assertEquals(
                Cue.Predefined(VibrationEffect.EFFECT_CLICK),
                Haptics.planImpact(style, Build.VERSION_CODES.Q) { true },
            )
        }
        assertEquals(
            Cue.Predefined(VibrationEffect.EFFECT_DOUBLE_CLICK),
            Haptics.planNotify(Notify.Success, Build.VERSION_CODES.Q),
        )
    }

    @Test fun android11UsesPrimitivesAndFallsBackToPredefinedWhenUnsupported() {
        assertEquals(
            Cue.Primitive(VibrationEffect.Composition.PRIMITIVE_TICK, 0.6f),
            Haptics.planSelection(Build.VERSION_CODES.R) { true },
        )
        assertEquals(
            Cue.Predefined(VibrationEffect.EFFECT_TICK),
            Haptics.planSelection(Build.VERSION_CODES.R) { false },
        )
        assertEquals(
            Cue.Primitive(VibrationEffect.Composition.PRIMITIVE_THUD, 1f),
            Haptics.planImpact(Impact.Heavy, Build.VERSION_CODES.R) { true },
        )
        assertEquals(
            Cue.Predefined(VibrationEffect.EFFECT_HEAVY_CLICK),
            Haptics.planImpact(Impact.Heavy, Build.VERSION_CODES.R) { false },
        )
    }
}
