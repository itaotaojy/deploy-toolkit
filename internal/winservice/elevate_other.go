//go:build !windows

package winservice

// RunElevated 非 Windows 平台不支持 UAC 提权。
func RunElevated(string, []string) (uint32, error) { return 0, ErrUnsupported }
