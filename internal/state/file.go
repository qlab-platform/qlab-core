package state

import (
	"os"
	"path/filepath"
)

func Save(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	end := f.Close()
	if err != nil {
		return err
	}
	if end != nil {
		return end
	}
	return os.Rename(f.Name(), path)
}
