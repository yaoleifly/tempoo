package app

import (
	"log"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// electron/auto-updater.ts's reactions to the auto-download setting and
// to a background download:
//   - onAutoDownloadSettingChanged: general.autoDownloadUpdates turned on
//     while an update waits starts its download now;
//   - announceReadyToRestart: a download nobody asked for says once, in
//     the notification center, that a restart finishes the update; a
//     click brings a window forward with the Software Update dialog open;
//   - announceSilentInstall (Windows): the silent install leaves no window
//     for seconds, so a toast says Alma is updating, 400ms before it quits;
//   - the About page's restart dialog opens only while the page is shown
//     (the page listens only while mounted).

// a2BgDownload marks a download the background check started.
var a2BgDownload bool

// a2AutoDownload is the background check's download. On a metered or
// low-data network (nm1_metered.go) the update waits, shown as available,
// for the next check on another network or the user's own Download.
func (a *App) a2AutoDownload() {
	if aboutUpd.pending == nil || aboutUpd.downloading || updChecksPaused(a.updPrefs(), time.Now()) {
		return
	}
	go func() {
		if nm1Metered() {
			log.Printf("updater: metered or low-data network, the update waits")
			return
		}
		a.update(func() {
			if aboutUpd.pending == nil || aboutUpd.downloading || aboutUpd.status == "update-downloaded" || updChecksPaused(a.updPrefs(), time.Now()) {
				return
			}
			a2BgDownload = true
			a.aboutDownload()
		})
	}()
}

// a2OnSettings runs whenever a new settings tree applies.
func (a *App) a2OnSettings(tree map[string]any) {
	g, _ := tree["general"].(map[string]any)
	if g == nil || !truthy(g["autoDownloadUpdates"]) {
		return
	}
	if aboutUpd.status == "update-available" && !aboutUpd.downloading {
		a.a2AutoDownload()
	}
}

// a2Downloaded runs when a download ends; ok when it staged the update.
func (a *App) a2Downloaded(ok bool) bool {
	bg := a2BgDownload
	a2BgDownload = false
	// With the automatic restart on (upd_schedule.go) the restart comes
	// by itself: no notice asking for one.
	if ok && bg && !a.updOnBgDownloaded() {
		a.a2AnnounceReady(aboutUpd.version)
	}
	return a.sw.tab == "about" && (a.sw.win != nil || a.win == nil)
}

// a2ReadyCopy is announceReadyToRestart's copy, in the app's language.
func a2ReadyCopy(lang, version string) (title, body string) {
	switch l := strings.ToLower(lang); {
	case i18n.Traditional(l):
		return "Alma v" + version + " 已下載完成", "重新啟動 Alma 即可完成更新。"
	case strings.HasPrefix(l, "zh"):
		return "Alma v" + version + " 已下载好", "重启 Alma 即可完成更新。"
	case strings.HasPrefix(l, "ja"):
		return "Alma v" + version + " のダウンロードが完了しました", "Alma を再起動すると更新が完了します。"
	case strings.HasPrefix(l, "ko"):
		return "Alma v" + version + " 버전이 준비됐어요", "Alma를 재시작하면 업데이트가 끝나요."
	case strings.HasPrefix(l, "vi"):
		return "Đã tải xong Alma v" + version, "Khởi động lại Alma để hoàn tất cập nhật."
	}
	return "Alma v" + version + " is ready", "Restart Alma to finish updating."
}

// a2SilentCopy is announceSilentInstall's copy.
func a2SilentCopy(lang, version string) (title, body string) {
	switch l := strings.ToLower(lang); {
	case i18n.Traditional(l):
		title = "Alma 正在更新"
		if version != "" {
			title = "Alma 正在更新到 v" + version
		}
		return title, "正在背景安裝，視窗會消失幾秒鐘，安裝完成後會自動重新開啟。"
	case strings.HasPrefix(l, "zh"):
		title = "Alma 正在更新"
		if version != "" {
			title = "Alma 正在更新到 v" + version
		}
		return title, "正在后台安装，窗口会消失几秒钟，装好后自动重新打开。"
	case strings.HasPrefix(l, "ja"):
		title = "Alma を更新中"
		if version != "" {
			title = "Alma を v" + version + " に更新中"
		}
		return title, "バックグラウンドでインストールしています。数秒間ウィンドウが消え、完了後に自動で再起動します。"
	case strings.HasPrefix(l, "ko"):
		title = "Alma 업데이트 중"
		if version != "" {
			title = "Alma를 v" + version + " 버전으로 업데이트하는 중"
		}
		return title, "백그라운드에서 설치하고 있어요. 창이 몇 초 동안 사라졌다가 Alma가 자동으로 다시 열려요."
	case strings.HasPrefix(l, "vi"):
		title = "Alma đang cập nhật"
		if version != "" {
			title = "Alma đang cập nhật lên v" + version
		}
		return title, "Đang cài đặt ở chế độ nền — cửa sổ sẽ biến mất vài giây và Alma sẽ tự mở lại."
	}
	title = "Alma is updating"
	if version != "" {
		title = "Alma is updating to v" + version
	}
	return title, "Installing in the background — the window disappears for a few seconds and Alma reopens by itself."
}

func (a *App) a2AnnounceReady(version string) {
	title, body := a2ReadyCopy(i18n.Catalog(), version)
	_ = hdnShow(mygo.NotificationOptions{Title: title, Body: body, Silent: true}, func() {
		a.update(func() {
			if a.win != nil {
				a.win.Show()
				a.win.Focus()
				// The click asked about the update: the Software Update
				// dialog answers it, whichever view the window is on.
				if aboutUpd.status == "update-downloaded" {
					a.cvOpenUpdater()
				}
			}
		})
	}, func(string) {})
}

// a2AnnounceSilentInstall runs before the quit that installs: true when it
// showed the Windows toast (the caller gives it 400ms).
func a2AnnounceSilentInstall() bool {
	if runtime.GOOS != "windows" || aboutUpd.status != "update-downloaded" {
		return false
	}
	title, body := a2SilentCopy(i18n.Catalog(), aboutUpd.version)
	if hdnShow(mygo.NotificationOptions{Title: title, Body: body, Silent: true}, func() {}, func(string) {}) != nil {
		return false
	}
	time.Sleep(400 * time.Millisecond)
	return true
}
