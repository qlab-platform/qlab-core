package access

import (
	"bytes"
	"image/png"
	"testing"
)

func TestAdministratorAvatar(t *testing.T) {
	if avatarName("qlab.test") != "0e4388c33d9dadac653b348e7e716439" {
		t.Fatal("Forgejo avatar filename mismatch")
	}
	if _, err := png.Decode(bytes.NewReader(administratorPNG)); err != nil {
		t.Fatal(err)
	}
}
