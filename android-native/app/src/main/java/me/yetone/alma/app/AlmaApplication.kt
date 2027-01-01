package me.yetone.alma.app

import android.app.Application
import androidx.lifecycle.DefaultLifecycleObserver
import androidx.lifecycle.LifecycleOwner
import androidx.lifecycle.ProcessLifecycleOwner
import me.yetone.alma.support.Log
import me.yetone.alma.support.Platform

class AlmaApplication : Application() {
    override fun onCreate() {
        super.onCreate()
        // First: a crash anywhere after this leaves its report for the next launch.
        me.yetone.alma.support.CrashLog.install(this)
        Platform.init(this)
        AppIconManager.refresh(this)
        Thread({ AppIconImages.prewarm(resources); me.yetone.alma.artifacts.TerminalFont.current.unpack(this) }, "app-icon-prewarm").apply { priority = Thread.MIN_PRIORITY }.start()
        // Her picture for the first frame of her home (PersonalHomeView).
        Thread({
            if (me.yetone.alma.support.Defaults.string("home.personal") != "false") runCatching { me.yetone.alma.personal.MascotPicture.get(resources) }
        }, "mascot-picture").start()
        me.yetone.alma.support.CrashLog.carryIntoLog()
        PushCenter.setup(this)
        Log.app.info("launch · ${Log.deviceLine}")
        // Once per process, not per Activity: MainActivity gets a new
        // onCreate in the same process after Back closes it and the app is
        // opened again, or on a language change, and each one used to add
        // another observer, so one foregrounding ran resume() (a reconnect,
        // an update check) once for every earlier onCreate.
        ProcessLifecycleOwner.get().lifecycle.addObserver(object : DefaultLifecycleObserver {
            override fun onStart(owner: LifecycleOwner) {
                me.yetone.alma.relay.AppPresence.becameActive()
                me.yetone.alma.support.LaunchGuard.foreground()
                app.resume(); me.yetone.alma.support.AppUpdate.resume()
                me.yetone.alma.agents.SentDownloads.resume()
            }
            override fun onStop(owner: LifecycleOwner) {
                me.yetone.alma.relay.AppPresence.wentToBackground()
                me.yetone.alma.support.LaunchGuard.background()
            }
        })
    }

    companion object {
        /** The one AppModel, created on first use on the main thread (like `@State var app` in AlmaApp). */
        val app: AppModel by lazy { AppModel() }
    }
}
