// Screenshot stand-ins, DEBUG only — port of the `#if DEBUG` surfaces in
// App/RootView.swift: ALMA_DEV_SCREEN=msgpreview | msgselect | msgsource
// (with ALMA_DEV_SOURCE_FILE) | terminal (with ALMA_DEV_TERMINAL_URL).

package me.yetone.alma.app

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.dp
import me.yetone.alma.artifacts.SourceView
import me.yetone.alma.artifacts.TerminalInputModeButton
import me.yetone.alma.artifacts.TerminalSessionInfo
import me.yetone.alma.artifacts.TerminalSessionView
import me.yetone.alma.chat.MessagePreview
import me.yetone.alma.chat.SelectTextSheet
import me.yetone.alma.design.*
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.DirectBackend
import me.yetone.alma.support.DevFlags
import java.io.File
import java.net.URI

/** The dev surface ALMA_DEV_SCREEN asks for, or null for the normal app. */
fun devSurface(): String? {
    val s = DevFlags.env("ALMA_DEV_SCREEN") ?: return null
    return s.takeIf { it.startsWith("msg") || it == "terminal" || it == "videoexport" || it == "computer" || it == "computerfull" || it == "threads" || it == "herdr" || it == "herdrdock" || it == "chat" || it == "botdetail" || it == "settings" || it == "toolmodel" || it == "translationmodel" }
}

@Composable
fun DevSurface(screen: String, app: AppModel) {
    when (screen) {
        "terminal" -> DevTerminalSurface()
        "computer" -> DevComputerSurface(app)
        "computerfull" -> DevComputerSurface(app, full = true)
        "herdr" -> me.yetone.alma.agents.DevHerdrSurface(app)
        "herdrdock" -> me.yetone.alma.agents.DevDockSurface(app)
        "videoexport" -> DevVideoExport()
        "chat" -> DevChatSurface(app)
        "threads" -> me.yetone.alma.threads.DevThreadsSurface(app)
        "botdetail" -> me.yetone.alma.personal.DevBotSurface(app)
        "settings", "toolmodel", "translationmodel" -> DevSettingsSurface(app)
        else -> DevMessageSurfaces(screen)
    }
}

/** The Computer sheet's page with no Mac: a made-up status (one that can
 *  show windows) and the drawn desktop, for the window picker's shots. */
@Composable
private fun DevComputerSurface(app: AppModel, full: Boolean = false) {
    val live = remember { me.yetone.alma.artifacts.ScreenLiveModel(app) }
    LaunchedEffect(live) {
        // ALMA_DEV_SCREEN_PHONE_DISPLAY: a computer that makes a display at the phone's shape.
        if (DevFlags.env("ALMA_DEV_SCREEN_PHONE_DISPLAY") == "1") {
            live.debugReceive(me.yetone.alma.support.JsonValue.of("type" to "status", "bound" to true, "width" to 1512, "height" to 982, "windows" to true, "mediaKeys" to true, "phoneDisplay" to false))
        } else {
            live.debugReceive(me.yetone.alma.support.JsonValue.of("type" to "status", "bound" to true, "width" to 1512, "height" to 982, "windows" to true, "mediaKeys" to true))
        }
    }
    // computerfull: the full-screen page (its tabletop layout with ALMA_DEV_FOLD=tabletop).
    // computer: the same page (the screen is only ever full screen); its
    // close leaves a marker the checks look for.
    var left by remember { mutableStateOf(false) }
    if (full) { me.yetone.alma.artifacts.ScreenFullView(live) {}; return }
    if (left) {
        Box(Modifier.fillMaxSize().background(Theme.Surface.background), contentAlignment = Alignment.Center) {
            T("screen.left", modifier = Modifier.testTag("screen.left"))
        }
        return
    }
    me.yetone.alma.artifacts.ScreenLiveView(live) { left = true }
}

/** VideoExport on ALMA_DEV_SOURCE_FILE, with what came out (Android only). */
@Composable
private fun DevVideoExport() {
    val context = androidx.compose.ui.platform.LocalContext.current
    var result by remember { mutableStateOf("Converting…") }
    LaunchedEffect(Unit) {
        val path = DevFlags.env("ALMA_DEV_SOURCE_FILE") ?: return@LaunchedEffect
        val started = System.currentTimeMillis()
        result = runCatching {
            // A content:// URI, as the picker hands over.
            val copy = File(context.cacheDir, "share/dev-${File(path).name}").apply { parentFile?.mkdirs() }
            kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.IO) { File(path).copyTo(copy, overwrite = true) }
            val uri = androidx.core.content.FileProvider.getUriForFile(context, context.packageName + ".files", copy)
            val v = me.yetone.alma.chat.VideoExport.mp4(context, uri)
            val r = android.media.MediaMetadataRetriever()
            val dims = try {
                r.setDataSource(v.file.path)
                "${r.extractMetadata(android.media.MediaMetadataRetriever.METADATA_KEY_VIDEO_WIDTH)}x${r.extractMetadata(android.media.MediaMetadataRetriever.METADATA_KEY_VIDEO_HEIGHT)} rot ${r.extractMetadata(android.media.MediaMetadataRetriever.METADATA_KEY_VIDEO_ROTATION)} ${r.extractMetadata(android.media.MediaMetadataRetriever.METADATA_KEY_MIMETYPE)}"
            } finally { r.release() }
            val s = "${v.name} ${v.bytes} bytes $dims still ${v.thumbnail?.width}x${v.thumbnail?.height} in ${System.currentTimeMillis() - started} ms"
            v.discard()
            s
        }.getOrElse { "failed: $it" }
        android.util.Log.i("AlmaDev", "videoexport $result")
    }
    Box(Modifier.fillMaxSize().statusBarsPadding().padding(24.dp)) { T(result, IosFont.body, Theme.Text.primary) }
}

/** One terminal session against a stand-in server, no pairing. */
@Composable
private fun DevTerminalSurface() {
    val api = remember { AlmaApi(DirectBackend(URI(DevFlags.env("ALMA_DEV_TERMINAL_URL") ?: "http://127.0.0.1:23999"))) }
    val session = remember { TerminalSessionInfo(id = "dev", name = "zsh", createdAt = "", cols = 40, rows = 20) }
    Column(Modifier.fillMaxSize().background(Theme.Surface.background).statusBarsPadding()) {
        Row(Modifier.fillMaxWidth().padding(horizontal = Theme.Spacing.gutter, vertical = 8.dp), verticalAlignment = Alignment.CenterVertically) {
            T("Terminal", IosFont.headline, Theme.Text.primary)
            Spacer(Modifier.weight(1f))
            TerminalInputModeButton()
        }
        Box(Modifier.fillMaxWidth().height(0.5.dp).background(Theme.Surface.separator))
        TerminalSessionView(session, api)
    }
}

private const val ANSWER = """## Why the build failed

The linker could not find `libsqlite3` because the **deployment target** moved to iOS 17 while the vendored framework still ships an iOS 15 slice.

1. Rebuild the framework with `BUILD_LIBRARY_FOR_DISTRIBUTION=YES`.
2. Clean the derived data folder.
3. Archive again.

If the error persists, check that the framework search path points at the new build rather than the cached one under `Carthage/Build`. The rest of the log is noise from the Swift package resolver retrying its fetch, which you can ignore.

Once it links, run the unit tests on a device as well: the simulator slice hides a missing arm64 symbol that only shows up on hardware."""

/** What a long press shows, without the long press. */
@Composable
private fun DevMessageSurfaces(screen: String) {
    Box(Modifier.fillMaxSize().background(Theme.Surface.background)) {
        if (screen == "msgsource") {
            val path = DevFlags.env("ALMA_DEV_SOURCE_FILE")
            // The Mac path the simulator reads, else the same name pushed to the emulator.
            val text = path?.let { p -> listOf(File(p), File("/data/local/tmp", File(p).name)).firstNotNullOfOrNull { runCatching { it.readText() }.getOrNull() } }
            if (path != null && text != null) {
                // RootView wraps this in a NavigationStack, whose page paints the system
                // background (black in dark) over Theme.Surface, and whose inline bar is taller.
                Column(Modifier.fillMaxSize().background(Sys.systemBackground)) {
                    NavBar(title = { NavTitle(File(path).name) }, modifier = Modifier.statusBarsPadding())
                    Spacer(Modifier.height(6.dp))
                    SourceView(text, "ini")
                }
            }
        }
        if (screen == "msgcodeurl") DevCodeUrlChat()
        if (screen == "msgmermaid") DevMermaidChat()
        if (screen == "msgpreview") {
            Box(Modifier.fillMaxSize().background(Color.Black.copy(alpha = 0.25f)))
            Column(Modifier.fillMaxSize(), verticalArrangement = Arrangement.spacedBy(24.dp, Alignment.CenterVertically), horizontalAlignment = Alignment.CenterHorizontally) {
                Box(Modifier.clip(RoundedCornerShape(14.dp))) { MessagePreview("Can you check why the iOS archive fails?", user = true) }
                Box(Modifier.clip(RoundedCornerShape(14.dp))) { MessagePreview(ANSWER, user = false) }
            }
        }
    }
    if (screen == "msgselect") SelectTextSheet(ANSWER) {}
}

/** An agent's answer and a command's output naming the server's addresses
 *  in code (ALMA_DEV_SCREEN=msgcodeurl): those open, the rest stays code
 *  (CodeUrl). iOS's ALMA_DEV_HERDR_CODEURL chat. */
@Composable
private fun DevCodeUrlChat() {
    val items = remember {
        listOf(
            me.yetone.alma.support.JsonValue.of("id" to "u1", "kind" to "user", "text" to "Start the preview server so I can open it from my phone."),
            me.yetone.alma.support.JsonValue.of(
                "id" to "t1", "kind" to "tool",
                "tool" to me.yetone.alma.support.JsonValue.of(
                    "id" to "k1", "name" to "Bash", "done" to true,
                    "input" to me.yetone.alma.support.JsonValue.of("command" to "pnpm dev --host", "description" to "Start the preview server"),
                    "result" to "VITE ready in 412 ms\n  ➜  Local:   http://localhost:8788/\n  ➜  Network: http://10.0.0.111:8788/ (my.local:8788)\n  logs in ~/logs/yield.log",
                ),
            ),
            me.yetone.alma.support.JsonValue.of(
                "id" to "a1", "kind" to "assistant",
                "text" to "已启动，在手机上打开：\n\n- `http://10.0.0.111:8788/`\n- `http://my.local:8788/`\n- 或者 `my.local:8788`，本机是 `localhost:3000`\n\n不会变成链接的：`curl http://x`、`~/path/to/file`、`*:8788`、`0.0.0.0:8788`、`app.py:3`。",
            ),
        ).mapNotNull { me.yetone.alma.agents.HerdrChatItem.from(it) }
    }
    Column(
        Modifier.fillMaxSize().statusBarsPadding().padding(horizontal = 16.dp, vertical = 24.dp),
        verticalArrangement = Arrangement.spacedBy(18.dp),
    ) {
        items.forEach { me.yetone.alma.agents.AgentChatItemView(it) }
    }
}

/** An answer drawing a mermaid flowchart with CJK labels
 *  (ALMA_DEV_SCREEN=msgmermaid). iOS's ALMA_DEV_HERDR_MERMAID chat. */
@Composable
private fun DevMermaidChat() {
    val items = remember {
        listOf(
            me.yetone.alma.support.JsonValue.of("id" to "u1", "kind" to "user", "text" to "画一下网关和控制面的关系"),
            me.yetone.alma.support.JsonValue.of(
                "id" to "a1", "kind" to "assistant",
                "text" to "架构如下：\n\n```mermaid\nflowchart TB\n  C[下游客户端] --> G[nv-model-gateway<br/>无状态数据面]\n  G --> DC[data-center<br/>控制面]\n  G --> R[(调度 Redis)]\n  DC --> PG[(PostgreSQL)]\n  DC --> R\n  subgraph 日志\n    K[CKafka] --> CLS[CLS 实时检索]\n  end\n  G -.-> K\n```\n\n网关只读投影，控制面唯一写方。",
            ),
        ).mapNotNull { me.yetone.alma.agents.HerdrChatItem.from(it) }
    }
    Column(
        Modifier.fillMaxSize().statusBarsPadding().padding(horizontal = 16.dp, vertical = 24.dp),
        verticalArrangement = Arrangement.spacedBy(18.dp),
    ) {
        items.forEach { me.yetone.alma.agents.AgentChatItemView(it) }
    }
}

/** A chat with no computer (ALMA_DEV_SCREEN=chat), for the title and the
 *  composer's tools row: ALMA_DEV_CHAT_TITLE its title, ALMA_DEV_CONTEXT
 *  how full its context is (percent). ALMA_DEV_MODELS_ROUTER=1: a router's
 *  (Magpie's) models too, long names and two of one name, and
 *  ALMA_DEV_MODEL=<providerId:id> the one in use (X: @iamforu_). */
@Composable
private fun DevChatSurface(app: AppModel) {
    val id = remember { devChatThreadId() }
    val model = remember {
        fun m(s: String) = me.yetone.alma.support.JsonValue.parse(s)
        val base = listOfNotNull(
            m("""{"providerId":"anthropic","providerName":"Anthropic","id":"claude-opus-5-5","name":"Claude Opus 5.5","capabilities":{"reasoning":true,"vision":true,"reasoningLevels":["low","medium","high","xhigh","max"]}}"""),
            m("""{"providerId":"openai","providerName":"OpenAI","id":"gpt-5.5","name":"GPT-5.5","capabilities":{"reasoning":true,"vision":true}}"""),
        )
        val router = if (DevFlags.env("ALMA_DEV_MODELS_ROUTER") != "1") emptyList() else listOf(
            "siliconflow/deepseek-ai/DeepSeek-V3.2-Exp" to "deepseek-ai/DeepSeek-V3.2-Exp · SiliconFlow",
            "openrouter/anthropic/claude-sonnet-4.5" to "anthropic/claude-sonnet-4.5",
            "deepseek/deepseek-v4-flash" to "DeepSeek V4 Flash · DeepSeek",
            "siliconflow/deepseek-v4-flash" to "DeepSeek V4 Flash · SiliconFlow (Pro, long context)",
            "moonshot/kimi-k2.6" to "Kimi K2.6",
            "openrouter/kimi-k2.6" to "Kimi K2.6",
            "auto/gemini-4-neon" to "Gemini 4 Neon · routing group",
            "auto/gpt-6.3-astra" to "GPT-6.3 Astra · routing group",
        ).map { (mid, name) ->
            me.yetone.alma.support.JsonValue.of(
                "providerId" to "magpie", "providerName" to "Magpie", "id" to mid, "name" to name,
                "capabilities" to mapOf("reasoning" to true, "vision" to true),
            )
        }
        val models = (base + router).mapNotNull { me.yetone.alma.chat.ModelInfo.from(it) }
        val inUse = DevFlags.env("ALMA_DEV_MODEL") ?: models.first().id
        app.devSeedModels(models, inUse, "high")
        val title = DevFlags.env("ALMA_DEV_CHAT_TITLE") ?: "Why is Friday's TestFlight build missing from App Store Connect again"
        val now = java.time.Instant.now()
        val thread = me.yetone.alma.chat.ChatThread.from(me.yetone.alma.support.JsonValue.of(
            "id" to id, "title" to title, "createdAt" to now.minusSeconds(1800).toString(), "updatedAt" to now.toString(),
            "model" to inUse, "reasoningEffort" to "high",
        ))!!
        fun row(i: Int, role: String, text: String) = me.yetone.alma.chat.ChatMessage.from(me.yetone.alma.support.JsonValue.of(
            "id" to "m$i", "threadId" to id, "createdAt" to now.minusSeconds(1800L - i * 60).toString(),
            "message" to mapOf("role" to role, "parts" to listOf(mapOf("type" to "text", "text" to text))),
        ))!!
        val rows = (0 until 6).flatMap { i ->
            listOf(
                row(i * 2, "user", "Can you retry it with the cache cleared?"),
                row(i * 2 + 1, "assistant", "The vendored SQLite framework had no slice for the new deployment target, so the linker skipped it and the archive step stopped there."),
            )
        }
        val fill = DevFlags.env("ALMA_DEV_CONTEXT")?.toDoubleOrNull()
        // ALMA_DEV_TOOL_MODE=ask|auto|bypass: the chat's permission mode.
        me.yetone.alma.chat.ToolMode.of(DevFlags.env("ALMA_DEV_TOOL_MODE"))?.let { app.toolModes.devSeed(id, it) }
        app.threadModel(id).also {
            it.devSeed(thread, rows + devFileReply(now) + DevBrowserGuide.turn(app, id, now), fill?.let { f -> me.yetone.alma.chat.ContextUsage(f, (f * 2000).toInt(), 200_000) })
        }
    }
    DevChatPlay(app)
    androidx.compose.runtime.CompositionLocalProvider(me.yetone.alma.personal.LocalPersonalChat provides (DevFlags.env("ALMA_DEV_CHAT_PLAY") == "her")) {
        me.yetone.alma.chat.ChatView(app, model)
    }
}

/**
 * ALMA_DEV_CHAT_FILES=1: the dev chat ends with a reply that sent a video and
 * a PDF, as `alma send video|file` does. The clip is /data/local/tmp/dev-clip.mp4
 * when one was pushed (carried in the part as a data: URL, so a tap plays it
 * with no computer); else the computer's gallery-cache url.
 */
private fun devFileReply(now: java.time.Instant): List<me.yetone.alma.chat.ChatMessage> {
    if (DevFlags.env("ALMA_DEV_CHAT_FILES") != "1") return emptyList()
    val pushed = runCatching { File("/data/local/tmp/dev-clip.mp4").readBytes() }.getOrNull()
    val clip = pushed?.let { "data:video/mp4;base64," + java.util.Base64.getEncoder().encodeToString(it) }
        ?: "http://localhost:23001/api/gallery/cache/dev-clip.mp4"
    fun msg(id: String, role: String, at: Long, parts: List<Map<String, String>>) = me.yetone.alma.chat.ChatMessage.from(me.yetone.alma.support.JsonValue.of(
        "id" to id, "threadId" to "c2", "createdAt" to now.minusSeconds(at).toString(),
        "message" to mapOf("role" to role, "parts" to parts),
    ))!!
    return listOf(
        msg("m-files-q", "user", 20, listOf(mapOf("type" to "text", "text" to "Send me the clip and the report."))),
        msg("m-files", "assistant", 10, listOf(
            mapOf("type" to "text", "text" to "Here is the clip, and the report next to it."),
            mapOf("type" to "file", "filename" to "dev-clip.mp4", "mediaType" to "video/mp4", "url" to clip),
            mapOf("type" to "file", "filename" to "dev-report.pdf", "mediaType" to "application/pdf", "url" to "http://localhost:23001/api/gallery/cache/dev-report.pdf"),
        )),
    )
}
