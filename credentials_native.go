//go:build !linux

package main

import "io"

func platformCredentials(native credentialStore, _ string, _ io.Writer) credentialStore {
	return native
}
