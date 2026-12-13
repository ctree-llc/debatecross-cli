package main

import (
	"errors"
	"io"
	"regexp"

	"github.com/zalando/go-keyring"
)

const (
	keyringService = "com.debatecross.dcx"
	keyringAccount = "personal-cli"
)

var (
	errNoCredential = keyring.ErrNotFound
	errCredential   = errors.New("端末キーを資格情報ストアで扱えませんでした。")
	// CLI keys use the prefix in design §2.2. Validate even keys loaded from disk
	// before using them as header values.
	validToken       = regexp.MustCompile(`^dcx_cli_[A-Za-z0-9_-]+$`)
	validTokenInText = regexp.MustCompile(`dcx_cli_[A-Za-z0-9_-]+`)
)

type credentialStore interface {
	get() (string, error)
	save(string) error
	remove() error
}

type osKeyring struct{}

func (osKeyring) get() (string, error) {
	return keyring.Get(keyringService, keyringAccount)
}

func (k osKeyring) save(token string) error {
	if err := keyring.Set(keyringService, keyringAccount, token); err != nil {
		return err
	}
	// Some Keychain failures go to the interactive child's stderr even if it
	// exits successfully. Verify that the new login can actually be read.
	saved, err := k.get()
	if err != nil || saved != token {
		return errCredential
	}
	return nil
}

func (osKeyring) remove() error {
	err := keyring.Delete(keyringService, keyringAccount)
	if errors.Is(err, errNoCredential) {
		return nil
	}
	return err
}

func newCredentials(dir string, stderr io.Writer) credentialStore {
	return platformCredentials(osKeyring{}, dir, stderr)
}
