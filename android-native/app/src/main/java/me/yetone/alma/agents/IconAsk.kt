package me.yetone.alma.agents

import me.yetone.alma.networking.HttpResponse

/** What asking a computer for its workspaces' logos came to
 *  (GET /api/herdr/workspace-icons), as iOS's AgentsModel.IconAsk. */
internal sealed interface IconAsk {
    data class Answered(val urls: Map<String, String>) : IconAsk
    /** No answer this time: the computer's Alma restarting, the tunnel
     *  changing route, a body cut off on the way. */
    data object Failed : IconAsk
    /** The computer's Alma doesn't know the route: a 404, or its web app's page. */
    data object NoRoute : IconAsk

    companion object {
        fun of(r: HttpResponse?): IconAsk {
            if (r == null) return Failed
            if (r.status == 404) return NoRoute
            if (!r.isOK) return Failed
            r.json?.get("icons")?.obj?.let { map ->
                return Answered(map.mapNotNull { (k, v) -> v.string?.let { k to it } }.toMap())
            }
            val first = r.body.firstOrNull { !it.toInt().toChar().isWhitespace() }
            return if (first == '<'.code.toByte()) NoRoute else Failed
        }

        /** How long until they are asked for again, in two-second steps:
         *  five minutes after an answer; after a failure two seconds, then
         *  twice as long each time, up to a minute. */
        fun steps(fails: Int): Int = if (fails == 0) 150 else minOf(1 shl minOf(fails - 1, 5), 30)
    }
}
