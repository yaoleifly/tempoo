// The personal look's cards for a list that builds only the rows near the
// screen: every row draws its own strip of the card it is in. Today's page
// (postmortem/703) and the running tasks (postmortem/729).

package me.yetone.alma.personal

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.clipRect
import androidx.compose.ui.graphics.drawscope.translate
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import me.yetone.alma.design.ShadowPicture
import me.yetone.alma.design.Theme
import me.yetone.alma.design.shadowPicture
import kotlin.math.ceil

/** A card, or with [first] or [last] off the strip of one that goes on in the lines beside it. */
@Composable
internal fun CardStrip(paint: CardPaint, modifier: Modifier = Modifier, first: Boolean = true, last: Boolean = true, content: @Composable ColumnScope.() -> Unit) {
    Column(
        modifier.fillMaxWidth().drawBehind { with(paint) { strip(first, last) } }.padding(horizontal = 14.dp),
        content = content,
    )
}

/**
 * A page's cards, drawn a row's strip at a time: what [personalGlass]
 * draws around a whole one. Its glass is a solid colour here, so nothing
 * is blurred behind it, and the shadow (the dark look only) is one small
 * picture for every card instead of one blurred for each.
 */
internal class CardPaint(val radius: Dp, val glass: Color, val edge: Color, val shadow: Color, val near: Color) {
    private var far: ShadowPicture? = null
    private var close: ShadowPicture? = null
    private var madeAt = 0f

    fun DrawScope.strip(first: Boolean, last: Boolean) {
        val r = radius.toPx()
        // Where the card goes on, it is drawn past the strip and cut off.
        val on = r + 4.dp.toPx()
        val out = 44.dp.toPx()
        val top = if (first) 0f else -on
        val card = Size(size.width, size.height + (if (last) 0f else on) - top)
        clipRect(-out, if (first) -out else 0f, size.width + out, if (last) size.height + out else size.height) {
            translate(top = top) {
                if (shadow.alpha > 0f || near.alpha > 0f) {
                    if (madeAt != density) {
                        madeAt = density
                        // Room for two corners and all their blur reaches.
                        val side = (radius * 2 + 64.dp).toPx()
                        val small = Size(side, side)
                        val shape = RoundedCornerShape(radius)
                        far = shadowPicture(shape, shadow, 15.dp, 10.dp, small)
                        close = shadowPicture(shape, near, 1.dp, 1.dp, small)
                    }
                    far?.drawStretched(this, card)
                    close?.drawStretched(this, card)
                }
                drawRoundRect(glass, size = card, cornerRadius = CornerRadius(r))
                val w = ceil(0.5.dp.toPx())
                drawRoundRect(edge, Offset(w / 2, w / 2), Size(card.width - w, card.height - w), CornerRadius(r - w / 2), Stroke(w))
            }
        }
    }
}

@Composable
internal fun rememberCardPaint(radius: Dp): CardPaint {
    val glass = Theme.Personal.glass
    val edge = Theme.Personal.glassEdge
    val shadow = Theme.Personal.shadow
    val near = Theme.Personal.shadowNear
    return remember(radius, glass, edge, shadow, near) { CardPaint(radius, glass, edge, shadow, near) }
}
