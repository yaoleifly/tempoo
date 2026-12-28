import java.net.URI
import java.security.MessageDigest
import java.util.Properties
import java.util.zip.GZIPInputStream
import java.util.zip.ZipEntry
import java.util.zip.ZipFile
import java.util.zip.ZipOutputStream

plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
    id("org.jetbrains.kotlin.plugin.compose")
    id("com.google.gms.google-services")
}

// sherpa-onnx's prebuilt AAR (38.5 MB, all four ABIs) is not checked in:
// it is fetched from the sherpa-onnx release once and checked against its hash.
val sherpaAar: File = file("libs/sherpa-onnx-static-link-onnxruntime-2.0.1.aar").also { aar ->
    val sha256 = "07e042d97f3a6bd5b7fe74d4eef0513dc01a714b16c15a903250095aba43a575"
    fun digest(f: File) = MessageDigest.getInstance("SHA-256").digest(f.readBytes()).joinToString("") { "%02x".format(it) }
    if (aar.isFile && digest(aar) == sha256) return@also
    aar.parentFile.mkdirs()
    val part = File(aar.path + ".part")
    URI("https://github.com/k2-fsa/sherpa-onnx/releases/download/v2.0.1/${aar.name}").toURL().openStream().use { input ->
        part.outputStream().use { input.copyTo(it) }
    }
    check(digest(part) == sha256) { "${aar.name}: unexpected SHA-256" }
    part.renameTo(aar)
}

val mappedFonts = listOf("inter_regular.ttf", "inter_italic.ttf", "inter_medium.ttf", "inter_semibold.ttf", "inter_bold.ttf",
    "jetbrainsmononerdfontmono_regular.ttf", "jetbrainsmononerdfontmono_bold.ttf")

android {
    namespace = "me.yetone.alma"
    compileSdk = 36

    defaultConfig {
        applicationId = "me.yetone.alma"
        minSdk = 28
        targetSdk = 36
        // Kept in step with the iOS app's MARKETING_VERSION.
        versionCode = 761
        versionName = "11.06"

        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"
    }

    // The release key lives outside the repo, in ~/.config/alma-android
    // (keystore.properties + release.jks). Without it a release build is
    // signed with the debug key, which can't update an installed release.
    val releaseKey = File(System.getProperty("user.home"), ".config/alma-android/keystore.properties")
        .takeIf { it.isFile }
        ?.let { f -> Properties().apply { f.inputStream().use { load(it) } } to f.parentFile }
    signingConfigs {
        if (releaseKey != null) create("release") {
            val (props, dir) = releaseKey
            storeFile = File(dir, props.getProperty("storeFile"))
            storePassword = props.getProperty("storePassword")
            keyAlias = props.getProperty("keyAlias")
            keyPassword = props.getProperty("keyPassword")
            // minSdk 28 leaves v1 (JAR) off by default, and some phones'
            // installers (vivo's) refuse an APK without it as "damaged";
            // v1 is signed alongside v2/v3 with the same key (Discord: WangDaDa).
            enableV1Signing = true
            enableV2Signing = true
        }
    }

    buildTypes {
        release {
            // baseline-prof.txt names the libraries' code itself; their own rules
            // would mark all of it as in everyday use (postmortem/545).
            optimization { baselineProfile { ignoreFromAllExternalDependencies = true } }
            isMinifyEnabled = true
            isShrinkResources = true
            // Phones are arm64; the x86 and 32-bit speech libraries tripled the APK.
            ndk { abiFilters += listOf("arm64-v8a") }
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"), "proguard-rules.pro")
            signingConfig = signingConfigs.getByName(if (releaseKey != null) "release" else "debug")
        }
    }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    buildFeatures {
        compose = true
        buildConfig = true
    }
    packaging {
        resources.excludes += setOf("META-INF/*.kotlin_module", "META-INF/versions/**")
    }
    // The faces every screen is set in, stored as they are: Android maps such
    // a font from the APK. A deflated one it unpacks into the Java heap, and
    // these seven kept 7 MB there (postmortem/422). The terminal's other faces
    // stay deflated, for the download's sake.
    androidResources { noCompress += mappedFonts }
}

// The resource shrinker deflates every file it writes, noCompress or not: the
// fonts are stored again before the paths are shortened and the APK is built.
tasks.matching { it.name == "convertShrunkResourcesToBinaryRelease" }.configureEach {
    doLast {
        val packed = outputs.files.asFileTree.files.filter { it.extension == "ap_" }
        check(packed.isNotEmpty()) { "no resource package to store the fonts in" }
        for (file in packed) {
            val out = File(file.path + ".tmp")
            var stored = 0
            ZipFile(file).use { zip ->
                ZipOutputStream(out.outputStream().buffered()).use { to ->
                    for (e in zip.entries()) {
                        val font = mappedFonts.any { e.name.endsWith("/$it") }
                        if (font) stored++
                        to.putNextEntry(ZipEntry(e.name).apply {
                            time = e.time
                            method = if (font) ZipEntry.STORED else e.method
                            if (method == ZipEntry.STORED) { size = e.size; compressedSize = e.size; crc = e.crc }
                        })
                        zip.getInputStream(e).use { it.copyTo(to) }
                        to.closeEntry()
                    }
                }
            }
            check(stored == mappedFonts.size) { "stored $stored of ${mappedFonts.size} fonts" }
            check(file.delete() && out.renameTo(file)) { "could not replace $file" }
        }
    }
}

kotlin {
    compilerOptions {
        jvmTarget.set(org.jetbrains.kotlin.gradle.dsl.JvmTarget.JVM_17)
        freeCompilerArgs.addAll(listOf("-opt-in=kotlin.time.ExperimentalTime", "-opt-in=androidx.compose.material3.ExperimentalMaterial3Api", "-opt-in=androidx.compose.foundation.ExperimentalFoundationApi"))
    }
}

composeCompiler {
    stabilityConfigurationFiles.add(project.layout.projectDirectory.file("compose_stability.conf"))
}

dependencies {
    val composeBom = platform("androidx.compose:compose-bom:2025.07.00")
    implementation(composeBom)
    // sherpa-onnx (SenseVoice voice input, artifacts/SenseVoice.kt); the model itself downloads on demand.
    implementation(files(sherpaAar))
    implementation("androidx.compose.ui:ui")
    implementation("androidx.compose.ui:ui-graphics")
    implementation("androidx.compose.ui:ui-tooling-preview")
    implementation("androidx.compose.foundation:foundation")
    implementation("androidx.compose.material3:material3")
    implementation("androidx.compose.material:material-icons-extended")
    implementation("androidx.compose.animation:animation")
    debugImplementation("androidx.compose.ui:ui-tooling")

    implementation("androidx.core:core-ktx:1.16.0")
    implementation("androidx.profileinstaller:profileinstaller:1.4.1")
    // WebViewCompat.addDocumentStartJavaScript (agents/FirewoodWeb.kt holds the kept page's sound).
    implementation("androidx.webkit:webkit:1.18.0")
    implementation("androidx.window:window:1.4.0")
    // Video re-encoding (chat/VideoExport.kt), AVAssetExportSession's stand-in.
    implementation("androidx.media3:media3-transformer:1.5.1")
    implementation("androidx.media3:media3-effect:1.5.1")
    implementation("androidx.media3:media3-common:1.5.1")
    // Push: the Android counterpart of APNs (app/AlmaMessagingService.kt).
    implementation(platform("com.google.firebase:firebase-bom:33.16.0"))
    implementation("com.google.firebase:firebase-messaging")
    implementation("dev.chrisbanes.haze:haze:1.6.10")
    implementation("androidx.activity:activity-compose:1.10.1")
    implementation("androidx.lifecycle:lifecycle-runtime-compose:2.9.1")
    implementation("androidx.lifecycle:lifecycle-process:2.9.1")
    implementation("androidx.navigation:navigation-compose:2.9.1")

    implementation("org.jetbrains.kotlinx:kotlinx-coroutines-android:1.10.2")
    implementation("org.jetbrains.kotlinx:kotlinx-serialization-json:1.9.0")
    implementation("com.squareup.okhttp3:okhttp:4.12.0")
    implementation("org.java-websocket:Java-WebSocket:1.6.0")

    // Markdown AST (rendered by our own Compose blocks, see markdown/).
    implementation("org.commonmark:commonmark:0.24.0")
    implementation("org.commonmark:commonmark-ext-gfm-tables:0.24.0")
    implementation("org.commonmark:commonmark-ext-gfm-strikethrough:0.24.0")
    implementation("org.commonmark:commonmark-ext-task-list-items:0.24.0")
    implementation("org.commonmark:commonmark-ext-autolink:0.24.0")
    // LaTeX in chat ($…$, $$…$$), drawn as a Drawable (markdown/MarkdownExtras.kt).
    implementation("ru.noties:jlatexmath-android:0.2.0")

    // QR pairing.
    implementation("androidx.camera:camera-camera2:1.4.2")
    implementation("androidx.camera:camera-lifecycle:1.4.2")
    implementation("androidx.camera:camera-view:1.4.2")
    implementation("com.google.mlkit:barcode-scanning:17.3.0")

    // Live Browser / Screen video (artifacts/BrowserRTC.kt) and the Terminal tab's emulator.
    implementation("io.getstream:stream-webrtc-android:1.3.10")
    // A master commit: bitmaps, Sixel (DCS q) and iTerm2 images (OSC 1337)
    // came after the last release, v0.118.1 (termux-app 3b270134a5). JitPack's
    // module metadata for it names an .aar it never published; the release
    // variant's is there, by its classifier (its one dependency below).
    implementation("com.github.termux.termux-app:terminal-emulator:5dbc6ec29f:release@aar")
    implementation("androidx.annotation:annotation:1.9.0")

    testImplementation("junit:junit:4.13.2")
    // Reads the app's own classes (RememberedTypesTest).
    testImplementation("org.ow2.asm:asm:9.7.1")
    testImplementation("org.jetbrains.kotlinx:kotlinx-coroutines-test:1.10.2")
    androidTestImplementation(composeBom)
    androidTestImplementation("androidx.compose.ui:ui-test-junit4")
    debugImplementation("androidx.compose.ui:ui-test-manifest")
    androidTestImplementation("androidx.test.ext:junit:1.2.1")
    androidTestImplementation("androidx.test:runner:1.6.2")
    // Compose's own emoji font, held in its loading state (ReadAheadStateTest).
    androidTestImplementation("androidx.emoji2:emoji2:1.4.0")
}

// What a start and the main pages run, for R8 to put first in the dex
// (postmortem/545). R8 takes no wildcards here, so it is 4.5 MB of names:
// kept packed, out of the way of every search.
abstract class UnpackStartupProfile : DefaultTask() {
    @get:InputFile @get:PathSensitive(PathSensitivity.NONE) abstract val packed: RegularFileProperty
    @get:OutputDirectory abstract val out: DirectoryProperty

    @TaskAction fun unpack() {
        GZIPInputStream(packed.get().asFile.inputStream()).use { from ->
            out.get().file("startup-prof.txt").asFile.outputStream().use { from.copyTo(it) }
        }
    }
}
val unpackStartupProfile = tasks.register<UnpackStartupProfile>("unpackStartupProfile") {
    packed = layout.projectDirectory.file("profile/startup-prof.txt.gz")
}
androidComponents.onVariants(androidComponents.selector().withBuildType("release")) {
    it.sources.baselineProfiles?.addGeneratedSourceDirectory(unpackStartupProfile, UnpackStartupProfile::out)
}
