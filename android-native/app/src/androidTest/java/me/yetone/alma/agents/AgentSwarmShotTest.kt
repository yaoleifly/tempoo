package me.yetone.alma.agents

import android.graphics.Bitmap
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.longClick
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.ProvideGlass
import me.yetone.alma.design.Theme
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File
import java.time.Instant

/** The Swarm strip and each tab of its panel, from a fixture snapshot
 *  (the desktop's hdc-swarm shots), light and dark. */
@RunWith(AndroidJUnit4::class)
class AgentSwarmShotTest {
    @get:Rule val rule = createComposeRule()

    private val dir: File
        get() = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("swarm-shots")!!

    private fun save(name: String) {
        rule.mainClock.advanceTimeBy(1_000)
        rule.waitForIdle()
        Thread.sleep(900)
        val bmp = InstrumentationRegistry.getInstrumentation().uiAutomation.takeScreenshot()
        File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    @Test fun stripAndTabs() {
        val reply = Swarm.decode(JsonValue.parse(swarmFixture(Instant.now()).toByteArray()))
        assertTrue(reply is SwarmReply.Full)
        val model = AgentSwarmModel("p-coord")
        model.apply((reply as SwarmReply.Full).snap)
        val app = AppModel()
        var dark by mutableStateOf(false)
        rule.mainClock.autoAdvance = false
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark, LocalApp provides app) {
                ProvideGlass {
                    Column(Modifier.fillMaxSize().background(Theme.Surface.background).statusBarsPadding()) {
                        Box(Modifier.padding(horizontal = 16.dp, vertical = 12.dp)) { AgentSwarmStrip(model.snap!!) {} }
                        Spacer(Modifier.height(4.dp))
                        AgentSwarmPanel(model, SwarmActions(), Modifier.fillMaxWidth().weight(1f))
                    }
                }
            }
        }
        for (scheme in listOf("light", "dark")) {
            dark = scheme == "dark"
            for (tab in listOf("overview", "board", "members", "graph")) {
                model.tab = tab
                if (tab == "board") model.jump++
                save("swarm-$tab-$scheme")
            }
        }
    }

    /** In Chinese: a worker that waits on the person, a long post opened and
     *  closed again, a member's kill asked for, and a finished swarm. */
    @Test fun moreStates() {
        val language = L10n.choice
        val json = swarmFixture(Instant.now())
        val blocked = (Swarm.decode(JsonValue.parse(json.replace("\"parent\":\"api\",\"state\":\"working\"", "\"parent\":\"api\",\"state\":\"blocked\"").toByteArray())) as SwarmReply.Full).snap
        val model = AgentSwarmModel("p-coord")
        model.apply(blocked)
        val app = AppModel()
        rule.mainClock.autoAdvance = false
        rule.runOnUiThread { L10n.set(L10n.ZH) }
        try {
            rule.setContent {
                CompositionLocalProvider(LocalDark provides false, LocalApp provides app) {
                    ProvideGlass {
                        Column(Modifier.fillMaxSize().background(Theme.Surface.background).statusBarsPadding()) {
                            AgentSwarmPanel(model, SwarmActions(), Modifier.fillMaxWidth().weight(1f))
                        }
                    }
                }
            }
            save("swarm-zh-overview")
            model.tab = "members"
            save("swarm-zh-members")
            rule.onNodeWithText("docs").performTouchInput { longClick() }
            save("swarm-zh-kill")
            rule.onNodeWithText("取消").performClick()
            rule.mainClock.advanceTimeBy(1_000)
            model.tab = "graph"
            save("swarm-zh-graph")
            // Few posts, so the long one is on the page.
            model.apply(blocked.copy(etag = "few", posts = blocked.posts.take(4)))
            model.tab = "board"
            save("swarm-zh-board")
            rule.onNodeWithText("展开").performClick()
            save("swarm-zh-board-open")
            rule.onNodeWithText("收起").performClick()
            rule.mainClock.advanceTimeBy(500)
            rule.onNodeWithText("展开").assertExists()
            model.apply(
                blocked.copy(
                    etag = "done", members = blocked.members.map { it.copy(done = !it.isCoordinator, state = "waiting") },
                    swarm = blocked.swarm.copy(done = SwarmDone(10, null, "每个 API key 每分钟 60 次上传，超出时应用里会说明要等多久，文档也写好了。")),
                ),
            )
            model.tab = "overview"
            save("swarm-zh-done")
        } finally {
            rule.runOnUiThread { L10n.set(language) }
        }
    }
}

/** The desktop's fixture: Rate-limit uploads, a coordinator, api with its
 *  helper api-h1, web (done) and docs; ten posts, the first a long brief, the
 *  last two of one agent in a row. */
internal fun swarmFixture(now: Instant): String {
    fun t(min: Long) = "\"" + now.minusSeconds(min * 60).toString() + "\""
    return """
    {"etag":"e1","me":"coordinator","total":10,
     "swarm":{"id":"s1","title":"Rate-limit uploads","createdAt":${t(42)},"updatedAt":${t(1)},"done":null,
       "counts":{"members":5,"working":2,"waiting":1,"blocked":0,"starting":0,"stopped":0,"done":1,"workers":4},"stalls":1},
     "members":[
       {"name":"coordinator","role":"coordinator","pane":"p-coord","agent":"claude","model":"claude-opus-5-5","state":"waiting","done":false,"posts":4,"unread":0,"channels":["main"]},
       {"name":"api","role":"worker","pane":"p-api","agent":"claude","model":"claude-sonnet-5","parent":"coordinator","state":"working","done":false,"posts":1,"activity":"Writing the token bucket in upload_limits.go","unread":1,"brief":"Token bucket per API key on POST /uploads"},
       {"name":"api-h1","role":"worker","pane":"p-h1","agent":"codex","model":"gpt-5.5","parent":"api","state":"working","done":false,"posts":1,"activity":"Running go test ./internal/limits","unread":0,"brief":"Load test for the limiter"},
       {"name":"web","role":"worker","pane":"p-web","agent":"claude","model":"claude-sonnet-5","parent":"coordinator","state":"waiting","done":true,"posts":1,"unread":0,"brief":"Show a clear 429 in the upload dialog"},
       {"name":"docs","role":"worker","pane":"p-docs","agent":"claude","model":"claude-haiku-5","parent":"coordinator","state":"waiting","done":false,"posts":0,"unread":2,"brief":"Document the limit and the 429"}
     ],
     "posts":[
       {"seq":1,"agent":"coordinator","text":"@api Add a token bucket per API key on POST /uploads: 60 a minute, burst 10.\n\nStart from server/upload.ts. The middleware runs before the body is read, so a refused upload costs nothing; keep it that way. Redis is already there for the sessions, use the same client.\n\nWrite the script as one EVAL, let @api-h1 take it, and post here when the headers are in. Tests go beside the route.","time":${t(40)},"to":["api"],"kind":"brief","refs":[]},
       {"seq":2,"agent":"coordinator","text":"@web When an upload gets a 429, say how long to wait in the dialog.","time":${t(40)},"to":["web"],"kind":"brief","refs":[]},
       {"seq":3,"agent":"coordinator","text":"@docs Document the limit once #1 lands.","time":${t(39)},"to":["docs"],"kind":"brief","refs":[1]},
       {"seq":4,"agent":"api","text":"@you Should the limit count failed uploads too?","time":${t(25)},"to":["you"],"refs":[]},
       {"seq":5,"agent":"coordinator","text":"@you Should internal service keys (svc_*) skip the limit, or share it with everyone?","time":${t(20)},"to":["you"],"refs":[]},
       {"seq":6,"agent":"api-h1","text":"@api 500 parallel uploads from one key: 60 pass, the rest get 429 with Retry-After. See #1.","time":${t(12)},"to":["api"],"refs":[1]},
       {"seq":7,"agent":"web","text":"[done] The dialog shows \"Too many uploads, try again in 23 s\" and retries by itself. @coordinator","time":${t(8)},"to":["coordinator"],"kind":"done","refs":[]},
       {"seq":8,"agent":"monitor","text":"[stall] @coordinator docs has been quiet for 30 minutes.","time":${t(2)},"to":["coordinator"],"kind":"stall","refs":[]},
       {"seq":9,"agent":"api-h1","text":"Load test running: 500 uploads over 30 s against staging.","time":"${now.minusSeconds(90)}","to":[],"channel":"infra","refs":[]},
       {"seq":10,"agent":"api-h1","text":"First 60 pass, the rest get a 429.","time":"${now.minusSeconds(60)}","to":[],"channel":"infra","refs":[]}
     ],
     "edges":[
       {"from":"coordinator","to":"api","count":1,"last":1},{"from":"coordinator","to":"web","count":1,"last":2},
       {"from":"coordinator","to":"docs","count":1,"last":3},{"from":"api","to":"coordinator","count":1,"last":4},
       {"from":"coordinator","to":"you","count":1,"last":5},{"from":"api-h1","to":"api","count":1,"last":6},
       {"from":"web","to":"coordinator","count":1,"last":7},{"from":"monitor","to":"coordinator","count":1,"last":8}
     ],
     "channels":[{"name":"main"},{"name":"infra"}],
     "plan":{"goal":{"title":"Rate-limit uploads","line":"60 uploads a minute per API key, a clear 429 in the app, and the docs to match."},
       "tasks":{"api":"Token bucket per API key on POST /uploads","web":"A clear 429 in the upload dialog","docs":"Document the limit"},
       "threads":[{"id":"server","title":"Server","goal":"The limiter and its load test","tasks":["api","api-h1"]},
                  {"id":"app","title":"App & docs","goal":"What people see","tasks":["@web","docs"]}]}
    }
    """.trimIndent()
}
