package cli

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/canblmz1/gh-runner-eol/internal/scan"
)

type pinFileEdit struct {
	path          string
	mode          fs.FileMode
	before, after []byte
}

func applyRunnerPins(dir string, pins []scan.Finding, version string) error {
	if len(pins) == 0 {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()

	var edits []pinFileEdit
	for len(pins) > 0 {
		path := pins[0].Path
		end := 1
		for end < len(pins) && pins[end].Path == path {
			end++
		}

		info, err := root.Lstat(path)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("refusing to edit non-regular file %q", path)
		}
		data, err := root.ReadFile(path)
		if err != nil {
			return err
		}
		actual, err := scan.Reader(path, bytes.NewReader(data))
		if err != nil {
			return fmt.Errorf("rescan %q: %w", path, err)
		}
		found := make(map[scan.Finding]bool, len(actual))
		for _, pin := range actual {
			found[pin] = true
		}
		lines := strings.Split(string(data), "\n")
		byPosition := slices.Clone(pins[:end])
		slices.SortFunc(byPosition, func(a, b scan.Finding) int {
			if a.Line != b.Line {
				return b.Line - a.Line
			}
			return b.VersionColumn - a.VersionColumn
		})
		for _, pin := range byPosition {
			if !found[pin] {
				return fmt.Errorf("runner pin changed since scan at %s:%d", path, pin.Line)
			}
			line := lines[pin.Line-1]
			start := pin.VersionColumn - 1
			if start >= len(line) || !strings.HasPrefix(line[start:], pin.Version) {
				return fmt.Errorf("overlapping runner pins at %s:%d", path, pin.Line)
			}
			lines[pin.Line-1] = line[:start] + version + line[start+len(pin.Version):]
		}
		edits = append(edits, pinFileEdit{
			path: path, mode: info.Mode().Perm(), before: data,
			after: []byte(strings.Join(lines, "\n")),
		})
		pins = pins[end:]
	}

	for _, edit := range edits {
		if err := replacePinFile(root, edit); err != nil {
			return fmt.Errorf("apply runner pins in %q: %w", edit.path, err)
		}
	}
	return nil
}

func replacePinFile(root *os.Root, edit pinFileEdit) error {
	temp := filepath.Join(filepath.Dir(edit.path), ".runner-eol-"+rand.Text())
	file, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer root.Remove(temp)
	if _, err := file.Write(edit.after); err != nil {
		file.Close()
		return err
	}
	if err := file.Chmod(edit.mode); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	info, err := root.Lstat(edit.path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != edit.mode {
		return fmt.Errorf("file type or permissions changed since scan")
	}
	current, err := root.ReadFile(edit.path)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, edit.before) {
		return fmt.Errorf("file contents changed during apply")
	}
	return root.Rename(temp, edit.path)
}
