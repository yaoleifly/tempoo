package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Where Alma for the phone comes from: Settings → About's Mobile app row,
// and the pairing panel of Remote access (settings_mobilerelay.go).

// Both addresses stay as they are across releases. alma.now/android goes on
// to the newest APK (scripts/build-website-redirects.mjs).
const (
	mobileAppIOSURL     = "https://testflight.apple.com/join/rSzrhtBH"
	mobileAppAndroidURL = "https://alma.now/android"
)

// mobileAppURL is the download of the app for platform, "ios" or "android".
func mobileAppURL(platform string) string {
	if platform == "ios" {
		return mobileAppIOSURL
	}
	return mobileAppAndroidURL
}

// The two systems' marks (Simple Icons, CC0).
var (
	mobileAppApple   = svgLit(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="currentColor"><path d="M12.152 6.896c-.948 0-2.415-1.078-3.96-1.04-2.04.027-3.91 1.183-4.961 3.014-2.117 3.675-.546 9.103 1.519 12.09 1.013 1.454 2.208 3.09 3.792 3.039 1.52-.065 2.09-.987 3.935-.987 1.831 0 2.35.987 3.96.948 1.637-.026 2.676-1.48 3.676-2.948 1.156-1.688 1.636-3.325 1.662-3.415-.039-.013-3.182-1.221-3.22-4.857-.026-3.04 2.48-4.494 2.597-4.559-1.429-2.09-3.623-2.324-4.39-2.376-2-.156-3.675 1.09-4.61 1.09zM15.53 3.83c.843-1.012 1.4-2.427 1.245-3.83-1.207.052-2.662.805-3.532 1.818-.78.896-1.454 2.338-1.273 3.714 1.338.104 2.715-.688 3.559-1.701"/></svg>`)
	mobileAppAndroid = svgLit(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="currentColor"><path d="M18.4395 5.5586c-.675 1.1664-1.352 2.3318-2.0274 3.498-.0366-.0155-.0742-.0286-.1113-.043-1.8249-.6957-3.484-.8-4.42-.787-1.8551.0185-3.3544.4643-4.2597.8203-.084-.1494-1.7526-3.021-2.0215-3.4864a1.1451 1.1451 0 0 0-.1406-.1914c-.3312-.364-.9054-.4859-1.379-.203-.475.282-.7136.9361-.3886 1.5019 1.9466 3.3696-.0966-.2158 1.9473 3.3593.0172.031-.4946.2642-1.3926 1.0177C2.8987 12.176.452 14.772 0 18.9902h24c-.119-1.1108-.3686-2.099-.7461-3.0683-.7438-1.9118-1.8435-3.2928-2.7402-4.1836a12.1048 12.1048 0 0 0-2.1309-1.6875c.6594-1.122 1.312-2.2559 1.9649-3.3848.2077-.3615.1886-.7956-.0079-1.1191a1.1001 1.1001 0 0 0-.8515-.5332c-.5225-.0536-.9392.3128-1.0488.5449zm-.0391 8.461c.3944.5926.324 1.3306-.1563 1.6503-.4799.3197-1.188.0985-1.582-.4941-.3944-.5927-.324-1.3307.1563-1.6504.4727-.315 1.1812-.1086 1.582.4941zM7.207 13.5273c.4803.3197.5506 1.0577.1563 1.6504-.394.5926-1.1038.8138-1.584.4941-.48-.3197-.5503-1.0577-.1563-1.6504.4008-.6021 1.1087-.8106 1.584-.4941z"/></svg>`)
)

// mobileAppW is the download popover's width.
const mobileAppW = 224

// mobileAppPop is one app's download popover. Its QR is made when it is
// first opened.
type mobileAppPop struct {
	open bool
	pres presence
	qr   ui.ImageSource
}

// mobileAppRow offers Alma for iPhone and for Android: a button each, which
// opens the QR to scan and the link to the download.
func mobileAppRow(c *ui.Context, p *theme.Palette, ios, android *mobileAppPop) ui.Element {
	T := i18n.T
	return a2Mark(c, p, mobileAppAnchor, sRow(c.Key("mobile-app"), p, T("settings.about.mobileApp", "Mobile app"), "", func() {
		mobileAppButton(c, p, ios, "ios", mobileAppApple, "iPhone",
			T("settings.mobileRelay.appQrIOS", "Scan to install Alma for iPhone"), T("settings.about.openTestFlight", "Open TestFlight"))
		mobileAppButton(c, p, android, "android", mobileAppAndroid, "Android",
			T("settings.mobileRelay.appQrAndroid", "Scan to download Alma for Android"), T("settings.about.downloadAPK", "Download APK"))
	}))
}

// mobileAppAnchor is the row, for the settings search.
const mobileAppAnchor = "settings-about-mobile-app"

func mobileAppButton(c *ui.Context, p *theme.Palette, st *mobileAppPop, id string, icon *ui.SVG, label, scan, get string) {
	b := sButtonIcon(c.Key("mobile-"+id), p, btnOutline, icon, false, label, false)
	if b.Clicked() {
		st.open = !st.open
	}
	open := st.open
	shown := st.pres.shown(open)
	if !shown {
		return
	}
	if st.qr == nil {
		st.qr = mobileRelayQRImage(mobileAppURL(id))
	}
	ui.PopoverBase(c.Key("mobile-pop-"+id), b, &shown, func(panel ui.Element) {
		panel.AttachTo(b, ui.AnchorBottomEnd, ui.AnchorTopEnd).Margin(sgStep4, 0, 0, 0)
		st.pres.radix(panel, open, 0, -slide, 1, 0)
		menuPanel(panel, p, mobileAppW).Padding(sgStep12).Gap(sgStep10)
		panel.Children(func() {
			if st.qr != nil {
				mobileQRBox(ui.Box(c), p).FillWidth().Padding(sgStep8).Children(func() {
					ui.Image(c, st.qr).FillWidth().AspectRatio(1).Fit(ui.Contain)
				})
				ui.Text(c, scan).FillWidth().FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).TextAlign(ui.Center)
			}
			if sButton(c.Key("get"), p, btnOutline, get, false).FillWidth().Clicked() && open {
				c.OpenURL(mobileAppURL(id))
				st.open = false
			}
		})
	})
	if open && !shown {
		st.open = false
	}
}

// mobileQRBox is the ground a QR sits on. It is white in the dark themes too,
// since a camera reads dark on light, and there its border is white as well: a
// dark one lets the white show through along its outer edge.
func mobileQRBox(b ui.Element, p *theme.Palette) ui.Element {
	white := ui.Hex("#ffffff")
	border := p.Border
	if p.Dark {
		border = white
	}
	return b.Radius(swCardRadius).Background(white).Border(1, border)
}
