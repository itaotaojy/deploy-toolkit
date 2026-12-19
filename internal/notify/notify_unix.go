//go:build !windows

package notify

func showMessageBox(ok bool, title, body string) {
	showToast(ok, title, body)
}
