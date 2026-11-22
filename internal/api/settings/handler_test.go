package settings

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dchauviere/speakerctld/internal/state"
	"github.com/dchauviere/speakerctld/internal/storage"
)

type onlineState struct {
	state.StateMachine
}

func TestWifiSettingsValidationAndPasswordRetention(t *testing.T) {
	st := storage.NewFileStorage(t.TempDir())
	if err := st.SaveWifiConfig(&storage.WifiConfig{SSID: "old", PSK: "old-password", Hidden: true}); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(onlineState{}, st)
	calls := 0
	h.SetWifiApply(func(cfg *storage.WifiConfig) error {
		calls++
		return st.SaveWifiConfig(cfg)
	})
	get := httptest.NewRecorder()
	h.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/settings/wifi", nil))
	if get.Code != 200 || strings.Contains(get.Body.String(), "old-password") || !strings.Contains(get.Body.String(), `"hasPassword":true`) {
		t.Fatalf("unexpected settings response: %s", get.Body.String())
	}
	for _, tc := range []struct {
		name, body, origin string
		status, calls      int
	}{
		{"invalid hostname", `{"networkName":"invalid name","mode":"client","ssid":"home"}`, "", 400, 0},
		{"invalid mode", `{"networkName":"speaker","mode":"wrong","ssid":"home"}`, "", 400, 0},
		{"invalid SSID", `{"networkName":"speaker","mode":"client","ssid":""}`, "", 400, 0},
		{"invalid password", `{"networkName":"speaker","mode":"ap","ssid":"home","psk":"short"}`, "", 400, 0},
		{"cross origin", `{"networkName":"speaker","mode":"client","ssid":"home"}`, "http://other", 403, 0},
		{"retain password", `{"networkName":"speaker","mode":"client","ssid":"home"}`, "", 200, 1},
		{"open AP", `{"networkName":"speaker","mode":"ap","ssid":"setup","psk":""}`, "", 200, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHandler(onlineState{}, st)
			h.SetWifiApply(func(cfg *storage.WifiConfig) error {
				calls++
				return st.SaveWifiConfig(cfg)
			})
			h.rebootDelay = 0
			h.reboot = func() error { return nil }
			req := httptest.NewRequest(http.MethodPost, "/api/settings/wifi", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.status || calls != tc.calls {
				t.Fatalf("status=%d calls=%d body=%s", rec.Code, calls, rec.Body.String())
			}
			cfg, err := st.LoadWifiConfig()
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "retain password" && (cfg.PSK != "old-password" || !cfg.Hidden || cfg.SSID != "home") {
				t.Fatalf("previous password/hidden lost: %+v", cfg)
			}
			if tc.name == "open AP" && (cfg.PSK != "" || cfg.Mode != "ap" || cfg.SSID != "speaker" || cfg.Hidden) {
				t.Fatalf("AP not stored: %+v", cfg)
			}
		})
	}
	h.SetWifiApply(func(*storage.WifiConfig) error { return errors.New("activation failed") })
	req := httptest.NewRequest(http.MethodPost, "/api/settings/wifi", strings.NewReader(`{"networkName":"speaker","mode":"client","ssid":"home"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("failed activation status=%d", rec.Code)
	}
	cfg, _ := st.LoadWifiConfig()
	if cfg.Mode != "ap" {
		t.Fatalf("failed application changed stored configuration: %+v", cfg)
	}
}

func TestWifiSettingsRebootsOnlyAfterSuccessfulChange(t *testing.T) {
	for _, tc := range []struct {
		name       string
		body       string
		applyError bool
		status     int
		wantApply  bool
		wantReboot bool
	}{
		{"unchanged", `{"networkName":"speaker","mode":"client","ssid":"home"}`, false, 200, false, false},
		{"same password", `{"networkName":"speaker","mode":"client","ssid":"home","psk":"old-password"}`, false, 200, false, false},
		{"changed password", `{"networkName":"speaker","mode":"client","ssid":"home","psk":"new-password"}`, false, 200, true, true},
		{"changed mode", `{"networkName":"speaker","mode":"ap","ssid":"ignored"}`, false, 200, true, true},
		{"apply fails", `{"networkName":"speaker","mode":"client","ssid":"other"}`, true, 500, true, false},
		{"invalid", `{"networkName":"speaker","mode":"client","ssid":""}`, false, 400, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := storage.NewFileStorage(t.TempDir())
			if err := st.SaveWifiConfig(&storage.WifiConfig{NetworkName: "speaker", Mode: "client", SSID: "home", PSK: "old-password"}); err != nil {
				t.Fatal(err)
			}
			h := NewHandler(onlineState{}, st)
			applied := false
			h.SetWifiApply(func(cfg *storage.WifiConfig) error {
				applied = true
				if tc.applyError {
					return errors.New("activation failed")
				}
				return st.SaveWifiConfig(cfg)
			})
			rebooted := make(chan struct{}, 1)
			h.rebootDelay = 0
			h.reboot = func() error { rebooted <- struct{}{}; return nil }
			req := httptest.NewRequest(http.MethodPost, "/api/settings/wifi", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.status || applied != tc.wantApply {
				t.Fatalf("status=%d applied=%v body=%s", rec.Code, applied, rec.Body.String())
			}
			if tc.status == 200 {
				var response struct {
					Reboot bool `json:"reboot"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil || response.Reboot != tc.wantReboot {
					t.Fatalf("response=%s error=%v", rec.Body.String(), err)
				}
			}
			select {
			case <-rebooted:
				if !tc.wantReboot {
					t.Fatal("unexpected reboot")
				}
			case <-time.After(100 * time.Millisecond):
				if tc.wantReboot {
					t.Fatal("reboot not requested")
				}
			}
		})
	}
}

func TestWifiRebootFailureCanBeRetried(t *testing.T) {
	st := storage.NewFileStorage(t.TempDir())
	if err := st.SaveWifiConfig(&storage.WifiConfig{NetworkName: "speaker", Mode: "client", SSID: "home"}); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(onlineState{}, st)
	h.rebootDelay = 0
	started, release := make(chan struct{}), make(chan struct{})
	h.reboot = func() error {
		close(started)
		<-release
		return errors.New("logind unavailable")
	}
	applied := 0
	h.SetWifiApply(func(cfg *storage.WifiConfig) error {
		applied++
		return st.SaveWifiConfig(cfg)
	})
	post := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/settings/wifi", strings.NewReader(`{"networkName":"speaker","mode":"client","ssid":"new"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := post(); rec.Code != http.StatusOK {
		t.Fatalf("first save: %d %s", rec.Code, rec.Body.String())
	}
	<-started
	if rec := post(); rec.Code != http.StatusConflict {
		t.Fatalf("save while reboot pending: %d", rec.Code)
	}
	close(release)
	deadline := time.Now().Add(time.Second)
	for {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/settings/wifi/reboot-status", nil))
		if strings.Contains(rec.Body.String(), `"failed":true`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("reboot failure was not reported")
		}
		time.Sleep(time.Millisecond)
	}
	retried := make(chan struct{}, 1)
	h.reboot = func() error { retried <- struct{}{}; return nil }
	if rec := post(); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"reboot":true`) {
		t.Fatalf("retry: %d %s", rec.Code, rec.Body.String())
	}
	select {
	case <-retried:
	case <-time.After(time.Second):
		t.Fatal("reboot not retried")
	}
	if applied != 1 {
		t.Fatalf("network reapplied %d times", applied)
	}
}

func TestDeviceFieldsAndSystemInfo(t *testing.T) {
	dir := t.TempDir()
	st := storage.NewFileStorage(dir)
	if err := st.SaveWifiConfig(&storage.WifiConfig{NetworkName: "speaker", Mode: "client", SSID: "home", PSK: "secret-password"}); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(onlineState{}, st)
	h.SetDataDir(dir)
	h.SetWifiInterface("lo")
	for _, tc := range []struct {
		field, value string
		status       int
	}{
		{"friendly_name", "Enceinte", 200},
		{"location", "Salon", 200},
		{"friendly_name", "", 400},
		{"hostname", "not-allowed", 400},
	} {
		body, _ := json.Marshal(map[string]string{"field": tc.field, "value": tc.value})
		req := httptest.NewRequest(http.MethodPost, "/api/system/device", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.status {
			t.Fatalf("%s: status=%d body=%s", tc.field, rec.Code, rec.Body.String())
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/system/info", nil))
	var info struct {
		DeviceName, Location, Version, NetworkName, Mode, SSID string
		Connected                                              bool
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil {
		t.Fatalf("system info: %s: %v", rec.Body.String(), err)
	}
	if rec.Code != 200 || info.DeviceName != "Enceinte" || info.Location != "Salon" ||
		info.NetworkName != "speaker" || info.Mode != "client" || info.SSID != "home" || info.Connected {
		t.Fatalf("incorrect system info: %+v", info)
	}
	if strings.Contains(rec.Body.String(), "secret-password") {
		t.Fatal("system info exposes Wi-Fi password")
	}
	versionPath := filepath.Join(dir, "os-release")
	if err := os.WriteFile(versionPath, []byte("NAME=test\nVERSION_ID=\"1.2\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := readVersion(versionPath); err != nil || got != "1.2" {
		t.Fatalf("version=%q error=%v", got, err)
	}
}

func (onlineState) CurrentState() state.State { return state.Online }

func TestStaticAssetsHaveBrowserContentTypes(t *testing.T) {
	handler := NewHandler(onlineState{}, nil)

	for _, test := range []struct {
		path        string
		contentType string
	}{
		{path: "/static/settings.css", contentType: "text/css; charset=utf-8"},
		{path: "/static/settings.js", contentType: "application/javascript; charset=utf-8"},
	} {
		t.Run(test.path, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, test.path, nil)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)

			if response.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d", response.Code, http.StatusOK)
			}
			if got := response.Header().Get("Content-Type"); got != test.contentType {
				t.Fatalf("Content-Type = %q, want %q", got, test.contentType)
			}
		})
	}
}

func TestSettingsPageUsesConfiguredBranding(t *testing.T) {
	handler := NewHandler(onlineState{}, nil)

	for _, test := range []struct {
		name        string
		description string
		wantName    string
		wantDesc    string
	}{
		{
			name:     "default branding",
			wantName: "Speakerctld",
			wantDesc: "Gérez votre enceinte et consultez son état.",
		},
		{
			name:        `<Enceinte & "salon">`,
			description: `<État & connexion>`,
			wantName:    "&lt;Enceinte &amp; &#34;salon&#34;&gt;",
			wantDesc:    "&lt;État &amp; connexion&gt;",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.description != "" {
				handler.SetBranding(test.name, test.description)
			}

			request := httptest.NewRequest(http.MethodGet, "/", nil)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)

			if response.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d", response.Code, http.StatusOK)
			}
			for _, want := range []string{
				"<title>" + test.wantName + " - Paramètres</title>",
				"<h1>" + test.wantName + "</h1>",
				"<p>" + test.wantDesc + "</p>",
			} {
				if !strings.Contains(response.Body.String(), want) {
					t.Errorf("page does not contain %q", want)
				}
			}
		})
	}
}
