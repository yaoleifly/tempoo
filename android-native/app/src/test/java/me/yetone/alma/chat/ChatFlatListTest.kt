package me.yetone.alma.chat

import androidx.compose.ui.unit.dp
import me.yetone.alma.design.Theme
import org.junit.Assert.*
import org.junit.Test
import java.io.File

class ChatFlatListTest {
    @Test fun bottomIndexAccountsForOptionalFooter() {
        assertEquals(0, ChatListMath.bottomIndex(0, hasFooter = false))
        assertEquals(1, ChatListMath.bottomIndex(0, hasFooter = true))
        assertEquals(42, ChatListMath.bottomIndex(42, hasFooter = false))
        assertEquals(43, ChatListMath.bottomIndex(42, hasFooter = true))
    }

    /** A messenger chat's list adds no room between rows, and the card of a
     *  send that failed sat right against the message (postmortem 626). */
    @Test fun aCardUnderTheLastMessageStandsApartInEveryChat() {
        for (imChat in listOf(false, true)) {
            assertEquals(Theme.Spacing.messageGap, ChatListMath.rowGap(imChat) + ChatListMath.footerGap(imChat))
        }
        // The bubbles carry their own room there.
        assertEquals(0.dp, ChatListMath.rowGap(imChat = true))
        assertEquals(0.dp, ChatListMath.footerGap(imChat = false))
    }

    @Test fun pinIndexTargetsLastUserOnlyWhileHeldAndShort() {
        // Held exchange with remaining hold space pins to lastUserIdx.
        assertEquals(
            8,
            ChatListMath.pinIndex(
                messageCount = 10,
                hasFooter = true,
                lastUserIdx = 8,
                holdTail = true,
                pinToBubble = true,
                holdHeight = 200f,
            ),
        )
        // Once the exchange fills the screen (holdHeight == 0), pin switches to bottom.
        assertEquals(
            11,
            ChatListMath.pinIndex(
                messageCount = 10,
                hasFooter = true,
                lastUserIdx = 8,
                holdTail = true,
                pinToBubble = true,
                holdHeight = 0f,
            ),
        )
        // User scrolled away or personal chat (holdTail = false) always targets bottom.
        assertEquals(
            10,
            ChatListMath.pinIndex(
                messageCount = 10,
                hasFooter = false,
                lastUserIdx = 8,
                holdTail = false,
                pinToBubble = false,
                holdHeight = 200f,
            ),
        )
    }

    /** Aimed before the room under the message was sized, a send ran for the
     *  list's end, past the top, and came back (postmortem 622). */
    @Test fun aSendWaitsForItsRoomButNotForLong() {
        assertTrue(ChatListMath.awaitsHold(toBubble = true, holdHeight = 0f, frames = 0))
        assertFalse(ChatListMath.awaitsHold(toBubble = true, holdHeight = 200f, frames = 0))
        // A message taller than the page leaves no room at all.
        assertFalse(ChatListMath.awaitsHold(toBubble = true, holdHeight = 0f, frames = 4))
        // Her chat follows the end, which needs no room.
        assertFalse(ChatListMath.awaitsHold(toBubble = false, holdHeight = 0f, frames = 0))
    }

    @Test fun holdHeightShrinksAsExchangeGrowsAndClearsWhenOverflowing() {
        assertEquals(
            450f,
            ChatListMath.holdHeight(
                holdTail = true,
                lastUserIdx = 2,
                viewport = 800f,
                readingArea = 800f,
                imeVisible = false,
                exchangeHeight = 300f,
                chromeAllowance = 50f,
            ),
            0.01f,
        )
        assertEquals(
            0f,
            ChatListMath.holdHeight(
                holdTail = true,
                lastUserIdx = 2,
                viewport = 800f,
                readingArea = 800f,
                imeVisible = false,
                exchangeHeight = Float.POSITIVE_INFINITY,
                chromeAllowance = 50f,
            ),
            0.01f,
        )
        assertEquals(
            0f,
            ChatListMath.holdHeight(
                holdTail = false,
                lastUserIdx = 2,
                viewport = 800f,
                readingArea = 800f,
                imeVisible = false,
                exchangeHeight = 100f,
                chromeAllowance = 50f,
            ),
            0.01f,
        )
    }

    @Test fun chatViewUsesFlatLazyColumnWithoutHeadTailSplitOrRebuildLoop() {
        val src = File("src/main/java/me/yetone/alma/chat/ChatView.kt").readText()
        assertFalse("ChatView must not split messages into an eager TAIL_KEY container", src.contains("TAIL_KEY"))
        assertFalse("ChatView must not recreate LazyColumn via rescueGeneration", src.contains("rescueGeneration"))
        assertTrue(src.contains("items(messages.size - start, key = { rowKeys[start + it] }, contentType = { messages[start + it].role })"))
    }
}
