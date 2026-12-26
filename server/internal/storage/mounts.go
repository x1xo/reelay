package storage

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const MountDataDir = "reelay"

var ErrMountOffline = errors.New("storage mount offline")

// ResolveMountPoint returns the canonical path of an existing directory and, unless
// allowNonMount is set for tests, requires that path to be a real Linux mount point.
func ResolveMountPoint(path string, allowNonMount bool) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("mount path is required")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve mount path: %w", err)
	}
	canonical, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("mount path does not exist: %w", err)
	}
	info, err := os.Stat(canonical)
	if err != nil {
		return "", fmt.Errorf("stat mount path: %w", err)
	}
	if !info.IsDir() {
		return "", errors.New("mount path is not a directory")
	}
	if filepath.Clean(canonical) == string(filepath.Separator) {
		return "", errors.New("filesystem root cannot be used as a storage mount")
	}
	if !allowNonMount && !IsMountPoint(canonical) {
		return "", errors.New("path is not a Linux mount point; mount the USB drive first")
	}
	return canonical, nil
}

// IsMountPoint reports whether path is currently a mount point on Linux.
func IsMountPoint(path string) bool {
	target := filepath.Clean(path)
	if abs, err := filepath.Abs(target); err == nil {
		target = filepath.Clean(abs)
	}
	if evaluated, err := filepath.EvalSymlinks(target); err == nil {
		target = filepath.Clean(evaluated)
	}
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		if unescapeMountInfo(fields[4]) == target {
			return true
		}
	}
	return false
}

// MountDataRoot returns the Reelay-managed directory inside a mount point.
func MountDataRoot(mountPath string) string {
	return filepath.Join(filepath.Clean(mountPath), MountDataDir)
}

// CreateMountStore validates a mount point, creates its Reelay directory layout,
// and returns the canonical mount path plus its storage handle.
func CreateMountStore(mountPath string, allowNonMount bool) (string, *Store, error) {
	canonical, err := ResolveMountPoint(mountPath, allowNonMount)
	if err != nil {
		return "", nil, err
	}
	store, err := New(MountDataRoot(canonical))
	if err != nil {
		return "", nil, fmt.Errorf("initialize Reelay storage on mount: %w", err)
	}
	return canonical, store, nil
}

// OpenMountStore opens an existing Reelay directory layout on a currently available mount.
func OpenMountStore(mountPath string, allowNonMount bool) (*Store, error) {
	canonical, err := ResolveMountPoint(mountPath, allowNonMount)
	if err != nil {
		return nil, ErrMountOffline
	}
	store, err := Open(MountDataRoot(canonical))
	if err != nil {
		return nil, ErrMountOffline
	}
	return store, nil
}

func unescapeMountInfo(s string) string {
	replacer := strings.NewReplacer(
		`\040`, " ",
		`\011`, "\t",
		`\012`, "\n",
		`\134`, `\`,
	)
	return replacer.Replace(s)
}
