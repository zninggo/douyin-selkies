package media

// SupportsHEVCHardware reports whether the player can decode HEVC in hardware.
// In a headless/streaming container the browser decodes, so this is false.
func SupportsHEVCHardware() bool { return false }
