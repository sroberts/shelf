package library

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/text/unicode/norm"
)

// NormalizePath canonicalizes a filesystem path for storage in the index.
//
// This exists because of a genuine cross-platform hazard rather than tidiness.
// APFS returns filenames decomposed (NFD), while Linux filesystems generally
// hold whatever bytes were written, usually composed (NFC). "Ursula Le Guin"
// written on Linux and read on macOS produces different byte sequences for the
// same name, so a library scanned on both machines would accumulate duplicate
// rows for every book with a non-ASCII character in its path.
//
// Everything stored or compared inside shelf is NFC. The raw OS-native form is
// used only for the actual syscall, which is why callers open files with the
// path the walk gave them, not with this one.
func NormalizePath(p string) string {
	return norm.NFC.String(filepath.Clean(p))
}

// NormalizeString applies the same normalization to metadata text, so that a
// title typed one way matches a title stored the other.
func NormalizeString(s string) string {
	return norm.NFC.String(s)
}

// FoldPath returns a case-folded, normalized form for collision detection.
//
// Case matters here on every platform, not just the case-insensitive ones: the
// device's FAT32 SD card is case-insensitive regardless of the host, so two
// books that differ only in case will collide on the device even when they
// coexist happily on a Linux workstation.
func FoldPath(p string) string {
	return strings.ToLower(NormalizePath(p))
}

// SameFile reports whether two paths refer to the same entry, accounting for
// normalization differences between platforms.
func SameFile(a, b string) bool {
	return NormalizePath(a) == NormalizePath(b)
}

// PruneEmptyDirs removes empty parent directories of path up to, but not including, root.
// It stops when a directory is non-empty, when root is reached, or if path is outside root.
func PruneEmptyDirs(root, path string) {
	if root == "" || path == "" {
		return
	}
	root = NormalizePath(root)
	dir := filepath.Dir(NormalizePath(path))
	for dir != root && withinRoot(root, dir) {
		// os.Remove unlinks a symlink whatever it points at, empty or not,
		// so only a real directory is a candidate: a linked folder in the
		// library is the operator's arrangement, not shelf's to tidy away.
		if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
			break
		}
		// os.Remove only removes empty directories; it fails if non-empty.
		if err := os.Remove(dir); err != nil {
			break
		}
		dir = filepath.Dir(dir)
	}
}

// InRoot reports whether path, once symlinks are resolved, lies strictly
// under root.
//
// The index may hold books outside the library (a scan of another directory
// adds them, and a later scan of the root leaves them alone), so a row's path
// says nothing about where its file is. Anything that removes files on a
// remote caller's say-so checks here first. Symlinks are resolved on root and
// on the file's directory, so a linked folder that leads out of the library
// counts as outside it. The file itself is not resolved: removing a symlink
// removes the link, not what it points at.
func InRoot(root, path string) bool {
	if root == "" || !filepath.IsAbs(path) {
		return false
	}
	clean := NormalizePath(path)
	if clean == NormalizePath(root) || !withinRoot(root, clean) {
		return false
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if os.IsNotExist(err) {
		// Nothing is left on disk to remove, so the lexical check, which
		// passed, is all there is to go on.
		return true
	}
	if err != nil {
		return false
	}
	return withinRoot(realRoot, NormalizePath(dir))
}
