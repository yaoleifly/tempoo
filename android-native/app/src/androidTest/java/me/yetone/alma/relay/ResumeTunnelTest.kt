package me.yetone.alma.relay

import java.io.DataInputStream
import java.io.OutputStream
import java.net.InetAddress
import java.net.ServerSocket
import java.net.Socket
import java.net.URI
import java.security.MessageDigest
import java.util.Base64
import java.util.concurrent.CopyOnWriteArrayList
import kotlin.concurrent.thread
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.runBlocking
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** Coming back to the app on a relay link that may be dead, with the real
 *  tunnel against a relay and a computer on this device (X: ZhiLinBu). iOS:
 *  `ResumeRaceTests`. */
class ResumeTunnelTest {
    @Test
    fun aSilentLinkIsReplacedWithoutWaitingItOut() = check("resume-silent") { mac, tunnel ->
        mac.silence()
        val began = System.nanoTime()
        tunnel.checkAlive()
        tunnel.connect()
        val took = ms(began)
        println("resume-race: replaced in $took ms")
        assertTrue("took $took ms", took < 3_500)
        assertEquals(2, mac.links)
        assertEquals(200, tunnel.request("GET", "/api/health", emptyMap(), null).first.status)
    }

    /** Frames the phone took in before it slept are read on waking: they are
     *  no sign that the link still lives. */
    @Test
    fun framesFromBeforeTheSleepAreNoSignOfLife() = check("resume-leftover") { mac, tunnel ->
        mac.silence()
        mac.talk(times = 1, every = 300)
        val began = System.nanoTime()
        tunnel.checkAlive()
        tunnel.connect()
        val took = ms(began)
        println("resume-race: leftover frame, replaced in $took ms")
        assertTrue("took $took ms", took < 3_500)
        assertTrue(mac.firstEnded)
        assertEquals(200, tunnel.request("GET", "/api/health", emptyMap(), null).first.status)
    }

    /** A long answer still coming in holds the pong back: the link stays. */
    @Test
    fun aLinkStillDeliveringIsKept() = check("resume-busy") { mac, tunnel ->
        mac.silence()
        mac.talk(times = 40, every = 100)
        tunnel.checkAlive()
        assertEquals(TunnelState.Ready, tunnel.currentState())
        assertFalse(mac.firstEnded)
    }

    @Test
    fun aLivingLinkIsKept() = check("resume-alive") { mac, tunnel ->
        tunnel.checkAlive()
        assertEquals(1, mac.links)
        assertEquals(TunnelState.Ready, tunnel.currentState())
    }

    @Test
    fun aSlowNewLinkIsHandedOn() = check("resume-slow") { mac, tunnel ->
        mac.silence()
        mac.answerAfter = 5_000
        val began = System.nanoTime()
        tunnel.checkAlive()
        tunnel.connect()
        val took = ms(began)
        println("resume-race: handed on in $took ms")
        // 1.5 s head start + 5 s; starting over would be 5 s + 5 s.
        assertTrue("took $took ms", took < 8_500)
    }

    private fun ms(since: Long) = (System.nanoTime() - since) / 1_000_000

    private fun check(code: String, body: suspend (FakeMac, RelayTunnel) -> Unit) = runBlocking(Dispatchers.Default) {
        val mac = FakeMac(code)
        val tunnel = RelayTunnel(URI("http://127.0.0.1:${mac.port}"), code)
        try {
            tunnel.connect()
            assertEquals(1, mac.links)
            body(mac, tunnel)
        } finally {
            tunnel.close()
            mac.stop()
        }
    }
}

/** A relay with the computer behind it, in one: answers the handshake and
 *  every request, until it is told to go silent. Nothing is ever closed. */
private class FakeMac(private val code: String) {
    private class Peer(val socket: Socket) {
        val out: OutputStream = socket.getOutputStream()
        var send: AeadStream? = null
        var recv: AeadStream? = null
        @Volatile var silent = false
        @Volatile var ended = false

        @Synchronized
        fun put(opcode: Int, data: ByteArray) {
            val head = when {
                data.size < 126 -> byteArrayOf((0x80 or opcode).toByte(), data.size.toByte())
                else -> byteArrayOf((0x80 or opcode).toByte(), 126, (data.size shr 8).toByte(), data.size.toByte())
            }
            out.write(head + data)
            out.flush()
        }

        @Synchronized
        fun seal(frame: JsonValue) = send?.let { put(2, it.seal(frame.text.toByteArray())) }
    }

    private val server = ServerSocket(0, 50, InetAddress.getByName("127.0.0.1"))
    private val peers = CopyOnWriteArrayList<Peer>()
    @Volatile var answerAfter = 0L
    val port get() = server.localPort
    val links get() = peers.size
    val firstEnded get() = peers.first().ended

    init {
        thread(isDaemon = true) {
            runCatching {
                while (true) {
                    val s = server.accept()
                    thread(isDaemon = true) { runCatching { serve(s) } }
                }
            }
        }
    }

    fun silence() = peers.forEach { it.silent = true }

    /** The first link says something nobody asked for, and still answers nothing. */
    fun talk(times: Int, every: Long) = thread(isDaemon = true) {
        repeat(times) {
            Thread.sleep(every)
            runCatching { peers.first().seal(JsonValue.of("t" to "noop")) }
        }
    }

    fun stop() {
        runCatching { server.close() }
        peers.forEach { p -> runCatching { p.socket.close() } }
    }

    private fun serve(socket: Socket) {
        val input = DataInputStream(socket.getInputStream().buffered())
        var key = ""
        while (true) {
            val line = buildString {
                while (true) {
                    val c = input.readByte().toInt().toChar()
                    if (c == '\n') break
                    if (c != '\r') append(c)
                }
            }
            if (line.isEmpty()) break
            if (line.startsWith("Sec-WebSocket-Key:", ignoreCase = true)) key = line.substringAfter(':').trim()
        }
        if (key.isEmpty()) return socket.close()
        val accept = Base64.getEncoder().encodeToString(
            MessageDigest.getInstance("SHA-1").digest((key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").toByteArray()),
        )
        val peer = Peer(socket)
        peer.out.write("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: $accept\r\n\r\n".toByteArray())
        peer.out.flush()
        peers += peer
        try {
            listen(input, peer)
        } finally {
            peer.ended = true
        }
    }

    private fun listen(input: DataInputStream, peer: Peer) {
        while (true) {
            val opcode = input.readByte().toInt() and 0x0f
            var size = (input.readByte().toInt() and 0x7f).toLong()
            if (size == 126L) size = input.readUnsignedShort().toLong() else if (size == 127L) size = input.readLong()
            val mask = ByteArray(4).also(input::readFully)
            val data = ByteArray(size.toInt()).also(input::readFully)
            for (i in data.indices) data[i] = (data[i].toInt() xor mask[i % 4].toInt()).toByte()
            if (!peer.silent) got(opcode, data, peer)
        }
    }

    private fun got(opcode: Int, data: ByteArray, peer: Peer) {
        when (opcode) {
            9 -> peer.put(10, data)
            1 -> {
                val hi = JsonValue.parse(String(data)) ?: return
                if (hi["t"]?.string != "hi") return
                thread(isDaemon = true) {
                    Thread.sleep(answerAfter)
                    runCatching { greet(hi, peer) }
                }
            }
            2 -> {
                val frame = peer.recv?.open(data)?.let { JsonValue.parse(String(it)) } ?: return
                if (frame["t"]?.string != "hreq") return
                val id = frame["id"] ?: return
                peer.seal(JsonValue.of("t" to "hres", "id" to id, "status" to 200, "headers" to JsonValue.of("content-type" to "application/json")))
                peer.seal(JsonValue.of("t" to "hend", "id" to id))
            }
        }
    }

    private fun greet(hi: JsonValue, peer: Peer) {
        val epk = Base64URL.decode(hi["epk"]!!.string!!)!!
        val n = Base64URL.decode(hi["n"]!!.string!!)!!
        val pair = RelayCrypto.generateKeyPair()
        val mine = RelayCrypto.rawPublicKey(pair)
        val nonce = RelayCrypto.randomNonce16()
        val k = RelayCrypto.deriveSessionKeys(pair, epk, code, epk, mine, n, nonce)
        peer.send = AeadStream(k.s2c)
        peer.recv = AeadStream(k.c2s)
        val answer = JsonValue.of(
            "t" to "hi", "epk" to Base64URL.encode(mine), "n" to Base64URL.encode(nonce), "cr" to Base64URL.encode(k.confirmResponder),
        )
        peer.put(1, answer.text.toByteArray())
    }
}
