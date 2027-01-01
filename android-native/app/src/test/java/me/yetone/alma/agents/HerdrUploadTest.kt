package me.yetone.alma.agents

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.runBlocking
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.RelayError
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Test

/** A file sent from the phone goes to the computer the chat runs on, and the
 *  chat's pictures are read there: left on the one the phone is connected to,
 *  the agent can't open it (postmortem/798). Mirrors iOS's HerdrUploadTests
 *  and HerdrMediaTests. */
class HerdrUploadTest {
    private class Uploads : Backend {
        val asked = mutableListOf<String>()
        var bytes = 0
        override val displayName = "fake"
        override val isEncrypted = true
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            if (path.substringBefore('?') != "/api/herdr/upload") return HttpResponse(404, emptyMap(), ByteArray(0))
            asked += path
            bytes += body?.size ?: 0
            val whole = "&upload=" !in path || path.contains("&done=1")
            val answer = if (whole) JsonValue.of("path" to "/far/uploads/a.png") else JsonValue.of("received" to 1)
            return HttpResponse(200, emptyMap(), answer.encoded())
        }
        fun values(name: String) = asked.map { p ->
            p.substringAfter('?', "").split('&').firstOrNull { it.startsWith("$name=") }?.substringAfter('=')
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> =
            throw RelayError.NotConnected()
        override suspend fun socket(path: String): BackendSocket = throw RelayError.NotConnected()
        override suspend fun shutdown() {}
    }

    private fun model(b: Backend) = AgentsModel(b, CoroutineScope(Dispatchers.Unconfined))

    @Test fun oneRequestNamesTheComputer() = runBlocking {
        val b = Uploads()
        assertEquals("/far/uploads/a.png", model(b).upload(byteArrayOf(1), "image/png", null, "studio"))
        model(b).upload(byteArrayOf(1), "text/plain", "a+b &c.txt", "studio")
        assertEquals(listOf("/api/herdr/upload?machine=studio", "/api/herdr/upload?name=a%2Bb%20%26c.txt&machine=studio"), b.asked)
    }

    /** As it was for a chat on the computer the phone is connected to. */
    @Test fun noneForAChatRightThere() = runBlocking {
        val b = Uploads()
        model(b).upload(byteArrayOf(1), "image/png", null, null)
        model(b).upload(byteArrayOf(1), "text/plain", "a.txt", "")
        assertEquals(listOf("/api/herdr/upload", "/api/herdr/upload?name=a.txt"), b.asked)
    }

    @Test fun everyPartNamesTheComputer() = runBlocking {
        val b = Uploads()
        val file = java.io.File.createTempFile("upload", ".mp4")
        try {
            val size = 17 * 1024 * 1024
            file.writeBytes(ByteArray(size))
            model(b).upload(file, "video/mp4", "clip.mp4", "studio")
            assertEquals(listOf("studio", "studio", "studio"), b.values("machine"))
            assertEquals(listOf("0", "8388608", "16777216"), b.values("offset"))
            assertEquals(listOf(null, null, "1"), b.values("done"))
            assertEquals(size, b.bytes)
        } finally {
            file.delete()
        }
    }

    /** A chat not made yet: its workspace says where, on its own computer. */
    @Test fun aNewChatsFilesGoWhereItsWorkspaceIs() = runBlocking {
        val here = Uploads()
        val studio = Uploads()
        val snap = HerdrSnapshot.from(JsonValue.of(
            "workspaces" to listOf(
                JsonValue.of("workspace_id" to "hc:w1", "label" to "alma", "machine" to "mini"),
                JsonValue.of("workspace_id" to "hc:w2", "label" to "site"),
            ),
            "tabs" to emptyList<JsonValue>(), "panes" to emptyList<JsonValue>(),
        ))
        val fleet = AgentFleet(listOf(
            AgentFleet.Member("mac", "Mac mini", model(here).apply { devShow(snap, live = false) }, null),
            AgentFleet.Member("studio-id", "Studio", model(studio).apply { devShow(snap, live = false) }, "studio-id"),
        ))
        for (ws in fleet.snapshot.workspaces) fleet.upload(byteArrayOf(1), "image/png", null, ws)
        assertEquals(listOf("mini", null), here.values("machine"))
        assertEquals(listOf("mini", null), studio.values("machine"))
    }

    private val shot = "/Users/me/Library/Application Support/alma/herdr/uploads/20261230-0101-ab.png"

    @Test fun aPictureIsReadFromTheComputerTheChatRunsOn() {
        assertEquals("/api/herdr/machine/read?machine=studio&path=/tmp/a%20b%2Bc%26d.png", HerdrMedia.url("/tmp/a b+c&d.png", "studio"))
        for (here in listOf(null, "")) assertEquals("/api/herdr/file?path=/tmp/a.png", HerdrMedia.url("/tmp/a.png", here))
        // The server's own pictures, and a home it knows only as its own.
        assertEquals("/api/herdr/image/1.png", HerdrMedia.url("/api/herdr/image/1.png", "studio"))
        assertEquals("/api/herdr/file?path=~/a.png", HerdrMedia.url("~/a.png", "studio"))
    }

    /** Pictures sent before uploads went there are still on this computer;
     *  any other file of the same path here is another picture. */
    @Test fun onlyAnUploadFallsBackToThisComputer() {
        assertEquals(listOf(HerdrMedia.url(shot, null)), HerdrMedia.fallback(shot, "studio"))
        assertEquals(emptyList<String>(), HerdrMedia.fallback(shot, null))
        assertEquals(emptyList<String>(), HerdrMedia.fallback("/tmp/a.png", "studio"))
    }

    /** The lightbox finds the picture tapped by its URL. */
    @Test fun theGalleryHasTheRowsURLs() {
        val item = HerdrChatItem.from(JsonValue.of("id" to "u1", "kind" to "user", "text" to "look at /tmp/a.png and /tmp/b.png"))!!
        for (machine in listOf(null, "studio")) {
            assertEquals(listOf("/tmp/a.png", "/tmp/b.png").map { HerdrMedia.url(it, machine) }, item.imageURLs(machine))
        }
    }
}
