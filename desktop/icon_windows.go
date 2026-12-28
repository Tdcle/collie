//go:build windows

package main

import (
	_ "embed"
	"fmt"
	"unsafe"
)

//go:embed assets/collie.ico
var embeddedCollieICO []byte

type iconSet struct {
	big   uintptr
	small uintptr
	tray  uintptr
}

func (s *iconSet) destroy() {
	if s.big != 0 {
		procDestroyIcon.Call(s.big)
		s.big = 0
	}
	if s.small != 0 {
		procDestroyIcon.Call(s.small)
		s.small = 0
	}
	if s.tray != 0 {
		procDestroyIcon.Call(s.tray)
		s.tray = 0
	}
}

func metricForDPI(index int, dpi uint32, fallback int) int {
	if dpi > 0 && procGetSystemMetricsForDpi.Find() == nil {
		v, _, _ := procGetSystemMetricsForDpi.Call(uintptr(index), uintptr(dpi))
		if v > 0 {
			return int(v)
		}
	}
	v, _, _ := procGetSystemMetrics.Call(uintptr(index))
	if v > 0 {
		return int(v)
	}
	return fallback
}

func createIconFromICO(sizePx int) (uintptr, error) {
	entries, err := ParseICOEntries(embeddedCollieICO)
	if err != nil {
		return 0, err
	}
	entry, err := SelectICOEntry(entries, sizePx)
	if err != nil {
		return 0, err
	}
	const lrDefaultColor = 0x00000000
	hIcon, _, callErr := procCreateIconFromResourceEx.Call(
		uintptr(unsafe.Pointer(&entry.Data[0])),
		uintptr(entry.Size),
		1,          // fIcon = TRUE
		0x00030000, // dwVer
		uintptr(sizePx),
		uintptr(sizePx),
		lrDefaultColor,
	)
	if hIcon == 0 {
		return 0, fmt.Errorf("CreateIconFromResourceEx(%dpx) failed: %w", sizePx, callErr)
	}
	return hIcon, nil
}

func loadAppIcons(dpi uint32) iconSet {
	bigPx := metricForDPI(smCxIcon, dpi, 32)
	smallPx := metricForDPI(smCxSmIcon, dpi, 16)
	var set iconSet
	if h, err := createIconFromICO(bigPx); err == nil {
		set.big = h
	}
	if h, err := createIconFromICO(smallPx); err == nil {
		set.small = h
	}
	if h, err := createIconFromICO(smallPx); err == nil {
		set.tray = h
	}
	return set
}
