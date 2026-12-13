package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/godbus/dbus/v5"
)

type linuxTestKeyring struct {
	memoryCredentials
	unavailable bool
}

func (k *linuxTestKeyring) get() (string, error) {
	if k.unavailable {
		return "", dbus.Error{Name: "org.freedesktop.DBus.Error.ServiceUnknown"}
	}
	return k.memoryCredentials.get()
}

func (k *linuxTestKeyring) save(token string) error {
	if k.unavailable {
		return dbus.Error{Name: "org.freedesktop.DBus.Error.ServiceUnknown"}
	}
	return k.memoryCredentials.save(token)
}

func (k *linuxTestKeyring) remove() error {
	_, err := k.get()
	if err != nil && !errors.Is(err, errNoCredential) {
		return err
	}
	return k.memoryCredentials.remove()
}

func TestLinuxCredentialFileFallback(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, credentialFile)
	var warnings strings.Builder
	native := &linuxTestKeyring{unavailable: true}
	store := platformCredentials(native, dir, &warnings)
	token := "dcx_cli_" + fakeSecret(t)
	if err := store.save(token); err != nil {
		t.Fatal("Linux fallback failed")
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode().Perm() != 0600 || !strings.Contains(warnings.String(), "権限 600") {
		t.Fatal("Linux fallback did not create a private file and issue a warning")
	}
	assertNoSecrets(t, warnings.String(), token)
	if key, err := store.get(); err != nil || key != token {
		t.Fatal("could not read Linux fallback credential")
	}
	native.unavailable = false
	native.saveErr = errors.New("store locked")
	if err := store.save("dcx_cli_" + fakeSecret(t)); err == nil {
		t.Fatal("Linux fallback was used even though Secret Service was present")
	}
	if err := store.remove(); err != nil {
		t.Fatal("Linux credentials could not be removed")
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("fallback credential still exists")
	}
}
