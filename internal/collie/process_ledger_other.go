//go:build !linux

package collie

func readHostBootID() string               { return "" }
func readProcStartTime(int) (uint64, bool) { return 0, false }
func killOrphanProcess(int)                {}
