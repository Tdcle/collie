//go:build !windows

package collie

func readAgyPlatformCredentials() []agyOSCredential {
	return nil
}
