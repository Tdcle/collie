//go:build windows

package collie

import (
	"syscall"
	"unsafe"
)

const (
	winCredTypeGeneric   = 1
	maxWinCredBlobBytes  = 1 << 20
)

var (
	advapi32DLL   = syscall.NewLazyDLL("advapi32.dll")
	procCredReadW = advapi32DLL.NewProc("CredReadW")
	procCredFree  = advapi32DLL.NewProc("CredFree")
)

// winCredentialW mirrors Win32 CREDENTIALW (wincred.h) without CGO.
type winCredentialW struct {
	Flags              uint32
	Type               uint32
	TargetName         *uint16
	Comment            *uint16
	LastWritten        syscall.Filetime
	CredentialBlobSize uint32
	CredentialBlob     *byte
	Persist            uint32
	AttributeCount     uint32
	Attributes         uintptr
	TargetAlias        *uint16
	UserName           *uint16
}

func readAgyPlatformCredentials() []agyOSCredential {
	var out []agyOSCredential
	for _, target := range []string{"gemini:antigravity", "gemini:antigravity-cli"} {
		if cred, ok := readWindowsGenericCredential(target); ok {
			out = append(out, cred)
		}
	}
	return out
}

func readWindowsGenericCredential(target string) (agyOSCredential, bool) {
	if procCredReadW.Find() != nil || procCredFree.Find() != nil {
		return agyOSCredential{}, false
	}
	ptr, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return agyOSCredential{}, false
	}
	var cred *winCredentialW
	r1, _, _ := procCredReadW.Call(
		uintptr(unsafe.Pointer(ptr)),
		winCredTypeGeneric,
		0,
		uintptr(unsafe.Pointer(&cred)),
	)
	if r1 == 0 || cred == nil {
		return agyOSCredential{}, false
	}
	defer procCredFree.Call(uintptr(unsafe.Pointer(cred)))

	if cred.CredentialBlobSize == 0 || cred.CredentialBlobSize > maxWinCredBlobBytes || cred.CredentialBlob == nil {
		return agyOSCredential{}, false
	}
	src := unsafe.Slice(cred.CredentialBlob, int(cred.CredentialBlobSize))
	blob := make([]byte, len(src))
	copy(blob, src)
	if !agyBlobNonEmpty(blob) {
		return agyOSCredential{}, false
	}
	return agyOSCredential{
		Target:      target,
		LastWritten: cred.LastWritten.Nanoseconds(),
		Blob:        blob,
	}, true
}
