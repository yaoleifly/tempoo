package app

import "github.com/egoist/mygo/ui"

// toast.warning and toast.info, as PluginNotificationListener raises them
// (the Toaster has no richColors, so they take the plain sonner colours of
// toast.go and differ only by sonner's icon).
const (
	szToastWarning toastKind = 100 + iota
	szToastInfo
)

// sonner's WarningIcon (24×24 viewBox) and InfoIcon (20×20), drawn 20×20
// in currentColor.
var (
	szSonnerWarning = svgLit(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="currentColor" height="20" width="20"><path fill-rule="evenodd" d="M9.401 3.003c1.155-2 4.043-2 5.197 0l7.355 12.748c1.154 2-.29 4.5-2.599 4.5H4.645c-2.309 0-3.752-2.5-2.598-4.5L9.4 3.003zM12 8.25a.75.75 0 01.75.75v3.75a.75.75 0 01-1.5 0V9a.75.75 0 01.75-.75zm0 8.25a.75.75 0 100-1.5.75.75 0 000 1.5z" clip-rule="evenodd"/></svg>`)
	szSonnerInfo    = svgLit(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 20 20" fill="currentColor" height="20" width="20"><path fill-rule="evenodd" d="M18 10a8 8 0 11-16 0 8 8 0 0116 0zm-7-4a1 1 0 11-2 0 1 1 0 012 0zM9 9a.75.75 0 000 1.5h.253a.25.25 0 01.244.304l-.459 2.066A1.75 1.75 0 0010.747 15H11a.75.75 0 000-1.5h-.253a.25.25 0 01-.244-.304l.459-2.066A1.75 1.75 0 009.253 9H9z" clip-rule="evenodd"/></svg>`)
)

// szToastIcon is toastIcon for the kinds toast.go does not know.
func szToastIcon(k toastKind) *ui.SVG {
	switch k {
	case szToastWarning:
		return szSonnerWarning
	case szToastInfo:
		return szSonnerInfo
	}
	return nil
}

// szPlToastKind maps a plugin notification's type: 'info' and anything
// unknown are toast.info.
func szPlToastKind(kind string) toastKind {
	switch kind {
	case "success":
		return toastSuccess
	case "error":
		return toastError
	case "warning":
		return szToastWarning
	}
	return szToastInfo
}
