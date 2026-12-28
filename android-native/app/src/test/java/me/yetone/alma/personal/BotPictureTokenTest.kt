package me.yetone.alma.personal

import me.yetone.alma.networking.AlmaApi
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/** A bot's own picture keeps its face in the token (port of BotPictureTests.swift). */
class BotPictureTokenTest {
    private val id = "0123456789abcdef0123456789abcdef"

    @Test fun theTokenKeepsTheFace() {
        val full = "f:cloud:happy:$id"
        val spec = BotAvatarSpec.resolve(full, "x")
        assertEquals(id, spec.picture)
        assertEquals(BotAvatarShape.byId("cloud"), spec.shape)
        assertEquals(BotAvatarExpr.byId("happy"), spec.expr)
        assertEquals(full, spec.token)
        assertEquals("f:cloud:happy", BotAvatarSpec.resolve("f:cloud:happy", "x").token)
        for (bad in listOf("f:cloud:happy:../soul", "f:cloud:happy:", "f:cloud:happy:${id.uppercase()}", "f:cloud:happy:$id:x")) {
            assertEquals(bad, "", BotAvatarSpec.resolve(bad, "x").picture)
        }
    }

    @Test fun keptOnDiskUnderItsName() {
        assertTrue(AlmaApi.isImmutable(BotPicture.path(id)))
    }
}
