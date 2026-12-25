//go:build !windows

package winconsole

// SetTitle is a no-op on non-Windows platforms.
func SetTitle(_ string) error {
	return nil
}
