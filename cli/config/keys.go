package config

import (
	"os"
	"path/filepath"
	"strings"
)

// IsKeyContents reports whether a client_key or supermarket_key value holds
// the PEM-encoded key itself rather than a path to it. chef-config's
// extract_key takes a value starting with -----BEGIN as the key, so a
// knife profile may carry the key inline.
func IsKeyContents(value string) bool {
	return strings.HasPrefix(strings.TrimSpace(value), "-----BEGIN")
}

// ResolveKeyPath returns the file a client_key or supermarket_key value
// names. A leading ~ is expanded to the home directory, and a relative path
// is taken relative to the directory holding the credentials file the
// profile was loaded from, the way chef-config resolves `client_key =
// "tim.pem"` in ~/.chef/credentials to ~/.chef/tim.pem. A profile built in
// memory has no file, so its relative paths stay relative to the working
// directory. A value holding the key itself (see IsKeyContents) names no
// file, and comes back as "".
func (p Profile) ResolveKeyPath(value string) (string, error) {
	if value == "" || IsKeyContents(value) {
		return "", nil
	}
	path, err := ExpandHome(value)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(path) && p.source != "" {
		path = filepath.Join(filepath.Dir(p.source), path)
	}
	return path, nil
}

// ReadKey returns the PEM data a client_key or supermarket_key value stands
// for: the value itself when it holds the key, otherwise the contents of
// the file ResolveKeyPath names. path is that file, or "" for an inline
// key. A file that can't be read returns the os error, so errors.Is with
// fs.ErrNotExist or fs.ErrPermission works.
func (p Profile) ReadKey(value string) (pem []byte, path string, err error) {
	if IsKeyContents(value) {
		return []byte(value), "", nil
	}
	path, err = p.ResolveKeyPath(value)
	if err != nil {
		return nil, "", err
	}
	pem, err = os.ReadFile(path)
	return pem, path, err
}
