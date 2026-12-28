package me.yetone.alma.support

/**
 * A small least-recently-used cache, safe across threads. A long chat's rows
 * leave the composition as they scroll away and come back with nothing
 * remembered; parses kept here (iOS's MarkdownCache, 8747e9e2) spare
 * re-parsing every reply on every pass of a scroll.
 * [weigh] is what a value takes of [max]; without it every one counts as 1.
 */
class Lru<K : Any, V : Any>(private val max: Int, private val weigh: ((V) -> Int)? = null) {
    private val map = LinkedHashMap<K, V>(16, 0.75f, true)
    private var held = 0

    fun get(key: K): V? = synchronized(map) { map[key] }

    fun put(key: K, value: V) = synchronized(map) {
        map.put(key, value)?.let { held -= weight(it) }
        held += weight(value)
        val oldest = map.entries.iterator()
        while (held > max && map.size > 1) {
            held -= weight(oldest.next().value)
            oldest.remove()
        }
    }

    fun getOrPut(key: K, make: () -> V): V {
        get(key)?.let { return it }
        return make().also { put(key, it) }
    }

    private fun weight(value: V) = weigh?.invoke(value) ?: 1
}
