package main

import (
	"os"
	"path/filepath"
	"strings"
)

// containedPath resolves p and returns it only when it is a regular file inside
// root. Both sides are resolved through symlinks first, so a link inside root
// cannot be used to reach a file outside it. "" means "not allowed".
//
// Use this for any path that comes from data outside the program: gamelist.xml
// entries, Polycade's metadata, store manifests and so on.
//
// The returned path is the caller's path, not EvalSymlinks' result: on Windows
// EvalSymlinks returns a case-normalised long path (RUNNER~1 becomes
// runneradmin), which would make served paths differ from the ones the caller
// built. Containment is checked on the resolved paths.
func containedPath(root, p string) string {
	if root == "" || p == "" {
		return ""
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return ""
	}
	realPath, err := filepath.EvalSymlinks(p)
	if err != nil {
		return ""
	}
	rel, err := filepath.Rel(realRoot, realPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return ""
	}
	st, err := os.Stat(realPath)
	if err != nil || !st.Mode().IsRegular() {
		return ""
	}
	return filepath.Clean(p)
}
