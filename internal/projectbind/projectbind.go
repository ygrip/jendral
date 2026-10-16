package projectbind

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/pelletier/go-toml/v2"
)

type File struct {
	Org string `toml:"org"`
}

func Path(dir string) string { return filepath.Join(dir, ".jendral.toml") }
func Load(dir string) (File, error) {
	data, err := os.ReadFile(Path(dir))
	if os.IsNotExist(err) {
		return File{}, nil
	}
	if err != nil {
		return File{}, err
	}
	var f File
	if err := toml.Unmarshal(data, &f); err != nil {
		return File{}, fmt.Errorf("parse repository binding: %w", err)
	}
	return f, nil
}
func Save(dir, org string) error {
	if org == "" {
		return fmt.Errorf("organization is required")
	}
	data, err := toml.Marshal(File{Org: org})
	if err != nil {
		return err
	}
	return atomicWrite(Path(dir), data)
}
func Remove(dir string) error {
	err := os.Remove(Path(dir))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
func atomicWrite(path string, data []byte) error {
	temp, err := os.CreateTemp(filepath.Dir(path), ".jendral-*")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer os.Remove(name)
	if err := temp.Chmod(0600); err != nil {
		temp.Close()
		return err
	}
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
