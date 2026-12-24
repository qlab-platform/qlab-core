package base

import (
	"fmt"
	"os"
	"syscall"
)

// Parents precede children so a symlink is rejected before descent.
type directory struct {
	path string
	mode os.FileMode
}

var layout = []directory{
	{"etc", 0}, {"etc/qlab", 0750},
	{"var", 0}, {"var/lib", 0}, {"var/lib/qlab", 0750},
	{"var/log", 0}, {"var/log/qlab", 0750},
}

const config = "etc/qlab/qlab.json"
const defaults = "{\n  \"data_dir\": \"/var/lib/qlab\",\n  \"log_dir\": \"/var/log/qlab\"\n}\n"

type Change struct {
	Action, Path string
	Mode         os.FileMode
}

func Plan(root *os.Root) ([]Change, error) {
	var changes []Change
	for _, d := range layout {
		info, err := root.Lstat(d.path)
		switch {
		case os.IsNotExist(err) && d.mode != 0:
			changes = append(changes, Change{"mkdir", d.path, d.mode})
		case err != nil:
			return nil, err
		case !info.IsDir():
			return nil, fmt.Errorf("%s: expected directory", d.path)
		case info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()):
			return nil, fmt.Errorf("%s: unexpected owner", d.path)
		case d.mode != 0 && info.Mode()&(os.ModePerm|os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != d.mode:
			changes = append(changes, Change{"chmod", d.path, d.mode})
		}
	}
	info, err := root.Lstat(config)
	switch {
	case os.IsNotExist(err):
		changes = append(changes, Change{"create", config, 0640})
	case err != nil:
		return nil, err
	case !info.Mode().IsRegular():
		return nil, fmt.Errorf("%s: expected regular file", config)
	case info.Sys().(*syscall.Stat_t).Nlink != 1 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()):
		return nil, fmt.Errorf("%s: unexpected owner or hard link", config)
	case info.Mode() != 0640:
		changes = append(changes, Change{"chmod", config, 0640})
	}
	return changes, nil
}

func Apply(root *os.Root, changes []Change) error {
	for _, c := range changes {
		switch c.Action {
		case "mkdir":
			if err := root.Mkdir(c.Path, c.Mode); err != nil {
				return err
			}
		case "create":
			if err := createConfig(root); err != nil {
				return err
			}
		case "chmod":
		default:
			return fmt.Errorf("unknown operation %q", c.Action)
		}
		if err := root.Chmod(c.Path, c.Mode); err != nil {
			return err
		}
	}
	return nil
}

// Publish complete defaults without replacing an operator's file.
func createConfig(root *os.Root) error {
	tmp := fmt.Sprintf("%s.tmp.%d", config, os.Getpid())
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, err = f.WriteString(defaults)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return root.Link(tmp, config)
}
