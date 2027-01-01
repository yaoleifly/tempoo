package me.yetone.alma.support

import android.content.pm.PackageInstaller
import me.yetone.alma.support.InstallFlow.Next
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

// Discord (fengweilin, Xiaomi 2106118C): "Restart to update" spun and came
// back to the version, and nothing was installed. Every way the session
// install can end short of the new version has to reach the system
// installer, except a prompt the user saw and cancelled.
class InstallFlowTest {
    @Test fun abortedWithNoPromptOnScreenGoesToTheSystemInstaller() {
        // MIUI/HyperOS aborts a third-party session before any prompt shows.
        assertEquals(Next.SystemInstaller, InstallFlow.next(PackageInstaller.STATUS_FAILURE_ABORTED, promptSeen = false))
    }

    @Test fun cancelledAtAPromptTheUserSawKeepsTheDownloadForTheNextTap() {
        assertEquals(Next.Cancelled, InstallFlow.next(PackageInstaller.STATUS_FAILURE_ABORTED, promptSeen = true))
    }

    @Test fun everyOtherFailureGoesToTheSystemInstaller() {
        for (status in listOf(
            PackageInstaller.STATUS_FAILURE,
            PackageInstaller.STATUS_FAILURE_BLOCKED,
            PackageInstaller.STATUS_FAILURE_INVALID,
            PackageInstaller.STATUS_FAILURE_CONFLICT,
            PackageInstaller.STATUS_FAILURE_STORAGE,
            PackageInstaller.STATUS_FAILURE_INCOMPATIBLE,
            PackageInstaller.STATUS_FAILURE_TIMEOUT,
            42,
        )) {
            for (seen in listOf(false, true)) assertEquals("status $status", Next.SystemInstaller, InstallFlow.next(status, seen))
        }
    }

    @Test fun pendingUserActionAsksAndSuccessIsDone() {
        assertEquals(Next.Prompt, InstallFlow.next(PackageInstaller.STATUS_PENDING_USER_ACTION, promptSeen = false))
        assertEquals(Next.Installed, InstallFlow.next(PackageInstaller.STATUS_SUCCESS, promptSeen = false))
    }

    @Test fun aPromptThatNeverTookAlmaOffTheScreenIsBlocked() {
        val grace = InstallFlow.PROMPT_GRACE_MS
        assertTrue(InstallFlow.promptBlocked(grace, promptSeen = false, answered = false))
        assertFalse(InstallFlow.promptBlocked(grace - 1, promptSeen = false, answered = false))
        assertFalse(InstallFlow.promptBlocked(grace, promptSeen = true, answered = false))
        assertFalse(InstallFlow.promptBlocked(grace, promptSeen = false, answered = true))
    }
}
