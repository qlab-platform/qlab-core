package config

import (
	"bytes"
	"errors"
	"io"

	"gopkg.in/yaml.v3"
)

func Decode(b []byte, v any) error {
	d := yaml.NewDecoder(bytes.NewReader(b))
	d.KnownFields(true)
	if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		return errors.New("invalid or duplicate YAML fields")
	}
	return nil
}
