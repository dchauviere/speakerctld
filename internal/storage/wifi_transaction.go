package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// WifiSnapshot is the previous persistent and transient state of a Wi-Fi change.
type WifiSnapshot struct {
	Config          *WifiConfig  `json:"config"`
	State           *SystemState `json:"state"`
	HostnameFile    string       `json:"hostnameFile"`
	HasHostnameFile bool         `json:"hasHostnameFile"`
	RuntimeHostname string       `json:"runtimeHostname"`
}

func (fs *FileStorage) wifiJournalPath() string {
	return filepath.Join(fs.dataDir, "config", ".wifi-change")
}

// BeginWifiChange records the old configuration before changing the network.
func (fs *FileStorage) BeginWifiChange(snapshot *WifiSnapshot) error {
	if snapshot == nil || snapshot.State == nil || snapshot.RuntimeHostname == "" {
		return errors.New("invalid Wi-Fi snapshot")
	}
	dir := filepath.Dir(fs.wifiJournalPath())
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".wifi-change-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Link(f.Name(), fs.wifiJournalPath()); err != nil {
		return fmt.Errorf("install Wi-Fi transaction journal: %w", err)
	}
	return syncDir(dir)
}

// LoadWifiChange loads an unfinished Wi-Fi transaction, if present.
func (fs *FileStorage) LoadWifiChange() (*WifiSnapshot, error) {
	data, err := os.ReadFile(fs.wifiJournalPath())
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var snapshot WifiSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return nil, fmt.Errorf("decode Wi-Fi transaction journal: %w", err)
	}
	if snapshot.State == nil || snapshot.RuntimeHostname == "" {
		return nil, errors.New("invalid Wi-Fi transaction journal")
	}
	return &snapshot, nil
}

// RestoreWifiChange restores persistent files; the journal remains until completed.
func (fs *FileStorage) RestoreWifiChange(snapshot *WifiSnapshot) error {
	if snapshot.Config == nil {
		if err := os.Remove(filepath.Join(fs.dataDir, "config", "wifi.json")); err != nil && !os.IsNotExist(err) {
			return err
		}
	} else {
		if err := fs.SaveWifiConfig(snapshot.Config); err != nil {
			return err
		}
	}
	if err := fs.SaveSystemState(snapshot.State); err != nil {
		return err
	}
	if snapshot.HasHostnameFile {
		return fs.SaveDeviceField("hostname", strings.TrimSpace(snapshot.HostnameFile))
	}
	if err := os.Remove(filepath.Join(fs.dataDir, "device", "hostname")); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// FinishWifiChange durably commits or completes rollback of a Wi-Fi transaction.
func (fs *FileStorage) FinishWifiChange() error {
	for _, dir := range []string{"config", "state", "device"} {
		path := filepath.Join(fs.dataDir, dir)
		if err := syncDir(path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("sync %s directory: %w", dir, err)
		}
	}
	if err := os.Remove(fs.wifiJournalPath()); err != nil {
		return err
	}
	return syncDir(filepath.Dir(fs.wifiJournalPath()))
}

func syncDir(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
