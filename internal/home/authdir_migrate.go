package home

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// MigrateAuthDirIfNeeded copies ~/.cli-proxy-api to ~/.phoenix-proxy when the
// modern directory is missing and the legacy directory exists. Copy only; never move.
func MigrateAuthDirIfNeeded(home string) (bool, error) {
	if home == "" {
		return false, nil
	}
	modern := filepath.Join(home, ".phoenix-proxy")
	legacy := filepath.Join(home, ".cli-proxy-api")
	if st, err := os.Stat(modern); err == nil && st.IsDir() {
		return false, nil
	} else if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	if _, err := os.Stat(legacy); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if err := copyDir(legacy, modern); err != nil {
		return false, err
	}
	return true, nil
}

func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return copyFile(path, target, info.Mode())
	})
}

func copyFile(src, dst string, mode fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode.Perm())
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Close()
}
