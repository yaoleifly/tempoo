// UIKit's three feedback generators, mapped onto Android's haptic
// primitives so a selection tick, an impact and a success/failure buzz feel
// like their iOS counterparts.

package me.yetone.alma.support

import android.annotation.SuppressLint
import android.content.Context
import android.os.Build
import android.os.VibrationEffect
import android.os.Vibrator
import android.os.VibratorManager

object Haptics {
    enum class Impact { Light, Medium, Heavy, Soft, Rigid }
    enum class Notify { Success, Warning, Error }

    internal sealed interface Cue {
        data class Primitive(val id: Int, val scale: Float) : Cue
        data class Predefined(val effectId: Int) : Cue
        data class OneShot(val durationMs: Long, val amplitude: Int) : Cue
        data class Waveform(val timings: LongArray, val amplitudes: IntArray) : Cue {
            override fun equals(other: Any?): Boolean =
                other is Waveform && timings.contentEquals(other.timings) && amplitudes.contentEquals(other.amplitudes)

            override fun hashCode(): Int = 31 * timings.contentHashCode() + amplitudes.contentHashCode()
        }
    }

    private val vibrator: Vibrator? by lazy {
        val c = Platform.context
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            (c.getSystemService(Context.VIBRATOR_MANAGER_SERVICE) as? VibratorManager)?.defaultVibrator
        } else {
            @Suppress("DEPRECATION")
            c.getSystemService(Context.VIBRATOR_SERVICE) as? Vibrator
        }
    }

    @SuppressLint("InlinedApi")
    internal fun planSelection(sdk: Int, supportsPrimitive: (Int) -> Boolean): Cue = when {
        sdk >= Build.VERSION_CODES.R && supportsPrimitive(VibrationEffect.Composition.PRIMITIVE_TICK) ->
            Cue.Primitive(VibrationEffect.Composition.PRIMITIVE_TICK, 0.6f)
        sdk >= Build.VERSION_CODES.Q ->
            Cue.Predefined(VibrationEffect.EFFECT_TICK)
        else ->
            Cue.OneShot(10L, 60)
    }

    @SuppressLint("InlinedApi")
    internal fun planImpact(style: Impact, sdk: Int, supportsPrimitive: (Int) -> Boolean): Cue {
        if (sdk >= Build.VERSION_CODES.R) {
            val (id, scale) = when (style) {
                Impact.Light -> VibrationEffect.Composition.PRIMITIVE_TICK to 0.8f
                Impact.Soft -> VibrationEffect.Composition.PRIMITIVE_LOW_TICK to 1f
                Impact.Medium -> VibrationEffect.Composition.PRIMITIVE_CLICK to 0.7f
                Impact.Rigid -> VibrationEffect.Composition.PRIMITIVE_CLICK to 1f
                Impact.Heavy -> VibrationEffect.Composition.PRIMITIVE_THUD to 1f
            }
            if (supportsPrimitive(id)) return Cue.Primitive(id, scale)
        }
        if (sdk >= Build.VERSION_CODES.Q) {
            return Cue.Predefined(if (style == Impact.Heavy) VibrationEffect.EFFECT_HEAVY_CLICK else VibrationEffect.EFFECT_CLICK)
        }
        return when (style) {
            Impact.Light -> Cue.OneShot(10L, 80)
            Impact.Soft -> Cue.OneShot(12L, 70)
            Impact.Medium -> Cue.OneShot(15L, 140)
            Impact.Rigid -> Cue.OneShot(12L, 200)
            Impact.Heavy -> Cue.OneShot(22L, 255)
        }
    }

    @SuppressLint("InlinedApi")
    internal fun planNotify(type: Notify, sdk: Int): Cue = when (type) {
        Notify.Success -> if (sdk >= Build.VERSION_CODES.Q) {
            Cue.Predefined(VibrationEffect.EFFECT_DOUBLE_CLICK)
        } else {
            Cue.Waveform(longArrayOf(0, 15, 45, 20), intArrayOf(0, 160, 0, 220))
        }
        Notify.Warning -> Cue.Waveform(longArrayOf(0, 20, 80, 30), intArrayOf(0, 120, 0, 180))
        Notify.Error -> Cue.Waveform(longArrayOf(0, 25, 60, 25, 60, 40), intArrayOf(0, 200, 0, 200, 0, 255))
    }

    private fun play(v: Vibrator, cue: Cue) {
        if (!v.hasVibrator()) return
        val effect = when (cue) {
            is Cue.Primitive -> if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                VibrationEffect.startComposition().addPrimitive(cue.id, cue.scale).compose()
            } else {
                return
            }
            is Cue.Predefined -> if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                VibrationEffect.createPredefined(cue.effectId)
            } else {
                return
            }
            is Cue.OneShot -> VibrationEffect.createOneShot(
                cue.durationMs,
                if (v.hasAmplitudeControl()) cue.amplitude else VibrationEffect.DEFAULT_AMPLITUDE,
            )
            is Cue.Waveform -> if (v.hasAmplitudeControl()) {
                VibrationEffect.createWaveform(cue.timings, cue.amplitudes, -1)
            } else {
                VibrationEffect.createWaveform(cue.timings, -1)
            }
        }
        v.vibrate(effect)
    }

    fun selection() {
        val v = vibrator ?: return
        val cue = planSelection(Build.VERSION.SDK_INT) { id ->
            Build.VERSION.SDK_INT >= Build.VERSION_CODES.R && v.areAllPrimitivesSupported(id)
        }
        play(v, cue)
    }

    fun impact(style: Impact = Impact.Medium) {
        val v = vibrator ?: return
        val cue = planImpact(style, Build.VERSION.SDK_INT) { id ->
            Build.VERSION.SDK_INT >= Build.VERSION_CODES.R && v.areAllPrimitivesSupported(id)
        }
        play(v, cue)
    }

    fun notify(type: Notify) {
        val v = vibrator ?: return
        play(v, planNotify(type, Build.VERSION.SDK_INT))
    }
}
