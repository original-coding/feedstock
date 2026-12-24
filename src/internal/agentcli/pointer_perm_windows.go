//go:build windows

package agentcli

func checkPointerPermissions(dir, file string) error {
	// Windows uses the current-user ACL set by the installer; Go cannot cheaply validate the
	// ACL without x/sys/windows, so the structural checks (symlink/regular/absolute) suffice.
	return nil
}
