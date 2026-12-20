package filesystem

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func CheckFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}

	if !info.Mode().IsRegular() || info.Size() == 0 {
		return fmt.Errorf("file %s is empty", info.Name())
	}
	return nil
}

func CheckDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("expected a directory at %q", path)
	}
	return nil
}

func LocalFilename(name, suffix string) bool {
	return filepath.IsLocal(name) && !strings.ContainsAny(name, "/\\") && strings.HasSuffix(name, suffix)
}
