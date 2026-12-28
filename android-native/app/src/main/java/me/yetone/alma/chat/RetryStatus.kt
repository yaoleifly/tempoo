package me.yetone.alma.chat

import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n
import kotlin.math.ceil

/**
 * Live upstream retry status emitted on `generation_retry` while the server
 * backs off or retries a failed LLM request (HTTP 499, 500, 502, 503, 504,
 * 429, connection drop, stream timeout, empty stream).
 * Port of Chat/RetryStatus.swift.
 */
data class RetryStatus(
    val attempt: Int,
    val maxAttempts: Int,
    val statusCode: Int?,
    val message: String?,
    val retryAtMs: Long,
    /** The model the turn moves on to (`provider:model`), when its own failed for good. */
    val model: String? = null,
) {
    sealed interface Parsed {
        data class Set(val status: RetryStatus) : Parsed
        data object Clear : Parsed
    }

    /**
     * Whether the notice stays when the turn starts again with [started]: the backup model it names
     * is at work now, and nothing else says so before its first words.
     */
    fun staysWhenStarting(started: String?): Boolean = model != null && model == started

    fun remainingSeconds(nowMs: Long = System.currentTimeMillis()): Int {
        val diffMs = retryAtMs - nowMs
        if (diffMs <= 0L) return 0
        return maxOf(1, ceil(diffMs / 1000.0).toInt())
    }

    fun formattedLabel(
        nowMs: Long = System.currentTimeMillis(),
        translate: (String) -> String = L10n::tr,
    ): String {
        if (model != null) {
            val reason = conciseDetail(statusCode, message)
                ?: statusCode?.let { "HTTP $it" }
                ?: translate("Upstream error")
            return translate("$reason · switching to ${model.substringAfter(':')}…")
        }
        val sec = remainingSeconds(nowMs)
        val att = maxOf(1, attempt)
        val maxAtt = maxOf(att, maxAttempts)
        val code = statusCode
        if (code != null && code > 0) {
            val base = translate(
                if (sec > 0) "Upstream error ($code) · retrying in ${sec}s ($att/$maxAtt)…"
                else "Upstream error ($code) · retrying ($att/$maxAtt)…",
            )
            val detail = conciseDetail(code, message)
            return if (detail != null) "$base · $detail" else base
        }
        val reason = conciseDetail(null, message) ?: translate("Upstream error")
        return translate(
            if (sec > 0) "$reason · retrying in ${sec}s ($att/$maxAtt)…"
            else "$reason · retrying ($att/$maxAtt)…",
        )
    }

    companion object {
        private const val DETAIL_MAX_CHARS = 48

        private val genericHttpTexts = mapOf(
            408 to "request timeout",
            409 to "conflict",
            429 to "too many requests",
            499 to "client closed request",
            500 to "internal server error",
            502 to "bad gateway",
            503 to "service unavailable",
            504 to "gateway timeout",
            529 to "overloaded",
        )

        private val whitespaceRe = Regex("\\s+")

        fun parse(data: JsonValue, nowMs: Long = System.currentTimeMillis()): Parsed? {
            if (data["clear"]?.bool == true) return Parsed.Clear
            val attempt = maxOf(1, data["attempt"]?.int ?: 1)
            val maxAttempts = maxOf(attempt, data["maxAttempts"]?.int ?: attempt)
            val code = data["statusCode"]?.int?.takeIf { it > 0 }
            val msg = data["message"]?.string?.trim()?.takeIf { it.isNotEmpty() }
            val retryInMs = data["retryInMs"]?.double?.toLong() ?: data["retryInMs"]?.int?.toLong()
            val retryAtMsRaw = data["retryAtMs"]?.double?.toLong() ?: data["retryAtMs"]?.int?.toLong()
            val retryAtMs = when {
                retryInMs != null && retryInMs > 0L -> nowMs + retryInMs
                retryAtMsRaw != null && retryAtMsRaw > 0L -> retryAtMsRaw
                else -> nowMs
            }
            return Parsed.Set(
                RetryStatus(
                    attempt = attempt,
                    maxAttempts = maxAttempts,
                    statusCode = code,
                    message = msg,
                    retryAtMs = retryAtMs,
                    model = data["model"]?.string?.takeIf { it.isNotEmpty() },
                ),
            )
        }

        fun conciseDetail(statusCode: Int?, raw: String?): String? {
            if (raw.isNullOrBlank()) return null
            val collapsed = raw.trim().replace(whitespaceRe, " ")
            if (collapsed.isEmpty()) return null
            if (statusCode != null && statusCode > 0) {
                val low = collapsed.lowercase()
                val cs = statusCode.toString()
                if (low == cs || low == "http $cs" || low == "status $cs") return null
                val std = genericHttpTexts[statusCode]
                if (std != null && (low == std || low == "$cs $std" || low == "http $cs $std")) return null
            }
            if (collapsed.length > DETAIL_MAX_CHARS) {
                return collapsed.take(DETAIL_MAX_CHARS - 1).trimEnd() + "…"
            }
            return collapsed
        }

        fun hasOutputToClear(parts: List<Part>): Boolean = parts.any { p ->
            when (p.kind) {
                PartKind.Text, PartKind.Reasoning -> p.text.isNotBlank()
                PartKind.Tool, PartKind.File -> true
                PartKind.StepStart, is PartKind.Other -> false
            }
        }
    }
}
