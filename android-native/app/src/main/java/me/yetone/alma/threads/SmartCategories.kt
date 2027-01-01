// Smart Classification models & client-side grouping shared by Alma Chat
// (/api/smart-categories) and Herdr Chat (/api/herdr/smart-categories).
// Mirrors iOS Threads/SmartCategories.swift.

package me.yetone.alma.threads

import androidx.compose.runtime.Immutable
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n
import java.util.Locale

@Immutable
data class SmartCategory(
    val id: String,
    val name: String,
    val icon: String = "layers",
    val description: String = "",
    val order: Int = 0,
) {
    /** SF Symbol name mapped in design/Sym.kt. */
    val symbol: String
        get() = when (icon.lowercase(Locale.ROOT)) {
            "bug" -> "exclamationmark.triangle"
            "sparkles" -> "sparkles"
            "code" -> "chevron.left.forwardslash.chevron.right"
            "rocket" -> "paperplane"
            "book" -> "book.closed"
            "palette" -> "paintbrush"
            "wrench" -> "wrench"
            "message" -> "bubble.left"
            else -> "square.stack.3d.up"
        }

    companion object {
        fun from(json: JsonValue?): SmartCategory? {
            val o = json?.obj ?: return null
            val id = o["id"]?.string?.trim().orEmpty()
            val name = o["name"]?.string?.trim().orEmpty()
            if (id.isEmpty() || name.isEmpty()) return null
            val icon = o["icon"]?.string?.trim().orEmpty().ifEmpty { "layers" }
            val description = o["description"]?.string.orEmpty()
            val order = o["order"]?.int ?: 0
            return SmartCategory(id = id, name = name, icon = icon, description = description, order = order)
        }
    }
}

@Immutable
data class SmartAssignment(
    val categoryId: String,
    val fingerprint: String = "",
    val assignedAt: Double = 0.0,
    val locked: Boolean = false,
) {
    companion object {
        fun from(json: JsonValue?): SmartAssignment? {
            val o = json?.obj ?: return null
            val cid = o["categoryId"]?.string?.trim().orEmpty()
            if (cid.isEmpty()) return null
            return SmartAssignment(
                categoryId = cid,
                fingerprint = o["fingerprint"]?.string.orEmpty(),
                assignedAt = o["assignedAt"]?.double ?: 0.0,
                locked = o["locked"]?.bool ?: false,
            )
        }
    }
}

@Immutable
data class SmartCategoriesState(
    val version: Int = 1,
    val categories: List<SmartCategory> = emptyList(),
    val assignments: Map<String, SmartAssignment> = emptyMap(),
    val updatedAt: Double = 0.0,
    val model: String = "",
    val running: Boolean = false,
    val error: String = "",
    val errorCode: String = "",
) {
    val orderedCategories: List<SmartCategory>
        get() = categories.sortedWith(
            compareBy<SmartCategory> { it.order }.thenBy(String.CASE_INSENSITIVE_ORDER) { it.name },
        )

    fun <T> group(items: List<T>, id: (T) -> String): Pair<List<Pair<SmartCategory, List<T>>>, List<T>> {
        val ordered = orderedCategories
        if (ordered.isEmpty()) return emptyList<Pair<SmartCategory, List<T>>>() to items
        val valid = ordered.mapTo(HashSet(ordered.size)) { it.id }
        val byCat = LinkedHashMap<String, MutableList<T>>()
        val uncat = ArrayList<T>()
        for (item in items) {
            val asg = assignments[id(item)]
            if (asg != null && asg.categoryId in valid) {
                byCat.getOrPut(asg.categoryId) { ArrayList() }.add(item)
            } else {
                uncat.add(item)
            }
        }
        val buckets = ordered.mapNotNull { cat ->
            val list = byCat[cat.id]
            if (list.isNullOrEmpty()) null else cat to list
        }
        return buckets to uncat
    }

    fun hasUnassigned(ids: List<String>): Boolean {
        if (ids.isEmpty()) return false
        if (categories.isEmpty()) return true
        val valid = categories.mapTo(HashSet(categories.size)) { it.id }
        return ids.any { id ->
            val asg = assignments[id]
            asg == null || asg.categoryId !in valid
        }
    }

    companion object {
        val Empty = SmartCategoriesState()

        fun from(json: JsonValue?): SmartCategoriesState {
            val o = json?.obj ?: return Empty
            val cats = o["categories"]?.array.orEmpty().mapNotNull { SmartCategory.from(it) }
            val map = LinkedHashMap<String, SmartAssignment>()
            o["assignments"]?.obj?.forEach { (k, v) ->
                val tid = k.trim()
                if (tid.isNotEmpty()) {
                    SmartAssignment.from(v)?.let { map[tid] = it }
                }
            }
            return SmartCategoriesState(
                version = o["version"]?.int ?: 1,
                categories = cats,
                assignments = map,
                updatedAt = o["updatedAt"]?.double ?: 0.0,
                model = o["model"]?.string.orEmpty(),
                running = o["running"]?.bool ?: false,
                error = o["error"]?.string.orEmpty(),
                errorCode = o["errorCode"]?.string.orEmpty(),
            )
        }
    }
}

/** Language hint sent to POST .../smart-categories/classify so generated category
 *  names match the app's UI language. */
internal fun smartClassifyLanguageTag(): String = when (L10n.choice) {
    L10n.ZH -> "zh-CN"
    L10n.ZH_HANT -> "zh-TW"
    L10n.KO -> "ko"
    L10n.EN -> "en"
    else -> Locale.getDefault().toLanguageTag()
}
