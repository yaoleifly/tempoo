package me.yetone.alma.chat

import android.view.View
import android.view.ViewGroup
import android.webkit.WebView
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.material3.Text
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.test.ext.junit.runners.AndroidJUnit4
import kotlinx.coroutines.launch
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNotSame
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

/** The widget document the Mac returns (assemble-document.ts), with an SVG flowchart in it. */
private fun flowchartDocument(i: Int) = """
<!DOCTYPE html>
<html data-theme="light">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<style>*{box-sizing:border-box;margin:0} html,body{overflow:hidden} body{font-family:sans-serif} .node rect{fill:#e6f0ff;stroke:#3b82f6} svg{width:100%;height:auto;display:block}</style>
</head>
<body>
<div id="content">
<svg viewBox="0 0 680 420" xmlns="http://www.w3.org/2000/svg">
  <defs><marker id="a" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="6" markerHeight="6" orient="auto"><path d="M0 0L10 5L0 10z"/></marker></defs>
  <g class="node" onclick="sendPrompt('开始 $i')"><rect x="250" y="20" width="180" height="44" rx="8"/><text x="340" y="42" text-anchor="middle" dominant-baseline="central">开始 $i</text></g>
  <path d="M340 64 L340 120" stroke="#888" marker-end="url(#a)"/>
  <g class="node"><rect x="250" y="120" width="180" height="56" rx="8"/><text x="340" y="148" text-anchor="middle" dominant-baseline="central">是否登录?</text></g>
  <path d="M340 176 L340 240" stroke="#888" marker-end="url(#a)"/>
  <g class="node"><rect x="250" y="240" width="180" height="44" rx="8"/><text x="340" y="262" text-anchor="middle" dominant-baseline="central">进入首页</text></g>
  <path d="M340 284 L340 360" stroke="#888" marker-end="url(#a)"/>
  <g class="node"><rect x="250" y="360" width="180" height="44" rx="8"/><text x="340" y="382" text-anchor="middle" dominant-baseline="central">结束</text></g>
</svg>
</div>
<script>
function reportSize() {
  var c = document.getElementById('content');
  var h = c ? c.offsetHeight : document.documentElement.scrollHeight;
  var n = c ? c.querySelectorAll('*').length : 0;
  window.parent.postMessage({ type: 'widget-resize', height: h, elementCount: n }, '*');
}
var ro = new ResizeObserver(reportSize);
ro.observe(document.getElementById('content') || document.body);
window.addEventListener('load', reportSize);
var _ri = setInterval(reportSize, 300);
setTimeout(function() { clearInterval(_ri); }, 15000);
window.sendPrompt = function(text) { window.parent.postMessage({ type: 'send-prompt', text: text }, '*'); };
</script>
</body>
</html>
""".trimIndent()

private fun webViews(v: View, out: MutableList<WebView> = mutableListOf()): List<WebView> {
    if (v is WebView) out.add(v)
    if (v is ViewGroup) for (i in 0 until v.childCount) webViews(v.getChildAt(i), out)
    return out
}

@RunWith(AndroidJUnit4::class)
class WidgetScrollTest {
    @get:Rule val rule = createComposeRule()

    private fun shownWebView(root: View): WebView? =
        webViews(root).firstOrNull { it.isAttachedToWindow && it.height > 1 }

    private fun waitForWebView(root: () -> View, not: WebView? = null): WebView {
        var web: WebView? = null
        rule.waitUntil(20_000) {
            web = rule.runOnIdle { shownWebView(root()) }?.takeIf { it !== not }
            web != null
        }
        return web!!
    }

    /**
     * Android kills the WebView renderer under memory pressure. A widget
     * web view that didn't handle onRenderProcessGone took the whole app
     * with it ("Render process ... wasn't handled by all associated
     * webviews, killing application"): the chat crashed as soon as a
     * flowchart scrolled into view. Now the frame builds a new web view,
     * and a widget whose renderer keeps dying becomes its fallback row.
     */
    @Test fun rendererDeathRebuildsTheWidgetInsteadOfKillingTheApp() {
        lateinit var root: View
        rule.setContent {
            root = LocalView.current
            LazyColumn(Modifier.fillMaxSize()) {
                item { Text("上面的消息") }
                item { WidgetFrame("renderer-gone", flowchartDocument(0), null, {}) { Text("fallback row") } }
                item { Text("下面的消息") }
            }
        }
        val first = waitForWebView({ root })
        assertTrue(rule.runOnIdle { first.webViewRenderProcess!!.terminate() })

        // Still alive, with a fresh web view showing the widget again.
        val second = waitForWebView({ root }, not = first)
        assertNotSame(first, second)
        assertNotNull(rule.runOnUiThread { second.webViewRenderProcess })

        // A second death: stop retrying and show the plain row.
        // The new renderer may not be up yet; terminate() is false until it is.
        rule.waitUntil(20_000) { rule.runOnIdle { second.webViewRenderProcess?.terminate() == true } }
        rule.waitUntil(20_000) { rule.onAllNodesWithTextExists("fallback row") }
        rule.onNodeWithText("fallback row").assertExists()
    }

    @Test fun scrollingFlowchartWidgetsInAndOutDoesNotCrash() {
        lateinit var scrollTo: (Int) -> Unit
        rule.setContent {
            val state = rememberLazyListState()
            val scope = rememberCoroutineScope()
            scrollTo = { i -> scope.launch { state.scrollToItem(i) } }
            LazyColumn(Modifier.fillMaxSize(), state = state) {
                items(60) { i ->
                    if (i % 4 == 2) WidgetFrame("scroll-$i", flowchartDocument(i), null, {}) { Text("fallback $i") }
                    else Text("消息 $i\n".repeat(6), Modifier.fillMaxWidth())
                }
            }
        }
        repeat(2) {
            for (i in 0 until 60 step 3) { rule.runOnIdle { scrollTo(i) }; Thread.sleep(150) }
            for (i in 59 downTo 0 step 3) { rule.runOnIdle { scrollTo(i) }; Thread.sleep(150) }
        }
        rule.waitForIdle()
    }
}

private fun androidx.compose.ui.test.junit4.ComposeContentTestRule.onAllNodesWithTextExists(text: String): Boolean =
    onAllNodes(androidx.compose.ui.test.hasText(text)).fetchSemanticsNodes().isNotEmpty()
