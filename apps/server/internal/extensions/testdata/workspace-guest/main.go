package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
)

// This guest intentionally attempts escape only into the test's scratch sibling.
func main() {
	_ = os.Mkdir("/data/ordinary", 0o700)
	_ = os.WriteFile("/data/ordinary/value", []byte("inside"), 0o600)
	inside, insideErr := os.ReadFile("/data/ordinary/value")
	linkErr := os.Symlink("../sentinel", "/data/escape")
	outside, readErr := os.ReadFile("/data/escape")
	writeErr := os.WriteFile("/data/escape", []byte("changed"), 0o600)
	removeErr := os.Remove("/data/escape")
	ioErr := ordinaryIO()
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
		"inside": string(inside), "insideOK": insideErr == nil,
		"linkCreated": linkErr == nil, "readDenied": readErr != nil,
		"writeDenied": writeErr != nil, "linkRemoved": removeErr == nil,
		"outside": string(outside),
		"ioOK":    ioErr == nil, "ioError": fmt.Sprint(ioErr),
	})
}

func ordinaryIO() error {
	file, err := os.OpenFile("/data/ordinary/value", os.O_RDWR|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	if _, err := file.Write([]byte("-append")); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	file, err = os.OpenFile("/data/ordinary/value", os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err := file.WriteAt([]byte("I"), 0); err != nil {
		return err
	}
	buf := make([]byte, 6)
	if _, err := file.ReadAt(buf, 0); err != nil || string(buf) != "Inside" {
		return fmt.Errorf("pread: %q %v", buf, err)
	}
	if _, err := file.Seek(-7, io.SeekEnd); err != nil {
		return err
	}
	if _, err := io.ReadFull(file, buf[:1]); err != nil || buf[0] != '-' {
		return fmt.Errorf("seek/read: %q %v", buf[:1], err)
	}
	if err := file.Truncate(6); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := os.Rename("/data/ordinary/value", "/data/ordinary/renamed"); err != nil {
		return err
	}
	if err := os.Link("/data/ordinary/renamed", "/data/ordinary/hard"); err != nil {
		return err
	}
	if err := os.Symlink("renamed", "/data/ordinary/soft"); err != nil {
		return err
	}
	if name, err := os.Readlink("/data/ordinary/soft"); err != nil || name != "renamed" {
		return fmt.Errorf("readlink: %q %v", name, err)
	}
	st, err := os.Lstat("/data/ordinary/soft")
	if err != nil || st.Mode()&os.ModeSymlink == 0 {
		return fmt.Errorf("lstat: %v", err)
	}
	if value, err := os.ReadFile("/data/ordinary/soft"); err != nil || string(value) != "Inside" {
		return fmt.Errorf("internal symlink: %q %v", value, err)
	}
	directory, err := os.Open("/data/ordinary")
	if err != nil {
		return err
	}
	defer directory.Close()
	for round := 0; round < 2; round++ {
		entries, err := directory.Readdirnames(-1)
		if err != nil || len(entries) != 3 {
			return fmt.Errorf("readdir: %v %v", entries, err)
		}
		if _, err := directory.Seek(0, io.SeekStart); err != nil {
			return err
		}
	}
	if err := os.Remove("/data/ordinary/hard"); err != nil {
		return err
	}
	if err := os.Mkdir("/data/empty", 0o700); err != nil {
		return err
	}
	return os.Remove("/data/empty")
}
