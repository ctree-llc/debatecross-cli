package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/godbus/dbus/v5"
)

const credentialFile = "credentials"

type linuxCredentials struct {
	native credentialStore
	dir    string
	stderr io.Writer
}

func platformCredentials(native credentialStore, dir string, stderr io.Writer) credentialStore {
	return linuxCredentials{native: native, dir: dir, stderr: stderr}
}

func secretServiceUnavailable(err error) bool {
	var busError dbus.Error
	if errors.As(err, &busError) {
		return busError.Name == "org.freedesktop.DBus.Error.ServiceUnknown" ||
			busError.Name == "org.freedesktop.DBus.Error.NameHasNoOwner" ||
			busError.Name == "org.freedesktop.DBus.Error.Spawn.ServiceNotFound"
	}
	var launchError *exec.ExitError
	return errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) ||
		errors.Is(err, syscall.ECONNREFUSED) ||
		(os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" && errors.As(err, &launchError))
}

func (s linuxCredentials) get() (string, error) {
	token, err := s.native.get()
	if !errors.Is(err, errNoCredential) && !secretServiceUnavailable(err) {
		return token, err
	}

	path := filepath.Join(s.dir, credentialFile)
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return "", errNoCredential
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return "", errCredential
	}
	data, err := os.ReadFile(path)
	return string(data), err
}

func (s linuxCredentials) save(token string) error {
	err := s.native.save(token)
	if !secretServiceUnavailable(err) {
		if err != nil {
			return err
		}
		return s.removeFile()
	}
	if err := writePrivateFile(s.dir, credentialFile, []byte(token)); err != nil {
		return err
	}
	fmt.Fprintln(s.stderr, "Secret Service が利用できないため、端末キーを設定ディレクトリの credentials（権限 600）に保存しました。")
	return nil
}

func (s linuxCredentials) remove() error {
	err := s.native.remove()
	if secretServiceUnavailable(err) {
		err = nil
	}
	return errors.Join(err, s.removeFile())
}

func (s linuxCredentials) removeFile() error {
	err := os.Remove(filepath.Join(s.dir, credentialFile))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
