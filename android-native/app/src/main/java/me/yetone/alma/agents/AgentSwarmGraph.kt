// The Swarm panel's Graph tab: who @mentions whom. The coordinator in the
// middle, workers on an oval that takes the page, helpers just outside next
// to their parent, the person on top once they take part, and each name where
// the fewest lines run through it. Edges curve, thicker for more posts,
// fainter for older ones; each new post flies along its edge as a dot.
// Replay plays the board back one post every 260 ms. Port of the desktop's
// hdc_swarm.go graph.

package me.yetone.alma.agents

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.drawText
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlin.math.PI
import kotlin.math.cos
import kotlin.math.hypot
import kotlin.math.ln
import kotlin.math.min
import kotlin.math.pow
import kotlin.math.sin
import me.yetone.alma.design.Ambient
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.ambientFrames
import me.yetone.alma.design.pressable
import me.yetone.alma.design.sysFont

internal const val SWARM_REPLAY_STEP = 260L

/** A node of the graph, in dp from the canvas's top left. */
internal data class SwarmNode(val name: String, val x: Float, val y: Float, val r: Float, val member: SwarmMember?, val angle: Float)

/** Where each member sits, for a canvas `w` × `h` dp. */
internal fun swarmLayout(s: SwarmSnap, w: Float, h: Float): List<SwarmNode> {
    val live = s.members.filter { !it.killed }
    val coord = live.firstOrNull { it.isCoordinator }
    val names = live.map { it.name }.toSet()
    // A helper hangs off a non-coordinator member who is still there.
    fun isHelper(m: SwarmMember) = m.parent != null && m.parent != coord?.name && m.parent in names && m.parent != m.name
    val ring = live.filter { !it.isCoordinator && !isHelper(it) }
    fun kids(name: String) = live.filter { !it.isCoordinator && isHelper(it) && it.parent == name }
    fun rings(name: String, d: Int): Int = if (d >= 6) d - 1 else kids(name).maxOfOrNull { rings(it.name, d + 1) } ?: (d - 1)
    val deepest = ring.maxOfOrNull { rings(it.name, 2) } ?: 1
    val withYou = s.posts.any { it.agent == Swarm.YOU || it.names(Swarm.YOU) }

    // An oval of the page's own shape, though never a thin one: on a phone it
    // stands, on a tablet it lies. The person's row is on top, and there is
    // room for a name under the lowest circle.
    val top = 26f
    val foot = 44f
    var rx = (w / 2 - 52).coerceIn(60f, 250f)
    var ry = ((h - top - foot) / 2 - 18).coerceIn(60f, 250f)
    rx = min(rx, ry * 1.5f)
    ry = min(ry, rx * 1.35f)
    if (deepest == 1) { rx *= 0.92f; ry *= 0.88f }
    val lift = if (withYou) 54f else 0f
    val cx = w / 2
    val cy = maxOf(top + lift + ry, min(h - foot - ry, (h + lift) / 2))
    // The outermost ring keeps the room there is; the ones inside share what
    // is left.
    fun at(d: Int, a: Float): Offset {
        val f = if (deepest > 1) 0.62f + 0.38f * (d - 1) / (deepest - 1) else 1f
        return Offset(cx + rx * f * cos(a), cy + ry * f * sin(a))
    }

    val out = ArrayList<SwarmNode>()
    val placed = HashSet<String>()
    fun put(name: String, p: Offset, r: Float, m: SwarmMember?, a: Float) { if (placed.add(name)) out += SwarmNode(name, p.x, p.y, r, m, a) }
    coord?.let { put(it.name, Offset(cx, cy), 22f, it, 0f) }
    fun place(parent: String, base: Float, d: Int) {
        if (d >= 6) return
        val ks = kids(parent)
        ks.forEachIndexed { i, m ->
            val a = base + (0.42f / d) * (i - (ks.size - 1) / 2f)
            put(m.name, at(d, a), 14f, m, a)
            place(m.name, a, d + 1)
        }
    }
    ring.forEachIndexed { i, m ->
        // Half a step on: the top is the person's.
        val a = (-PI / 2 + 2 * PI * (i + 0.5) / ring.size).toFloat()
        put(m.name, at(1, a), 18f, m, a)
        place(m.name, a, 2)
    }
    if (withYou) put(Swarm.YOU, Offset(cx, maxOf(top, cy - ry - lift)), 16f, null, (-PI / 2).toFloat())
    return out
}

/** Where a member's name goes in the graph (dp), and whether a line runs
 *  through it there all the same. */
internal data class SwarmGraphLabel(val at: Rect, val crossed: Boolean)

/** Finds where each member's name goes: beside its circle, on the side away
 *  from the middle, or where the fewest lines run through it. Under every
 *  circle, as they were, the names sat on the lines and hid their arrowheads. */
internal fun swarmLabels(nodes: List<SwarmNode>, edges: List<SwarmEdge>, w: Float, h: Float, measure: (String) -> Size): Map<String, SwarmGraphLabel> {
    val by = nodes.associateBy { it.name }
    val line = ArrayList<Offset>()
    for (e in edges) {
        val a = by[e.from] ?: continue
        val b = by[e.to] ?: continue
        if (a == b) continue
        val c = curve(a, b, 1f)
        for (i in 0..20) line += c.at(i / 20f)
    }
    val mid = nodes.firstOrNull { it.member?.isCoordinator == true }?.let { Offset(it.x, it.y) } ?: Offset(w / 2, h / 2)
    val out = HashMap<String, SwarmGraphLabel>()
    for (n in nodes.sortedBy { it.name }) {
        val s = measure(n.name)
        val away = Offset(n.x - mid.x, n.y - mid.y)
        val l = maxOf(1f, away.getDistance())
        val sides = listOf(
            Offset(0f, 1f) to Offset(n.x - s.width / 2, n.y + n.r + 5),
            Offset(1f, 0f) to Offset(n.x + n.r + 7, n.y - s.height / 2),
            Offset(-1f, 0f) to Offset(n.x - n.r - 7 - s.width, n.y - s.height / 2),
            Offset(0f, -1f) to Offset(n.x - s.width / 2, n.y - n.r - 4 - s.height),
        )
        var best = Float.MAX_VALUE
        for ((u, origin) in sides) {
            val at = Rect(origin, s)
            var cost = 3 * (1 - (away.x * u.x + away.y * u.y) / l)
            var crossed = false
            if (at.left < 6 || at.top < 4 || at.right > w - 6 || at.bottom > h - 4) cost += 1000
            val near = Rect(at.left - 3, at.top - 1, at.right + 3, at.bottom + 1)
            for (q in line) if (near.contains(q)) { cost += 4; crossed = true }
            for (o in nodes) {
                if (o.name == n.name) continue
                // The nearest the name comes to the other's circle.
                val ex = maxOf(at.left - o.x, 0f, o.x - at.right)
                val ey = maxOf(at.top - o.y, 0f, o.y - at.bottom)
                if (hypot(ex, ey) < o.r + 4) cost += 200
                out[o.name]?.let { if (Rect(at.left - 4, at.top, at.right + 4, at.bottom).overlaps(it.at)) cost += 100 }
            }
            if (cost < best) { best = cost; out[n.name] = SwarmGraphLabel(at, crossed) }
        }
    }
    return out
}

/** Edges as of post `upTo` (all when null): from the snapshot, or rebuilt
 *  from the posts while replaying. */
internal fun swarmEdges(s: SwarmSnap, upTo: Int?): List<SwarmEdge> {
    if (upTo == null && s.edges.isNotEmpty()) return s.edges
    val m = LinkedHashMap<Pair<String, String>, SwarmEdge>()
    for (p in s.posts) {
        if (upTo != null && p.seq > upTo) break
        for (t in p.to) {
            if (t == p.agent) continue
            val k = p.agent to t
            val e = m[k]
            m[k] = SwarmEdge(p.agent, t, (e?.count ?: 0) + 1, p.seq)
        }
    }
    return m.values.toList()
}

private class Curve(val a: Offset, val c: Offset, val b: Offset) {
    fun at(t: Float): Offset {
        val u = 1 - t
        return Offset(u * u * a.x + 2 * u * t * c.x + t * t * b.x, u * u * a.y + 2 * u * t * c.y + t * t * b.y)
    }
}

/** The curve from a's rim to just short of b's, bowed to one side. */
private fun curve(a: SwarmNode, b: SwarmNode, px: Float): Curve {
    val dx = b.x - a.x
    val dy = b.y - a.y
    val l = hypot(dx, dy).coerceAtLeast(0.01f)
    val ux = dx / l
    val uy = dy / l
    val s = Offset((a.x + ux * (a.r + 3)) * px, (a.y + uy * (a.r + 3)) * px)
    val e = Offset((b.x - ux * (b.r + 4)) * px, (b.y - uy * (b.r + 4)) * px)
    val c = Offset(((a.x + b.x) / 2 - uy * l * 0.14f) * px, ((a.y + b.y) / 2 + ux * l * 0.14f) * px)
    return Curve(s, c, e)
}

@Composable
fun AgentSwarmGraph(model: AgentSwarmModel, snap: SwarmSnap, modifier: Modifier = Modifier) {
    // Visual effects off (or Remove animations): no pulse, no dots in flight.
    val reduce = me.yetone.alma.design.plainEffects
    var now by remember { mutableLongStateOf(System.currentTimeMillis()) }
    // A frame only while something moves (iOS: `animating`): it ran every
    // frame for as long as the panel was open, a still swarm included.
    val animating = model.replayFrom > 0 || (!reduce && (model.arrived.values.any { now - it < 1_000 } || snap.members.any { it.state == "working" }))
    val shown = me.yetone.alma.design.rememberOnScreen()
    LaunchedEffect(animating) {
        now = System.currentTimeMillis()
        if (animating) ambientFrames(shown, Ambient.Move) { now = System.currentTimeMillis() }
    }
    val replayLen = (snap.posts.size + 4) * SWARM_REPLAY_STEP
    val replaying = model.replayFrom > 0 && now - model.replayFrom < replayLen
    LaunchedEffect(replaying) { if (!replaying && model.replayFrom > 0 && now - model.replayFrom >= replayLen) model.replayFrom = 0 }
    val idx = if (replaying) ((now - model.replayFrom) / SWARM_REPLAY_STEP).toInt() else -1
    val upTo = if (replaying) snap.posts.getOrNull(idx.coerceAtMost(snap.posts.size - 1))?.seq ?: 0 else null

    val fg = Theme.Palette.foreground
    val bg = Theme.Palette.background
    val muted = Theme.Palette.mutedForeground
    val mutedBg = Theme.Palette.muted
    val primary = Theme.Palette.primary
    val primaryFg = Theme.Palette.primaryForeground
    val stateColors = mapOf(
        "working" to swarmStateColor("working"), "blocked" to swarmStateColor("blocked"),
        "starting" to swarmStateColor("starting"), "stopped" to swarmStateColor("stopped"),
        "waiting" to swarmStateColor("waiting"), "killed" to swarmStateColor("killed"),
    )
    val measurer = rememberTextMeasurer()
    val density = LocalDensity.current.density
    val labelStyle = sysFont(12, FontWeight.Medium).copy(color = fg.copy(alpha = 0.85f))

    BoxWithConstraints(modifier) {
        val w = maxWidth.value
        val h = maxHeight.value
        val nodes = remember(snap, w, h) { swarmLayout(snap, w, h) }
        // By all of the lines, in a replay too, so no name moves in it.
        val names = remember(nodes, labelStyle) {
            nodes.associate { n ->
                val gone = n.member?.state == "stopped"
                n.name to measurer.measure(if (n.name == Swarm.YOU) SwarmL.you else n.name, if (gone) labelStyle.copy(color = muted) else labelStyle,
                    overflow = TextOverflow.Ellipsis, maxLines = 1, constraints = Constraints(maxWidth = (150 * density).toInt()))
            }
        }
        val labels = remember(names, w, h) {
            swarmLabels(nodes, swarmEdges(snap, null), w, h) { k -> names[k]!!.size.let { Size(it.width / density, it.height / density) } }
        }
        if (nodes.size <= 1) {
            T(SwarmL.noGraph, IosFont.subheadline, muted, modifier = Modifier.align(Alignment.Center).padding(32.dp), align = TextAlign.Center)
            return@BoxWithConstraints
        }
        val byName = nodes.associateBy { it.name }
        val edges = swarmEdges(snap, upTo)
        val top = upTo ?: (snap.posts.maxOfOrNull { it.seq } ?: 0)
        // The dots in flight: new posts, or the replay's last few.
        val flights = ArrayList<Triple<String, String, Float>>()
        if (!reduce) {
            if (replaying) {
                for (k in (idx - 3).coerceAtLeast(0)..idx.coerceAtMost(snap.posts.size - 1)) {
                    val p = snap.posts[k]
                    val t = (now - model.replayFrom - k * SWARM_REPLAY_STEP) / 900f
                    if (t in 0f..1f) p.to.forEach { flights += Triple(p.agent, it, t) }
                }
            } else {
                for (p in snap.posts) {
                    val at = model.arrived[p.seq] ?: continue
                    val t = (now - at) / 900f
                    if (t in 0f..1f) p.to.forEach { flights += Triple(p.agent, it, t) }
                }
            }
        }
        Canvas(Modifier.fillMaxSize()) {
            val px = density
            // Edges
            for (e in edges) {
                val a = byName[e.from] ?: continue
                val b = byName[e.to] ?: continue
                if (a == b) continue
                val rec = (1f - (top - e.last) / 24f).coerceIn(0f, 1f)
                val you = e.from == Swarm.YOU || e.to == Swarm.YOU
                val color = if (you) primary.copy(alpha = 0.18f + 0.4f * rec) else fg.copy(alpha = 0.10f + 0.32f * rec)
                val sw = 1f + min(2.5f, (ln(e.count.coerceAtLeast(1).toFloat()) / ln(2f)) * 0.8f)
                val c = curve(a, b, px)
                val path = Path().apply { moveTo(c.a.x, c.a.y); quadraticTo(c.c.x, c.c.y, c.b.x, c.b.y) }
                drawPath(path, color, style = Stroke(sw * px, cap = StrokeCap.Round))
                arrow(c, (4.5f + sw) * px, color)
            }
            // Flights
            for ((from, to, t) in flights) {
                val a = byName[from] ?: continue
                val b = byName[to] ?: continue
                if (a == b) continue
                val p = curve(a, b, px).at(1 - (1 - t).pow(3))
                val fade = if (t > 0.85f) (1 - t) / 0.15f else 1f
                val col = if (from == Swarm.YOU || to == Swarm.YOU) primary else fg
                drawCircle(col.copy(alpha = 0.18f * fade), 7f * px, p)
                drawCircle(col.copy(alpha = fade), 3.25f * px, p)
            }
            // The members, each with its state on its shoulder.
            for ((i, n) in nodes.withIndex()) {
                val m = n.member
                val center = Offset(n.x * px, n.y * px)
                val done = if (m?.isCoordinator == true) snap.swarm.done != null else m?.done == true
                val (fill, ink) = when {
                    m == null -> primary to primaryFg
                    m.isCoordinator -> fg to bg
                    else -> mutedBg to if (done) muted else fg.copy(alpha = 0.85f)
                }
                drawCircle(fill, n.r * px, center)
                val initial = measurer.measure(
                    Swarm.initial(n.name),
                    TextStyle(fontSize = (n.r * 0.82f).sp, fontWeight = FontWeight.SemiBold, color = ink),
                )
                drawText(initial, topLeft = Offset(center.x - initial.size.width / 2f, center.y - initial.size.height / 2f))
                if (m == null) continue
                val at = Offset((n.x + n.r * 0.7f) * px, (n.y + n.r * 0.7f) * px)
                if (done) {
                    drawCircle(bg, 8f * px, at)
                    swarmTick(at, 6f * px, fg, bg)
                    continue
                }
                val col = stateColors[m.state] ?: muted
                drawCircle(bg, 5.75f * px, at)
                if (m.state == "working" && !reduce) {
                    val v = (0.5f - 0.5f * cos(2 * PI * ((now + i * 340) % 1600) / 1600.0)).toFloat()
                    drawCircle(col.copy(alpha = 0.22f * (1 - v)), (4 + 3.5f * v) * px, at)
                }
                drawCircle(col, 3.75f * px, at)
            }
            // Their names, over the lines: one that a line runs through all
            // the same is set on the page's own colour.
            for ((k, l) in labels) {
                val name = names[k] ?: continue
                if (l.crossed) drawRoundRect(bg.copy(alpha = 0.9f), Offset((l.at.left - 3) * px, (l.at.top - 1) * px), Size((l.at.width + 6) * px, (l.at.height + 2) * px), CornerRadius(4 * px))
                drawText(name, topLeft = Offset(l.at.left * px, l.at.top * px))
            }
        }
        // The replay's caption, and its button.
        if (replaying) {
            snap.posts.getOrNull(idx.coerceAtMost(snap.posts.size - 1))?.let { p ->
                T("#${p.seq}  ${p.agent}: ${p.text.replace('\n', ' ')}", IosFont.footnote, muted, maxLines = 1, align = TextAlign.Center,
                    modifier = Modifier.align(Alignment.BottomCenter).fillMaxWidth().background(bg.copy(alpha = 0.9f)).padding(horizontal = 20.dp, vertical = 12.dp))
            }
        }
        if (snap.posts.isNotEmpty()) {
            Box(
                Modifier.align(Alignment.TopEnd).padding(end = 20.dp, top = 4.dp)
                    .clip(CircleShape).background(mutedBg)
                    .pressable { model.replayFrom = if (replaying) 0 else System.currentTimeMillis() }
                    .height(30.dp).padding(horizontal = 12.dp),
                contentAlignment = Alignment.Center,
            ) {
                T(if (replaying) SwarmL.stopReplay else SwarmL.replay, sysFont(13, FontWeight.Medium), fg)
            }
        }
    }
}

private fun DrawScope.arrow(c: Curve, s: Float, color: Color) {
    val dx = c.b.x - c.c.x
    val dy = c.b.y - c.c.y
    val l = hypot(dx, dy).coerceAtLeast(0.01f)
    val ux = dx / l
    val uy = dy / l
    val tip = Offset(c.b.x + ux * s * 0.35f, c.b.y + uy * s * 0.35f)
    val back = Offset(tip.x - ux * s, tip.y - uy * s)
    val path = Path().apply {
        moveTo(tip.x, tip.y)
        lineTo(back.x - uy * s * 0.55f, back.y + ux * s * 0.55f)
        lineTo(back.x + uy * s * 0.55f, back.y - ux * s * 0.55f)
        close()
    }
    drawPath(path, color)
}
