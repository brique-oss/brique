/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package filesystem

import "strings"

// windowsLongPathLimit is where the Windows file functions stop accepting a plain path (MAX_PATH, 260, less room
// for a file name in a directory). The os package of Go extends such paths itself; the code that calls Windows
// directly (MoveFileEx, CreateFile) must do it, or a deep instance fails there only.
const windowsLongPathLimit = 248

// WindowsLongPath gives an absolute Windows path the \\?\ form when it is long enough to need it: C:\… becomes
// \\?\C:\…, \\server\share\… becomes \\?\UNC\server\share\…. The \\?\ form takes the path as it is, so "/" are made
// "\" first. A short, relative or already extended path is returned unchanged.
func WindowsLongPath(path string) string {
	if len(path) < windowsLongPathLimit || strings.HasPrefix(path, `\\?\`) || strings.HasPrefix(path, `\\.\`) {
		return path
	}
	normalized := strings.ReplaceAll(path, "/", `\`)
	switch {
	case strings.HasPrefix(normalized, `\\`):
		return `\\?\UNC\` + normalized[2:]
	case len(normalized) >= 3 && normalized[1] == ':' && normalized[2] == '\\':
		return `\\?\` + normalized
	}
	return path
}
