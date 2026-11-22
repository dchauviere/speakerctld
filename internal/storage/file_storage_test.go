package storage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeviceFields(t *testing.T) {
	dir := t.TempDir()
	st := NewFileStorage(dir)
	if got, err := st.LoadDeviceField("location"); err != nil || got != "" {
		t.Fatalf("missing location: %q, %v", got, err)
	}
}

func TestWifiTransactionRecovery(t *testing.T) {
	dir := t.TempDir()
	st := NewFileStorage(dir)
	old := &WifiConfig{SSID: "old", PSK: "old-password", Mode: "client"}
	state := &SystemState{Provisioned: true, State: "ONLINE"}
	if err := st.SaveWifiConfig(old); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSystemState(state); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveDeviceField("hostname", "old-host"); err != nil {
		t.Fatal(err)
	}
	snapshot := &WifiSnapshot{Config: old, State: state, HasHostnameFile: true, HostnameFile: "old-host\n", RuntimeHostname: "old-host"}
	if err := st.BeginWifiChange(snapshot); err != nil {
		t.Fatal(err)
	}
	if err := st.BeginWifiChange(snapshot); err == nil {
		t.Fatal("accepted overlapping Wi-Fi transaction")
	}
	info, err := os.Stat(filepath.Join(dir, "config", ".wifi-change"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("journal permissions: %v, %v", info, err)
	}
	if err := st.SaveWifiConfig(&WifiConfig{SSID: "new", Mode: "ap"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveDeviceField("hostname", "new-host"); err != nil {
		t.Fatal(err)
	}
	loaded, err := st.LoadWifiChange()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RestoreWifiChange(loaded); err != nil {
		t.Fatal(err)
	}
	got, err := st.LoadWifiConfig()
	if err != nil || got.SSID != "old" || got.PSK != "old-password" {
		t.Fatalf("configuration not restored: %+v, %v", got, err)
	}
	host, err := st.LoadDeviceField("hostname")
	if err != nil || host != "old-host" {
		t.Fatalf("hostname not restored: %q, %v", host, err)
	}
	if err := st.FinishWifiChange(); err != nil {
		t.Fatal(err)
	}
	if got, err := st.LoadWifiChange(); err != nil || got != nil {
		t.Fatalf("journal not removed: %+v, %v", got, err)
	}
}

func TestWifiTransactionRestoresMissingConfig(t *testing.T) {
	st := NewFileStorage(t.TempDir())
	snapshot := &WifiSnapshot{State: &SystemState{State: "FIRSTBOOT_AP"}, RuntimeHostname: "old-host"}
	if err := st.BeginWifiChange(snapshot); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveWifiConfig(&WifiConfig{SSID: "new"}); err != nil {
		t.Fatal(err)
	}
	if err := st.RestoreWifiChange(snapshot); err != nil {
		t.Fatal(err)
	}
	if cfg, err := st.LoadWifiConfig(); err != nil || cfg != nil {
		t.Fatalf("previously missing config not restored: %+v, %v", cfg, err)
	}
	if err := st.FinishWifiChange(); err != nil {
		t.Fatal(err)
	}
}

func TestAdministratorPassword(t *testing.T) {
	dir := t.TempDir()
	st := NewFileStorage(dir)
	if err := st.SetInitialPassword("short"); err == nil {
		t.Fatal("short password accepted")
	}
	if err := st.SetInitialPassword("admin-password"); err != nil {
		t.Fatal(err)
	}
	if err := st.VerifyPassword("admin-password"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetInitialPassword("other-password"); err == nil {
		t.Fatal("existing credential was overwritten")
	}
	data, err := os.ReadFile(filepath.Join(dir, "config", "password"))
	if err != nil || strings.Contains(string(data), "admin-password") {
		t.Fatalf("password stored in plaintext or unavailable: %v", err)
	}
	info, err := os.Stat(filepath.Join(dir, "config", "password"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("password permissions: %v, %v", info, err)
	}
}
func TestDeviceFieldValues(t *testing.T) {
	dir := t.TempDir()
	st := NewFileStorage(dir)
	for _, field := range []struct{ name, value string }{
		{"friendly_name", "  Enceinte salon  "},
		{"location", "Salon"},
	} {
		if err := st.SaveDeviceField(field.name, field.value); err != nil {
			t.Fatal(err)
		}
		got, err := st.LoadDeviceField(field.name)
		if err != nil || got != strings.TrimSpace(field.value) {
			t.Fatalf("%s = %q, %v", field.name, got, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "device", field.name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ name, value string }{
		{"../hostname", "test"},
		{"friendly_name", " "},
		{"location", "salon\ncuisine"},
		{"location", strings.Repeat("x", 257)},
	} {
		if err := st.SaveDeviceField(tc.name, tc.value); err == nil {
			t.Errorf("accepted invalid field %q", tc.name)
		}
	}
	got, err := st.LoadDeviceField("location")
	if err != nil || got != "Salon" {
		t.Fatalf("invalid input changed stored location: %q, %v", got, err)
	}
}
