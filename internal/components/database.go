package components

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

const secret = "/etc/qlab/postgres.password"

func password() (string, error) {
	info, err := os.Lstat(secret)
	if err != nil {
		return "", err
	}
	if info.Mode() != 0600 || info.Sys().(*syscall.Stat_t).Uid != 0 || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		return "", errors.New("expected root-owned regular password file with mode 0600")
	}
	data, err := os.ReadFile(secret)
	if err != nil {
		return "", err
	}
	value := strings.TrimSpace(string(data))
	if _, err := hex.DecodeString(value); err != nil || len(value) != 64 {
		return "", errors.New("invalid PostgreSQL password file")
	}
	return value, nil
}

func login(pass string) bool {
	cmd := exec.Command("psql", "-Xw", "-h", "127.0.0.1", "-p", "5432", "-U", "qlab", "-d", "qlab", "-Atc", "SELECT current_user = pg_get_userbyid(datdba) FROM pg_database WHERE datname=current_database()")
	cmd.Env = []string{"PGPASSWORD=" + pass, "PGCONNECT_TIMEOUT=5"}
	out, err := cmd.Output()
	return err == nil && strings.TrimSpace(string(out)) == "t"
}

func databaseReady() bool {
	pass, err := password()
	return err == nil && login(pass)
}

func sql(query string) (string, error) {
	cmd := exec.Command("runuser", "-u", "postgres", "--", "psql", "--cluster", "16/main", "-XwAt", "-v", "ON_ERROR_STOP=1", "-d", "postgres")
	cmd.Dir = "/"
	cmd.Stdin = strings.NewReader(query)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("postgresql 16/main: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

func setupDatabase() error {
	role, err := sql("SELECT rolname FROM pg_roles WHERE rolname='qlab';")
	if err != nil {
		return err
	}
	owner, err := sql("SELECT pg_get_userbyid(datdba) FROM pg_database WHERE datname='qlab';")
	if err != nil {
		return err
	}
	if owner != "" && owner != "qlab" {
		return errors.New("database qlab already has another owner")
	}
	pass, err := password()
	if os.IsNotExist(err) {
		if role != "" {
			return errors.New("existing role qlab without managed password")
		}
		var b [32]byte
		if _, err = rand.Read(b[:]); err != nil {
			return err
		}
		pass = hex.EncodeToString(b[:])
		f, err := os.CreateTemp("/etc/qlab", ".password-*")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		_, err = f.WriteString(pass + "\n")
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		if err = os.Link(f.Name(), secret); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if role == "" {
		if _, err = sql("CREATE ROLE qlab LOGIN PASSWORD '" + pass + "';"); err != nil {
			return err
		}
	}
	if owner == "" {
		if _, err = sql("CREATE DATABASE qlab OWNER qlab;"); err != nil {
			return err
		}
	}
	if !login(pass) {
		return errors.New("qlab login or ownership check failed on localhost:5432")
	}
	return nil
}
