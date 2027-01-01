// Port of src/lib/deltaAccumulator.ts (via Chat/DeltaAccumulator.swift):
// applies message_delta batches in seq order, buffers gaps, and keeps the
// streamed message ahead of the lagging DB snapshots message_updated carries.

package me.yetone.alma.chat

import me.yetone.alma.support.JsonValue

class MessageDelta private constructor(
    val type: String,
    val seq: Int,
    val streamEpoch: String?,
    val explicitPartIndex: Int?,
    val json: JsonValue,
) {
    companion object {
        fun from(json: JsonValue): MessageDelta? {
            val type = json["type"]?.string ?: return null
            val epoch = json["streamEpoch"]?.string?.takeIf { it.isNotEmpty() }
            return MessageDelta(type, json["seq"]?.int ?: 0, epoch, json["partIndex"]?.int, json)
        }
    }
}

class DeltaAccumulator(message: ChatMessage) {
    var message: ChatMessage = message
        private set
    var epoch: String? = null
        private set
    var lastSeq = 0
        private set
    private var seeded = false
    private val pending = HashMap<Int, MessageDelta>()
    private val orphanStreaming = HashMap<String, MutableList<MessageDelta>>()

    private val parts: MutableList<Part> = message.parts.toMutableList()

    init {
        val wm = watermarkOf(message)
        epoch = wm.epoch
        lastSeq = wm.seq
        seeded = wm.hasSeq
    }

    private fun commit() { message = message.copy(parts = parts.toList()) }

    val hasGap: Boolean get() = pending.isNotEmpty()
    val pendingCount: Int get() = pending.size

    /**
     * A delta that never arrived (the socket dropped mid-turn) leaves every
     * later one waiting in [pending] for good: the reasoning stops at its
     * first token and the tool rows spin until the turn's final snapshot.
     * Past this many waiting deltas the owner refetches immediately (smaller
     * gaps still recover via the debounced resync timer).
     */
    val isStalled: Boolean get() = pending.size >= 20

    /** Apply a batch; returns true when the message changed. */
    fun apply(deltas: List<MessageDelta>): Boolean {
        var changed = false
        for (d in deltas.sortedBy { it.seq }) {
            if (isOutOfBand(d)) {
                if (d.streamEpoch != null && epoch != null && d.streamEpoch != epoch) continue
                changed = applyOne(d) || changed
                continue
            }
            if (d.streamEpoch != null) {
                if (epoch == null) epoch = d.streamEpoch
                else if (d.streamEpoch != epoch) continue
            }
            if ((lastSeq > 0 || seeded) && d.seq <= lastSeq) continue
            if ((lastSeq > 0 || seeded || parts.isEmpty()) && d.seq > lastSeq + 1) {
                if (pending.containsKey(d.seq) || pending.size < MAX_PENDING_DELTAS) {
                    pending[d.seq] = d
                }
                continue
            }
            changed = applyOne(d) || changed
            lastSeq = d.seq
            if (drainPending()) changed = true
        }
        if (changed) commit()
        return changed
    }

    /** Whether [deltas] only add words to the answer (not to its thinking, a tool or anything else). */
    fun onlyWords(deltas: List<MessageDelta>): Boolean = deltas.all { d ->
        d.type == "text_append" && parts.getOrNull(d.json["partIndex"]?.int ?: -1)?.kind == PartKind.Text
    }

    private fun drainPending(): Boolean {
        var changed = false
        while (true) {
            val next = pending.remove(lastSeq + 1) ?: break
            changed = applyOne(next) || changed
            lastSeq = next.seq
        }
        return changed
    }

    private fun resolveIndex(d: MessageDelta): Int? {
        val idx = d.json["partIndex"]?.int ?: -1
        if (idx >= 0 && idx < parts.size) return idx
        val callId = d.json["toolCallId"]?.string ?: return null
        return parts.indexOfFirst { it.toolCallId == callId }.takeIf { it >= 0 }
    }

    private fun applyOne(d: MessageDelta): Boolean {
        when (d.type) {
            "text_append" -> {
                val idx = d.json["partIndex"]?.int ?: -1
                if (idx < 0 || idx >= parts.size) return false
                val p = parts[idx]
                if (p.kind != PartKind.Text && p.kind != PartKind.Reasoning) return false
                parts[idx] = p.copy(text = p.text + (d.json["text"]?.string ?: ""), state = "streaming")
                return true
            }
            "text_done" -> {
                val idx = resolveIndex(d) ?: return false
                parts[idx] = parts[idx].copy(state = "done")
                return true
            }
            "part_add" -> {
                val pj = d.json["part"] ?: return false
                val p = Part.from(pj, parts.size)
                val callId = p.toolCallId
                if (!callId.isNullOrEmpty() && parts.any { it.toolCallId == callId }) return false
                val explicit = d.explicitPartIndex
                if (explicit != null && explicit >= 0 && explicit < parts.size) return false
                parts.add(p)
                if (callId != null) orphanStreaming.remove(callId)?.forEach { applyOne(it) }
                return true
            }
            "part_update" -> {
                val idx = resolveIndex(d) ?: return false
                val updates = d.json["updates"] ?: return false
                val old = parts[idx]
                var p = Part.from(old.raw.merging(updates), idx)
                if (updates["text"] == null) p = p.copy(text = old.text)
                if (updates["input"] == null) p = p.copy(input = old.input)
                if (updates["output"] == null) p = p.copy(output = old.output)
                if (updates["state"] == null) p = p.copy(state = old.state)
                if (updates["errorText"] == null) p = p.copy(errorText = old.errorText)
                parts[idx] = p.copy(streamingOutput = old.streamingOutput)
                return true
            }
            "tool_input_append" -> {
                val idx = resolveIndex(d) ?: return false
                val key = d.json["inputKey"]?.string ?: return false
                val text = d.json["text"]?.string ?: ""
                val obj = (parts[idx].input.obj ?: emptyMap()).toMutableMap()
                obj[key] = JsonValue.Str((obj[key]?.string ?: "") + text)
                parts[idx] = parts[idx].copy(input = JsonValue.Obj(obj))
                return true
            }
            "tool_output_set" -> {
                val idx = resolveIndex(d) ?: return false
                var p = parts[idx]
                d.json["output"]?.let { p = p.copy(output = ToolOutputMarkers.strip(it)) }
                d.json["state"]?.string?.let { p = p.copy(state = it) }
                d.json["errorText"]?.string?.let { p = p.copy(errorText = it) }
                val input = d.json["input"]
                if (input?.obj != null) p = p.copy(input = p.input.merging(input))
                p = mergeACPFlags(p, d.json)
                parts[idx] = p
                return true
            }
            "tool_output_streaming" -> {
                val stream = d.json["stream"] ?: return false
                val idx = resolveIndex(d)
                if (idx == null) {
                    d.json["toolCallId"]?.string?.let { orphanStreaming.getOrPut(it) { mutableListOf() }.add(d) }
                    return false
                }
                var so = parts[idx].streamingOutput ?: StreamingOutput()
                stream["stdout"]?.string?.let { so = so.copy(stdout = tail(so.stdout + it)) }
                stream["stderr"]?.string?.let { so = so.copy(stderr = tail(so.stderr + it)) }
                parts[idx] = parts[idx].copy(streamingOutput = so)
                return true
            }
            "metadata_update" -> {
                val m = d.json["metadata"] ?: return false
                message = message.copy(metadata = message.metadata.merge(m))
                return true
            }
        }
        return false
    }

    /**
     * A streaming row whose message_added never came (the socket was down
     * when it went out: Discord, Asty, after a long compaction), first seen
     * in a fetch. The deltas buffered for it wait as behind a gap, and the
     * fetched row steps over them, as [reconcile] does for any gap.
     */
    fun adopt(early: List<MessageDelta>, row: ChatMessage) {
        val wm = watermarkOf(row)
        if (wm.hasSeq || wm.epoch != null) {
            reconcile(row, authoritative = true)
            apply(early)
            return
        }
        for (d in early) {
            if (!isOutOfBand(d) && (pending.containsKey(d.seq) || pending.size < MAX_PENDING_DELTAS)) {
                pending[d.seq] = d
            }
        }
        reconcile(row, authoritative = true)
    }

    private fun mergeMetadataAndTools(snapshot: ChatMessage, appendTrailing: Boolean) {
        val rawMeta = snapshot.metadata.raw.obj?.let { map ->
            if (map.containsKey("streamEpoch") || map.containsKey("streamSeq")) {
                JsonValue.Obj(map.filterKeys { it != "streamEpoch" && it != "streamSeq" })
            } else {
                snapshot.metadata.raw
            }
        } ?: snapshot.metadata.raw
        message = message.copy(metadata = message.metadata.merge(rawMeta))
        for (sp in snapshot.parts) {
            if (!sp.isTool || sp.toolCallId == null) continue
            val idx = parts.indexOfFirst { it.toolCallId == sp.toolCallId }
            if (idx < 0) continue
            var p = parts[idx]
            if (p.state != sp.state && !regresses(p.state, sp.state)) {
                p = p.copy(state = sp.state, output = sp.output, errorText = sp.errorText)
            }
            parts[idx] = mergeACPFlags(p.copy(input = p.input.merging(sp.input)), sp.raw)
        }
        if (appendTrailing && snapshot.parts.size > parts.size) {
            for (sp in snapshot.parts.drop(parts.size)) parts.add(sp.copy(index = parts.size))
        }
        commit()
    }

    private fun replacePreservingLiveTools(snapshot: ChatMessage) {
        val next = snapshot.parts.map { np ->
            val old = parts.firstOrNull { it.toolCallId != null && it.toolCallId == np.toolCallId }
            when {
                old == null -> np
                regresses(old.state, np.state) -> mergeACPFlags(np.copy(state = old.state, output = old.output, errorText = old.errorText, streamingOutput = old.streamingOutput), old.raw)
                else -> mergeACPFlags(np.copy(streamingOutput = old.streamingOutput), old.raw)
            }
        }
        parts.clear()
        parts.addAll(next)
        message = snapshot.copy(parts = parts.toList())
    }

    private fun mergeACPFlags(part: Part, source: JsonValue): Part {
        val patch = LinkedHashMap<String, JsonValue>()
        val parent = source["parentToolCallId"]?.string
        if (part.raw["parentToolCallId"]?.string.isNullOrEmpty() && !parent.isNullOrEmpty()) {
            patch["parentToolCallId"] = JsonValue.Str(parent)
        }
        if (part.raw["asyncAgentLaunched"]?.bool != true && source["asyncAgentLaunched"]?.bool == true) {
            patch["asyncAgentLaunched"] = JsonValue.Bool(true)
        }
        return if (patch.isEmpty()) part else part.copy(raw = part.raw.merging(JsonValue.Obj(patch)))
    }

    /** message_updated / message_sync / fetched snapshot reconciliation. */
    fun reconcile(snapshot: ChatMessage, authoritative: Boolean) {
        val wm = watermarkOf(snapshot)
        val snapEpoch = wm.epoch
        val snapSeq = wm.seq
        if (snapEpoch != null && epoch != null && snapEpoch != epoch) {
            epoch = snapEpoch
            lastSeq = snapSeq
            seeded = wm.hasSeq
            pending.clear()
            orphanStreaming.clear()
            parts.clear()
            parts.addAll(snapshot.parts)
            message = snapshot.copy(parts = parts.toList())
            return
        }
        if (wm.hasSeq && (snapSeq > 0 || snapEpoch != null)) {
            if (epoch == null) epoch = snapEpoch
            seeded = true
            val curEpoch = epoch
            if (curEpoch != null) {
                pending.entries.removeIf { it.value.streamEpoch != null && it.value.streamEpoch != curEpoch }
            }
            if (snapSeq < lastSeq) {
                mergeMetadataAndTools(snapshot, appendTrailing = false)
                return
            }
            replacePreservingLiveTools(snapshot)
            lastSeq = snapSeq
            pending.keys.removeIf { it <= snapSeq }
            if (drainPending()) commit()
            return
        }
        if (epoch == null) epoch = snapEpoch

        val accText = parts.sumOf { it.text.length }
        val snapText = snapshot.parts.sumOf { it.text.length }
        val ahead = lastSeq > 0 && accText >= snapText && parts.size >= snapshot.parts.size
        if (ahead && !authoritative) {
            mergeMetadataAndTools(snapshot, appendTrailing = true)
        } else {
            var finished = emptyList<MessageDelta>()
            if (authoritative) pending.keys.maxOrNull()?.let { newest ->
                lastSeq = maxOf(lastSeq, newest)
                finished = pending.values.filter { it.type == "tool_output_set" && isTerminal(it.json["state"]?.string) }.sortedBy { it.seq }
                pending.clear()
            }
            replacePreservingLiveTools(snapshot)
            for (d in finished) {
                val idx = resolveIndex(d) ?: continue
                if (parts[idx].isTool && !isTerminal(parts[idx].state)) applyOne(d)
            }
            message = snapshot.copy(parts = parts.toList())
        }
    }

    data class StreamWatermark(val epoch: String?, val seq: Int, val hasSeq: Boolean)

    companion object {
        const val MAX_STREAMING_TAIL = 100_000
        const val MAX_PENDING_DELTAS = 512
        private val TERMINAL = setOf("output-available", "output-error", "output-denied")
        fun watermarkOf(message: ChatMessage): StreamWatermark {
            val epoch = message.metadata.raw["streamEpoch"]?.string?.takeIf { it.isNotEmpty() }
            val rawSeq = message.metadata.raw["streamSeq"]?.int
            return if (rawSeq != null && rawSeq >= 0) StreamWatermark(epoch, rawSeq, true)
            else StreamWatermark(epoch, 0, false)
        }
        private fun isOutOfBand(d: MessageDelta): Boolean {
            if (d.type == "tool_output_streaming") return true
            return d.type == "part_update" && d.explicitPartIndex == -1 && !d.json["toolCallId"]?.string.isNullOrEmpty()
        }
        fun isTerminal(state: String?) = state in TERMINAL
        /** A snapshot older than the stream would put a finished tool back to running. */
        fun regresses(from: String?, to: String?) = isTerminal(from) && !isTerminal(to)
        private fun tail(s: String) = if (s.length > MAX_STREAMING_TAIL) s.takeLast(MAX_STREAMING_TAIL) else s
    }
}
