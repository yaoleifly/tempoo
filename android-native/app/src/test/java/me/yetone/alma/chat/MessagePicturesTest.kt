package me.yetone.alma.chat

import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Test

/** A long picture the desktop sent as parts is one picture in the chat. */
class MessagePicturesTest {
    private val cache = "http://localhost:23001/api/gallery/cache/"

    private fun file(name: String?, stored: String, type: String = "image/jpeg", at: String = cache): Part {
        val named = name?.let { """"filename":"$it",""" } ?: ""
        return Part.from(JsonValue.parse("""{"type":"file",$named"mediaType":"$type","url":"$at$stored"}""")!!, 0)
    }

    private fun urls(vararg files: Part) = messagePictures(files.toList()).map { it.url.removePrefix(cache) }

    @Test fun aCutPictureIsOne() {
        val files = arrayOf(
            file("a.png", "z.png", "image/png"),
            file("page (1 of 3).jpg", "a.jpg"), file("page (2 of 3).jpg", "b.jpg"), file("page (3 of 3).jpg", "c.jpg"),
            file("notes.pdf", "n.pdf", "application/pdf"),
        )
        assertEquals(listOf("z.png", "joined/a.jpg,b.jpg,c.jpg"), urls(*files))
        assertEquals(listOf(cache + "a.jpg", cache + "b.jpg", cache + "c.jpg"), messagePictures(files.toList())[1].parts)
    }

    @Test fun twoCutPicturesStayTwo() {
        assertEquals(
            listOf("joined/a.jpg,b.jpg", "joined/c.jpg,d.jpg"),
            urls(
                file("x (1 of 2).jpg", "a.jpg"), file("x (2 of 2).jpg", "b.jpg"),
                file("x (1 of 2).jpg", "c.jpg"), file("x (2 of 2).jpg", "d.jpg"),
            ),
        )
    }

    @Test fun anythingElseStaysAsSent() {
        // A part is missing, out of order, of another picture, or stored elsewhere.
        assertEquals(listOf("a.jpg"), urls(file("x (1 of 2).jpg", "a.jpg")))
        assertEquals(listOf("b.jpg"), urls(file("x (2 of 2).jpg", "b.jpg")))
        assertEquals(listOf("b.jpg", "a.jpg"), urls(file("x (2 of 2).jpg", "b.jpg"), file("x (1 of 2).jpg", "a.jpg")))
        assertEquals(listOf("a.jpg", "b.jpg"), urls(file("x (1 of 2).jpg", "a.jpg"), file("y (2 of 2).jpg", "b.jpg")))
        assertEquals(listOf("a.jpg", "b.jpg"), urls(file("x (1 of 1).jpg", "a.jpg"), file(null, "b.jpg")))
        assertEquals(
            listOf("a.jpg", "data:image/jpeg;base64,AA=="),
            urls(file("x (1 of 2).jpg", "a.jpg"), file("x (2 of 2).jpg", "AA==", at = "data:image/jpeg;base64,")),
        )
    }
}
