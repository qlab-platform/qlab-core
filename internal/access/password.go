package access

import (
	"bufio"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"golang.org/x/crypto/argon2"
	"golang.org/x/term"
	"os"
)

func HashPassword() error {
	var password []byte
	var err error
	if term.IsTerminal(0) {
		fmt.Fprint(os.Stderr, "Password: ")
		password, err = term.ReadPassword(0)
		fmt.Fprintln(os.Stderr)
	} else {
		var more bool
		password, more, err = bufio.NewReader(os.Stdin).ReadLine()
		if more {
			return fmt.Errorf("password too long")
		}
	}
	if err != nil {
		return err
	}
	if len(password) < 12 {
		return fmt.Errorf("minimum 12 bytes")
	}
	fmt.Println(passwordHash(password))
	return nil
}

func passwordHash(password []byte) string {
	salt := make([]byte, 16)
	rand.Read(salt)
	encode := base64.RawStdEncoding.EncodeToString
	return fmt.Sprintf("$argon2id$v=19$m=65536,t=3,p=2$%s$%s", encode(salt), encode(argon2.IDKey(password, salt, 3, 65536, 2, 32)))
}
