// The APK is not on Play: each release is a GitHub release on
// yetone/alma-releases tagged `android-v<versionName>`, with the APK
// attached. This finds a newer one, downloads it in the background (only
// the parts that changed, see DeltaApk), and installs it through
// PackageInstaller when asked, the way the Mac app updates: once Alma has
// installed itself one time, Android 12+ lets later updates go through
// without a confirmation, and the app reopens on the new version.

package me.yetone.alma.support

import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.pm.PackageInstaller
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.net.Uri
import android.os.Build
import android.os.SystemClock
import android.provider.Settings
import androidx.compose.runtime.getValue
import androidx.compose.runtime.setValue
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import me.yetone.alma.BuildConfig
import me.yetone.alma.R
import me.yetone.alma.networking.OwnTraffic
import okhttp3.OkHttpClient
import okhttp3.Request
import java.io.File
import java.io.IOException
import java.security.MessageDigest
import java.util.concurrent.TimeUnit

/** Tag parsing and version order, kept free of Android for unit tests. */
object ReleaseTags {
    const val PREFIX = "android-v"

    /** "android-v2.4" → [2, 4]; null for anything else (other platforms' tags, "-beta" suffixes). */
    fun version(tag: String): List<Int>? {
        if (!tag.startsWith(PREFIX)) return null
        return parse(tag.removePrefix(PREFIX))
    }

    /** "2.4" → [2, 4]. Numeric parts only. */
    fun parse(version: String): List<Int>? {
        val parts = version.trim().split('.')
        if (parts.isEmpty() || parts.any { it.isEmpty() || !it.all(Char::isDigit) || it.length > 9 }) return null
        return parts.map { it.toInt() }
    }

    /** Part by part, numerically; a missing part is 0 ("2.4" == "2.4.0", "2.10" > "2.9"). */
    fun compare(a: List<Int>, b: List<Int>): Int {
        for (i in 0 until maxOf(a.size, b.size)) {
            val c = (a.getOrElse(i) { 0 }).compareTo(b.getOrElse(i) { 0 })
            if (c != 0) return c
        }
        return 0
    }

    fun isNewer(candidate: String, current: String): Boolean {
        val c = parse(candidate) ?: return false
        val cur = parse(current) ?: return false
        return compare(c, cur) > 0
    }

    /** `android-v*` tags newer than [current], newest first. */
    fun newerTags(tags: List<String>, current: String): List<String> {
        val cur = parse(current) ?: return emptyList()
        return tags.mapNotNull { t -> version(t)?.let { t to it } }
            .filter { compare(it.second, cur) > 0 }
            .sortedWith { x, y -> compare(y.second, x.second) }
            .map { it.first }
            .distinct()
    }

    /** Tag names out of a `git/matching-refs/tags/…` response. */
    fun tagsFromRefs(refs: JsonValue): List<String> =
        refs.array.orEmpty().mapNotNull { it["ref"]?.string?.removePrefix("refs/tags/") }

    /**
     * The newest APK above [current] that the alma.now page links to (the
     * `releases/download/android-v…/….apk` buttons), or null. The way in
     * when GitHub's API turns the check away: it allows an address 60 calls
     * an hour, and a phone behind a carrier's or a VPN's shared exit finds
     * them spent, so 9.06 went unseen (Discord: fan).
     */
    fun releaseFromPage(html: String, current: String): AppUpdate.Release? {
        val cur = parse(current) ?: return null
        return PAGE_APK.findAll(html)
            .mapNotNull { m -> version(m.groupValues[1])?.let { m.value to (m.groupValues[1].removePrefix(PREFIX) to it) } }
            .filter { compare(it.second.second, cur) > 0 }
            .maxWithOrNull { x, y -> compare(x.second.second, y.second.second) }
            ?.let { AppUpdate.Release(it.second.first, it.first) }
    }

    /**
     * The release's compile profile (`Alma-X.dm`, published next to
     * `Alma-X.apk` from the same build), or null for anything but a release APK.
     * Installed with the APK, it has the phone compile Alma's hot code at
     * install; without it a fresh install runs interpreted until the phone
     * compiles it while idle and charging, and Alma updates more often than
     * that (PM-391).
     */
    fun profileUrl(apkUrl: String): String? =
        apkUrl.takeIf { PAGE_APK.matches(it) }?.let { it.dropLast(4) + ".dm" }

    /** A dex-metadata file is a zip; anything else (an error page) is not one. */
    fun looksLikeProfile(head: ByteArray, size: Long): Boolean =
        size in 64..PROFILE_MAX && head.size >= 4 &&
            head[0] == 'P'.code.toByte() && head[1] == 'K'.code.toByte() && head[2] == 3.toByte() && head[3] == 4.toByte()

    const val PROFILE_MAX = 4L * 1024 * 1024

    /** The published profile is ART's Android 12+ format; older phones would refuse it. */
    const val PROFILE_MIN_SDK = 31

    private val PAGE_APK = Regex("""https://github\.com/yetone/alma-releases/releases/download/(android-v[0-9.]+)/[A-Za-z0-9._-]+\.apk""")

    /** A published release out of a `releases/tags/{tag}` response: the APK asset, else the release page. */
    fun release(json: JsonValue): AppUpdate.Release? {
        if (json["draft"]?.bool == true) return null
        val tag = json["tag_name"]?.string ?: return null
        val version = tag.removePrefix(PREFIX).takeIf { version(tag) != null } ?: return null
        val asset = json["assets"]?.array.orEmpty()
            .firstOrNull { it["name"]?.string?.endsWith(".apk", ignoreCase = true) == true }
        val apk = asset?.get("browser_download_url")?.string
        val url = apk ?: json["html_url"]?.string ?: return null
        if (apk == null) return AppUpdate.Release(version, url)
        val digest = asset["digest"]?.string?.takeIf { it.startsWith("sha256:") }?.removePrefix("sha256:")
        val size = asset["size"]?.double?.toLong() ?: 0L
        return AppUpdate.Release(version, url, digest, size)
    }
}

/**
 * What a PackageInstaller answer means for the update, kept free of Android
 * for unit tests. The session install is the quiet path; whenever it fails,
 * or asks for a prompt that never shows, the APK goes to the system
 * installer instead (ACTION_VIEW), the way a browser download installs.
 * MIUI/HyperOS is where this matters: it aborts or holds third-party
 * sessions, and the update used to end there in silence.
 */
object InstallFlow {
    enum class Next { Prompt, Installed, Cancelled, SystemInstaller }

    /** How long a launched prompt has to take Alma off the screen before it counts as blocked. */
    const val PROMPT_GRACE_MS = 4_000L

    /** [promptSeen]: a confirmation took Alma off the screen since the session was committed. */
    fun next(status: Int, promptSeen: Boolean): Next = when (status) {
        PackageInstaller.STATUS_PENDING_USER_ACTION -> Next.Prompt
        PackageInstaller.STATUS_SUCCESS -> Next.Installed
        // Cancelled at a prompt the user saw: the download waits for the next tap.
        // Aborted with no prompt on screen is the system's doing, not theirs.
        PackageInstaller.STATUS_FAILURE_ABORTED -> if (promptSeen) Next.Cancelled else Next.SystemInstaller
        else -> Next.SystemInstaller
    }

    /** A prompt launched [elapsedMs] ago that never took Alma off the screen was blocked. */
    fun promptBlocked(elapsedMs: Long, promptSeen: Boolean, answered: Boolean): Boolean =
        !answered && !promptSeen && elapsedMs >= PROMPT_GRACE_MS
}

object AppUpdate {
    /** [digest] is the APK's SHA-256 (hex) and [size] its length, when the release has an APK; else [url] is the release page. */
    data class Release(val version: String, val url: String, val digest: String? = null, val size: Long = 0) {
        val isApk: Boolean get() = url.endsWith(".apk", ignoreCase = true)
    }

    private const val REPO = "https://api.github.com/repos/yetone/alma-releases"
    private const val SITE = "https://alma.now/"
    private const val CHECKED_AT = "update.checkedAt"
    private const val FOUND = "update.release"
    private const val NOTICED = "update.noticed"
    private const val PENDING_INSTALL = "update.pendingInstall"
    const val STATUS = "me.yetone.alma.UPDATE_STATUS"
    const val UPDATED_FROM = "update.from"
    private const val LAUNCH_INTERVAL_MS = 12 * 60 * 60 * 1000L
    private const val MANUAL_INTERVAL_MS = 60 * 1000L

    val current: String get() = BuildConfig.VERSION_NAME

    /** A release newer than this build, from the last check (kept across launches). */
    var available by sharedStateOf(stored())
        private set
    var checking by sharedStateOf(false)
        private set
    /** The last check could reach neither GitHub nor alma.now. */
    var checkFailed by sharedStateOf(false)
        private set
    /** The last check finished and found nothing newer. */
    var upToDate by sharedStateOf(false)
        private set
    /** 0…1 while [available] downloads; null otherwise. */
    var progress by sharedStateOf<Float?>(null)
        private set
    /** [available] is downloaded, checked, and waiting for a restart. */
    var ready by sharedStateOf(false)
        private set
    var installing by sharedStateOf(false)
        private set
    /** The in-app update failed; the row offers the browser instead. */
    var failed by sharedStateOf(false)
        private set
    /** Why the last install didn't go through, for the row under the button; null when nothing went wrong. */
    var problem by sharedStateOf<String?>(null)
        private set

    private val client by lazy {
        OkHttpClient.Builder().connectTimeout(20, TimeUnit.SECONDS).readTimeout(30, TimeUnit.SECONDS)
            .followRedirects(true).build()
    }
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main)
    private var download: Job? = null

    private val dir: File get() = File(Platform.context.filesDir, "update")
    private fun apkFile(r: Release) = File(dir, "Alma-${r.version}.apk")
    private fun profileFile(r: Release) = File(dir, "Alma-${r.version}.dm")

    private fun stored(): Release? {
        val j = Defaults.json(FOUND) ?: return null
        val v = j["version"]?.string ?: return null
        val url = j["url"]?.string ?: return null
        val r = Release(v, url, j["digest"]?.string, j["size"]?.double?.toLong() ?: 0)
        if (!ReleaseTags.isNewer(v, current)) {
            // Already on it (or past it): what was downloaded for it is spent.
            runCatching { File(Platform.context.filesDir, "update").deleteRecursively() }
            return null
        }
        return r
    }

    private fun store(r: Release?) {
        Defaults.setJson(FOUND, r?.let {
            JsonValue.Obj(
                mapOf(
                    "version" to JsonValue.Str(it.version),
                    "url" to JsonValue.Str(it.url),
                    "digest" to (it.digest?.let { d -> JsonValue.Str(d) } ?: JsonValue.Null),
                    "size" to JsonValue.Num(it.size.toDouble()),
                ),
            )
        })
    }

    /** Main thread. On launch: at most every 12 hours. From Settings: at most every minute. */
    suspend fun check(manual: Boolean = false) {
        available?.let { if (apkFile(it).exists()) ready = true }
        prefetch()
        if (checking) return
        val last = Defaults.double(CHECKED_AT)?.toLong() ?: 0L
        val interval = if (manual) MANUAL_INTERVAL_MS else LAUNCH_INTERVAL_MS
        if (System.currentTimeMillis() - last < interval) return
        checking = true
        checkFailed = false
        try {
            val found = withContext(Dispatchers.IO) { fetchNewest() }
            Defaults.set(CHECKED_AT, System.currentTimeMillis().toDouble())
            if (found != available) {
                download?.cancel(); progress = null; ready = false; failed = false
            }
            store(found)
            available = found
            upToDate = found == null
            prefetch()
            // Debug runs: what a tap on the update does, without the tap.
            if (found != null && DevFlags.env("ALMA_DEV_UPDATE_NOW") == "1") update(found)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            Log.app.info("update check failed · ${e.message}")
            checkFailed = true
        } finally {
            checking = false
        }
    }

    /** The newest published `android-v*` release above this build, or null. */
    private fun fetchNewest(): Release? {
        DevFlags.env("ALMA_DEV_UPDATE_RELEASE")?.let { url ->
            return get(url)?.let(ReleaseTags::release)?.takeIf { ReleaseTags.isNewer(it.version, current) }
        }
        return try {
            fetchFromApi()
        } catch (e: IOException) {
            // Rate-limited or unreachable: the site's download buttons say the same, without the digest.
            Log.app.info("update check: GitHub API failed (${e.message}), reading $SITE")
            val page = getText(SITE) ?: throw e
            ReleaseTags.releaseFromPage(page, current)
        }
    }

    private fun fetchFromApi(): Release? {
        // Only the Android tags (a few KB); the releases list is mostly the desktop app's, over a megabyte.
        val refs = get("$REPO/git/matching-refs/tags/${ReleaseTags.PREFIX}") ?: return null
        for (tag in ReleaseTags.newerTags(ReleaseTags.tagsFromRefs(refs), current).take(3)) {
            val json = get("$REPO/releases/tags/$tag") ?: continue
            ReleaseTags.release(json)?.let { return it }
        }
        return null
    }

    private fun getText(url: String): String? {
        val req = Request.Builder().url(url).header("User-Agent", "Alma-Android/$current").build()
        client.newCall(req).execute().use { r ->
            if (!r.isSuccessful) throw IOException("HTTP ${r.code}")
            return r.body?.string()
        }
    }

    private fun get(url: String): JsonValue? {
        val req = Request.Builder().url(url)
            .header("Accept", "application/vnd.github+json")
            .header("User-Agent", "Alma-Android/$current")
            .build()
        client.newCall(req).execute().use { r ->
            if (r.code == 404) return null
            if (!r.isSuccessful) throw IOException("HTTP ${r.code}")
            return JsonValue.parse(r.body?.string() ?: return null)
        }
    }

    /** The launch notice goes up once per version. Returns true the first time. */
    fun takeNotice(release: Release): Boolean {
        if (Defaults.string(NOTICED) == release.version) return false
        Defaults.set(NOTICED, release.version)
        return true
    }

    /** The release page or APK in the browser: the way out when the in-app update cannot run. */
    fun open(release: Release) {
        runCatching {
            Platform.context.startActivity(
                Intent(Intent.ACTION_VIEW, Uri.parse(release.url)).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK),
            )
        }
    }

    // MARK: - Download

    private const val NO_AUTO_DOWNLOAD = "update.noAutoDownload"
    private val autoDownloadState by lazy { sharedStateOf(!Defaults.bool(NO_AUTO_DOWNLOAD)) }

    /**
     * Settings → About: fetch a new version in the background on Wi-Fi. On
     * unless turned off; off, nothing downloads until the update is tapped
     * (Discord: xsw).
     */
    var autoDownload: Boolean
        get() = autoDownloadState.value
        set(value) {
            autoDownloadState.value = value
            Defaults.set(NO_AUTO_DOWNLOAD, !value)
            if (!value && !installAfterDownload) download?.cancel() else prefetch()
        }

    /**
     * Downloads [available] in the background, but only over Wi-Fi or
     * Ethernet that isn't metered; a tap downloads on any. Not "any unmetered
     * network": an unlimited 5G plan reports itself unmetered, and that
     * still spent mobile data (Discord: xsw).
     */
    private fun prefetch() {
        val r = available ?: return
        if (!autoDownload || ready || failed || !r.isApk) return
        if (freeNetwork() == true) startDownload(r, installAfter = false)
    }

    /** Whether the network costs nothing to download over; null while there is none. */
    private fun freeNetwork(): Boolean? {
        val cm = Platform.context.getSystemService(ConnectivityManager::class.java) ?: return null
        val caps = cm.getNetworkCapabilities(cm.activeNetwork) ?: return null
        val local = caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) || caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET)
        return local && !caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR) && !cm.isActiveNetworkMetered
    }

    @Volatile private var networkSeen = 0L
    @Volatile private var networkCosts = false

    /** A download nobody asked for stays off mobile data, also when the Wi-Fi goes away halfway. Every lane asks this for every piece it gets. */
    private fun mayGoOn(): Boolean {
        if (installAfterDownload) return true
        val now = SystemClock.elapsedRealtime()
        if (now - networkSeen > 1_000) { networkSeen = now; networkCosts = freeNetwork() == false }
        return !networkCosts
    }

    /** A download nobody waits for leaves the line to what the app itself is asking for. */
    private fun standsAside() = unasked() && OwnTraffic.busy()

    /** A download nobody tapped for, and so nobody waits for. */
    private fun unasked() = !installAfterDownload

    /** What a tap on the update does: restart into a downloaded one, else fetch it and then restart. */
    fun update(release: Release) {
        problem = null
        if (failed || !release.isApk) { open(release); return }
        if (ready && apkFile(release).exists()) { install(release); return }
        startDownload(release, installAfter = true)
    }

    @Volatile private var installAfterDownload = false

    private fun startDownload(r: Release, installAfter: Boolean) {
        if (installAfter) installAfterDownload = true
        if (download?.isActive == true) return
        progress = 0f
        val before = download
        download = scope.launch {
            try {
                // One called off is still leaving the folder this one writes in.
                before?.join()
                progress = 0f
                withContext(Dispatchers.IO) { fetch(r) { isActive && mayGoOn() } }
                ready = true
                if (installAfterDownload) install(r)
            } catch (e: CancellationException) {
                Log.app.info("update download called off")
                throw e
            } catch (e: Throwable) {
                Log.app.info("update download failed · ${e.message}")
                // Nobody asked for this one, and the network was gone: a tap may still try.
                failed = installAfterDownload || e !is RangeSource.Unreachable
            } finally {
                // Called off for another one: these are that one's now.
                if (download === coroutineContext[Job]) {
                    progress = null
                    installAfterDownload = false
                }
            }
        }
    }

    private fun fetch(r: Release, alive: () -> Boolean) {
        fetchApk(r, alive)
        // The profile is an extra: without it the update installs as before.
        runCatching { fetchProfile(r, alive) }.onFailure { Log.app.info("update ${r.version} · no compile profile · ${it.message}") }
    }

    private fun fetchProfile(r: Release, alive: () -> Boolean) {
        if (Build.VERSION.SDK_INT < ReleaseTags.PROFILE_MIN_SDK) return
        val dest = profileFile(r)
        if (dest.exists()) return
        val url = ReleaseTags.profileUrl(r.url) ?: return
        val part = File(dir, dest.name + ".part")
        val source = RangeSource(url, null, "Alma-Android/$current", lanes = 1, alive = alive, quiet = ::unasked, aside = ::standsAside)
        val bytes = try {
            if (source.size > ReleaseTags.PROFILE_MAX) throw IOException("too big")
            val out = java.io.ByteArrayOutputStream(source.size.toInt())
            source.read(0, source.size) { b, from, n -> out.write(b, from, n) }
            out.toByteArray()
        } finally { source.close() }
        if (!ReleaseTags.looksLikeProfile(bytes.copyOf(minOf(4, bytes.size)), bytes.size.toLong())) throw IOException("not a profile")
        part.writeBytes(bytes)
        if (!part.renameTo(dest)) throw IOException("rename failed")
        Log.app.info("update ${r.version} · compile profile ${dest.length()} bytes")
    }

    private fun fetchApk(r: Release, alive: () -> Boolean) {
        val dest = apkFile(r)
        if (dest.exists()) return
        dir.deleteRecursively(); dir.mkdirs()
        val part = File(dir, dest.name + ".part")
        val total = r.size.takeIf { it > 0 }
        val installed = File(Platform.context.applicationInfo.sourceDir)
        val built = runCatching {
            val began = System.nanoTime()
            val source = RangeSource(r.url, total, "Alma-Android/$current", alive = alive, quiet = ::unasked, aside = ::standsAside)
            val plan = try {
                DeltaApk.build(installed, source, part, alive) { n, of -> step(n, of) }
            } finally { source.close() }
            Log.app.info("update ${r.version} · downloaded ${plan.downloadBytes} of ${plan.size} bytes in ${(System.nanoTime() - began) / 1_000_000} ms")
            verify(part, r)
        }.onFailure {
            if (!alive()) throw CancellationException("update called off")
            // Without a network the whole file has no better luck, and starts over.
            if (it is CancellationException || it is RangeSource.Unreachable) throw it
            Log.app.info("update delta failed, full download · ${it.message}")
        }.isSuccess
        if (!built) {
            progress = 0f
            full(r, part, alive)
            verify(part, r)
        }
        if (!part.renameTo(dest)) throw IOException("rename failed")
    }

    private fun verify(f: File, r: Release) {
        if (r.size > 0 && f.length() != r.size) throw IOException("size ${f.length()} != ${r.size}")
        val want = r.digest ?: return
        val md = MessageDigest.getInstance("SHA-256")
        f.inputStream().use { s ->
            val buf = ByteArray(256 * 1024)
            while (true) { val n = s.read(buf); if (n < 0) break; md.update(buf, 0, n) }
        }
        val got = md.digest().joinToString("") { "%02x".format(it) }
        if (!got.equals(want, ignoreCase = true)) throw IOException("digest mismatch")
    }

    /** The row says whole percents: a state written for every piece that arrives drew it a thousand times over. */
    private fun step(got: Long, of: Long) {
        val now = if (of > 0) (got.toFloat() / of).coerceAtMost(1f) else 1f
        if ((now * 100).toInt() > ((progress ?: -1f) * 100).toInt()) progress = now
    }

    private fun full(r: Release, out: File, alive: () -> Boolean) {
        val req = Request.Builder().url(r.url).header("User-Agent", "Alma-Android/$current").build()
        val line = if (unasked()) client.newBuilder().socketFactory(Narrow(RangeSource.LANES * RangeSource.QUIET_WINDOW)).build() else client
        line.newCall(req).execute().use { resp ->
            if (!resp.isSuccessful) throw IOException("HTTP ${resp.code}")
            val body = resp.body ?: throw IOException("empty")
            val total = body.contentLength().takeIf { it > 0 } ?: r.size
            var got = 0L
            out.outputStream().use { o ->
                body.byteStream().use { i ->
                    val buf = ByteArray(256 * 1024)
                    while (true) {
                        if (!alive()) throw CancellationException("update called off")
                        val n = i.read(buf); if (n < 0) break
                        o.write(buf, 0, n); got += n
                        if (total > 0) step(got, total)
                        while (standsAside() && alive()) Thread.sleep(50)
                    }
                }
            }
        }
    }

    // MARK: - Install

    /** Hands the downloaded APK to PackageInstaller. Alma closes when it takes, and reopens on the new version. */
    fun install(r: Release) {
        val ctx = Platform.context
        val file = apkFile(r)
        if (!file.exists()) { ready = false; update(r); return }
        if (!ctx.packageManager.canRequestPackageInstalls()) {
            // "Install unknown apps" for Alma, once; installing continues when Alma comes back.
            Defaults.set(PENDING_INSTALL, r.version)
            runCatching {
                ctx.startActivity(
                    Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES, Uri.parse("package:${ctx.packageName}"))
                        .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK),
                )
            }.onFailure { failed = true }
            return
        }
        installing = true
        pending = r
        promptSeen = false
        scope.launch {
            try {
                withContext(Dispatchers.IO) { session = commit(r, file) }
            } catch (e: Throwable) {
                if (e is CancellationException) throw e
                Log.app.info("update session failed · ${e.message}")
                systemInstall(r)
            }
        }
    }

    /** The release whose session is out with PackageInstaller, and that session. */
    private var pending: Release? = null
    private var session: Int? = null
    /** A confirmation took Alma off the screen since the session was committed. */
    private var promptSeen = false
    /** Sessions given up on for the system installer: their late answers (an abort) are no news. */
    private val abandoned = mutableSetOf<Int>()
    private var promptWatch: Job? = null
    private val leaving = object : androidx.lifecycle.DefaultLifecycleObserver {
        override fun onPause(owner: androidx.lifecycle.LifecycleOwner) { promptSeen = true }
    }

    /**
     * The system installer with the downloaded APK, as a browser download
     * opens it: the way through when the session install fails, is aborted
     * by the system, or waits on a prompt that never shows.
     */
    private fun systemInstall(r: Release) {
        promptWatch?.cancel(); promptWatch = null
        session?.let { id ->
            abandoned += id
            runCatching { Platform.context.packageManager.packageInstaller.abandonSession(id) }
        }
        session = null; pending = null
        installing = false
        val ctx = Platform.context
        val file = apkFile(r)
        val launched = file.exists() && runCatching {
            val uri = androidx.core.content.FileProvider.getUriForFile(ctx, "${ctx.packageName}.files", file)
            ctx.startActivity(
                Intent(Intent.ACTION_VIEW).setDataAndType(uri, "application/vnd.android.package-archive")
                    .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_ACTIVITY_NEW_TASK),
            )
        }.onFailure { Log.app.info("update system installer failed · ${it.message}") }.isSuccess
        if (launched) {
            Log.app.info("update ${r.version} · handed to the system installer")
            Defaults.set(UPDATED_FROM, current)
        } else {
            failed = true
            problem = "Couldn't open the installer. Download the update instead."
            Defaults.set(UPDATED_FROM, null as String?)
        }
    }

    /** Alma came back to the front: finish an install that waited on the unknown-apps switch. */
    fun resume() {
        val v = Defaults.string(PENDING_INSTALL) ?: return
        Defaults.set(PENDING_INSTALL, null as String?)
        val r = available?.takeIf { it.version == v } ?: return
        if (Platform.context.packageManager.canRequestPackageInstalls()) install(r)
    }

    private fun commit(r: Release, file: File): Int {
        val ctx = Platform.context
        val installer = ctx.packageManager.packageInstaller
        // With the APK's profile the phone compiles at install (PM-391).
        val profile = profileFile(r).takeIf { Build.VERSION.SDK_INT >= ReleaseTags.PROFILE_MIN_SDK && it.isFile }
        val params = PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL).apply {
            setAppPackageName(ctx.packageName)
            setSize(file.length() + (profile?.length() ?: 0))
            if (Build.VERSION.SDK_INT >= 31) setRequireUserAction(PackageInstaller.SessionParams.USER_ACTION_NOT_REQUIRED)
        }
        val id = installer.createSession(params)
        installer.openSession(id).use { s ->
            s.openWrite("base.apk", 0, file.length()).use { o ->
                file.inputStream().use { it.copyTo(o, 256 * 1024) }
                s.fsync(o)
            }
            if (profile != null) runCatching {
                s.openWrite("base.dm", 0, profile.length()).use { o ->
                    profile.inputStream().use { it.copyTo(o) }
                    s.fsync(o)
                }
            }.onFailure { Log.app.info("update · profile not added · ${it.message}") }
            Defaults.set(UPDATED_FROM, current)
            val intent = Intent(ctx, UpdateReceiver::class.java).setAction(STATUS)
            val flags = PendingIntent.FLAG_UPDATE_CURRENT or (if (Build.VERSION.SDK_INT >= 31) PendingIntent.FLAG_MUTABLE else 0)
            s.commit(PendingIntent.getBroadcast(ctx, id, intent, flags).intentSender)
        }
        return id
    }

    /** The installer's answer, from [UpdateReceiver]. */
    fun handle(intent: Intent) {
        val status = intent.getIntExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE)
        val id = intent.getIntExtra(PackageInstaller.EXTRA_SESSION_ID, -1)
        Log.app.info("update install status $status · ${intent.getStringExtra(PackageInstaller.EXTRA_STATUS_MESSAGE)}")
        // An answer for a session given up on already (it went to the system installer).
        if (id in abandoned || (session != null && id != -1 && id != session)) return
        val r = pending ?: available
        when (InstallFlow.next(status, promptSeen)) {
            InstallFlow.Next.Prompt -> {
                @Suppress("DEPRECATION")
                val confirm = intent.getParcelableExtra<Intent>(Intent.EXTRA_INTENT)
                val launched = confirm != null && runCatching {
                    Platform.context.startActivity(confirm.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
                }.isSuccess
                if (!launched) { r?.let(::systemInstall); return }
                watchPrompt(r)
            }
            InstallFlow.Next.Installed -> { promptWatch?.cancel(); Log.app.info("updated to $current") }
            InstallFlow.Next.Cancelled -> {
                // The download stays ready for the next tap.
                endSession()
                Defaults.set(UPDATED_FROM, null as String?)
            }
            InstallFlow.Next.SystemInstaller -> if (r != null) systemInstall(r) else endSession()
        }
    }

    /**
     * The prompt was handed over; it should take Alma off the screen. One
     * that never does was blocked (MIUI holds third-party installer
     * windows), and the session would wait forever behind a spinner.
     */
    private fun watchPrompt(r: Release?) {
        val lifecycle = androidx.lifecycle.ProcessLifecycleOwner.get().lifecycle
        promptSeen = !lifecycle.currentState.isAtLeast(androidx.lifecycle.Lifecycle.State.RESUMED)
        lifecycle.removeObserver(leaving)
        lifecycle.addObserver(leaving)
        promptWatch?.cancel()
        val started = System.currentTimeMillis()
        promptWatch = scope.launch {
            kotlinx.coroutines.delay(InstallFlow.PROMPT_GRACE_MS)
            lifecycle.removeObserver(leaving)
            if (InstallFlow.promptBlocked(System.currentTimeMillis() - started, promptSeen, answered = session == null)) {
                Log.app.info("update prompt never showed")
                r?.let(::systemInstall)
            }
        }
    }

    private fun endSession() {
        promptWatch?.cancel(); promptWatch = null
        session = null; pending = null
        installing = false
    }

    /**
     * The new version is in. Android closed Alma to install it and lets no
     * background app open a window, so a notification offers the way back.
     */
    fun replaced(ctx: Context) {
        val from = Defaults.string(UPDATED_FROM) ?: return
        Defaults.set(UPDATED_FROM, null as String?)
        if (from == current) return
        val nm = ctx.getSystemService(NotificationManager::class.java) ?: return
        if (nm.getNotificationChannel(CHANNEL) == null) {
            nm.createNotificationChannel(NotificationChannel(CHANNEL, "Updates", NotificationManager.IMPORTANCE_HIGH))
        }
        val open = ctx.packageManager.getLaunchIntentForPackage(ctx.packageName) ?: return
        val pi = PendingIntent.getActivity(ctx, 0, open, PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE)
        val n = NotificationCompat.Builder(ctx, CHANNEL)
            .setSmallIcon(R.drawable.ic_stat_alma)
            .setContentTitle("Alma updated to $current")
            .setPriority(NotificationCompat.PRIORITY_HIGH)
            .setCategory(NotificationCompat.CATEGORY_STATUS)
            .setAutoCancel(true)
            .setTimeoutAfter(10 * 60 * 1000L)
            .setContentIntent(pi)
            .build()
        runCatching { NotificationManagerCompat.from(ctx).notify("update", 1, n) }
    }

    private const val CHANNEL = "updates"
}

/** PackageInstaller's answer for Alma's own update, and the new version's first moment. */
class UpdateReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        when (intent.action) {
            AppUpdate.STATUS -> AppUpdate.handle(intent)
            Intent.ACTION_MY_PACKAGE_REPLACED -> AppUpdate.replaced(context)
        }
    }
}
