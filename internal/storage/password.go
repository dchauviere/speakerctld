package storage

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/crypto/bcrypt"
)

var noPasswordMarker = []byte("NO_PASSWORD\n")

// PasswordRequired distinguishes an explicitly open interface from a missing credential.
func (fs *FileStorage) PasswordRequired() (bool, error) {
	data, err := os.ReadFile(filepath.Join(fs.dataDir, "config", "password"))
	if err != nil {
		return false, fmt.Errorf("read administrator password: %w", err)
	}
	return !bytes.Equal(data, noPasswordMarker), nil
}

// SetNoPasswordIfAbsent initializes an open interface without replacing credentials.
func (fs *FileStorage) SetNoPasswordIfAbsent() error {
	dir := filepath.Join(fs.dataDir, "config")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	f, err := os.CreateTemp(dir, ".password-*.tmp")
	if err != nil {
		return fmt.Errorf("initialize administrator password: %w", err)
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(noPasswordMarker); err != nil {
		f.Close()
		return fmt.Errorf("write administrator password marker: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return fmt.Errorf("sync administrator password: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close administrator password marker: %w", err)
	}
	if err := os.Link(f.Name(), filepath.Join(dir, "password")); err != nil && !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("install administrator password marker: %w", err)
	}
	return nil
}

// VerifyPassword checks the provisioned administrator password.
func (fs *FileStorage) VerifyPassword(password string) error {
	hash, err := os.ReadFile(filepath.Join(fs.dataDir, "config", "password"))
	if err != nil {
		return fmt.Errorf("read administrator password: %w", err)
	}
	if err := bcrypt.CompareHashAndPassword(hash, []byte(password)); err != nil {
		return fmt.Errorf("invalid administrator password: %w", err)
	}
	return nil
}

// SetInitialPassword creates the administrator credential exactly once.
func (fs *FileStorage) SetInitialPassword(password string) error {
	if len(password) < 8 || len(password) > 72 {
		return errors.New("administrator password must be 8 to 72 bytes")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash administrator password: %w", err)
	}
	dir := filepath.Join(fs.dataDir, "config")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	f, err := os.CreateTemp(dir, ".password-*.tmp")
	if err != nil {
		return fmt.Errorf("create password file: %w", err)
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(hash); err != nil {
		f.Close()
		return fmt.Errorf("write password file: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return fmt.Errorf("sync password file: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close password file: %w", err)
	}
	if err := os.Link(f.Name(), filepath.Join(dir, "password")); err != nil {
		if os.IsExist(err) {
			return fs.VerifyPassword(password)
		}
		return fmt.Errorf("install password file: %w", err)
	}
	return nil
}
