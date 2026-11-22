package state

import (
	"errors"
	"reflect"
	"testing"

	"github.com/dchauviere/speakerctld/internal/storage"
)

func TestApplyWifiChange(t *testing.T) {
	for _, tc := range []struct {
		name, mode                               string
		failCandidate, failHostname, failRestore bool
		wantErr                                  bool
		wantState                                string
		wantCalls                                []string
	}{
		{"AP success", "ap", false, false, false, false, "CONFIGURED_AP", []string{"ap:new"}},
		{"client success", "client", false, false, false, false, "ONLINE", []string{"client:new"}},
		{"activation failure", "ap", true, false, false, true, "ONLINE", []string{"ap:new", "client:old"}},
		{"hostname failure", "ap", false, true, false, true, "ONLINE", nil},
		{"recovery portal", "ap", true, false, true, true, "FIRSTBOOT_AP", []string{"ap:new", "client:old", "recovery"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			st := storage.NewFileStorage(dir)
			old := &storage.WifiConfig{SSID: "old", PSK: "old-password", Mode: "client", NetworkName: "old-host"}
			previous := &storage.SystemState{State: "ONLINE", Provisioned: true}
			if err := st.SaveWifiConfig(old); err != nil {
				t.Fatal(err)
			}
			if err := st.SaveSystemState(previous); err != nil {
				t.Fatal(err)
			}
			if err := st.SaveDeviceField("hostname", "old-host"); err != nil {
				t.Fatal(err)
			}
			var calls []string
			actions := wifiChangeActions{
				activateAP: func(c *storage.WifiConfig) error {
					calls = append(calls, "ap:"+c.SSID)
					if tc.failCandidate {
						return errors.New("AP failed")
					}
					return nil
				},
				activateClient: func(c *storage.WifiConfig) error {
					calls = append(calls, "client:"+c.SSID)
					if tc.failRestore {
						return errors.New("old connection failed")
					}
					return nil
				},
				activateRecovery: func() error { calls = append(calls, "recovery"); return nil },
				restoreState:     st.SaveSystemState,
				setHostname: func(host string) error {
					if tc.failHostname && host == "new-speaker-test" {
						return errors.New("hostname failed")
					}
					return nil
				},
			}
			next := &storage.WifiConfig{SSID: "new", PSK: "new-password", Mode: tc.mode, NetworkName: "new-speaker-test"}
			err := applyWifiChange(st, dir, next, actions)
			if (err != nil) != tc.wantErr {
				t.Fatalf("error=%v", err)
			}
			if !reflect.DeepEqual(calls, tc.wantCalls) {
				t.Fatalf("network calls=%v want=%v", calls, tc.wantCalls)
			}
			gotState, err := st.LoadSystemState()
			if err != nil || gotState.State != tc.wantState {
				t.Fatalf("state=%+v error=%v", gotState, err)
			}
			cfg, err := st.LoadWifiConfig()
			if err != nil {
				t.Fatal(err)
			}
			host, err := st.LoadDeviceField("hostname")
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantErr && (cfg.SSID != "old" || host != "old-host") {
				t.Fatalf("rollback failed: config=%+v hostname=%q", cfg, host)
			}
			if !tc.wantErr && (cfg.SSID != "new" || host != "new-speaker-test") {
				t.Fatalf("commit failed: config=%+v hostname=%q", cfg, host)
			}
			if journal, err := st.LoadWifiChange(); err != nil || journal != nil {
				t.Fatalf("transaction not completed: %+v %v", journal, err)
			}
		})
	}
}
