package settings

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	apirequest "github.com/dchauviere/speakerctld/internal/api/request"
	"github.com/dchauviere/speakerctld/internal/storage"
)

func (h *Handler) handleDeviceField(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var request struct {
		Field string `json:"field"`
		Value string `json:"value"`
	}
	if !apirequest.DecodeJSON(w, r, &request) {
		return
	}
	if request.Field != "friendly_name" && request.Field != "location" {
		http.Error(w, "Invalid field", http.StatusBadRequest)
		return
	}
	if !validDeviceValue(request.Field, request.Value) {
		http.Error(w, "Invalid value", http.StatusBadRequest)
		return
	}
	if err := storage.NewFileStorage(h.dataDir).SaveDeviceField(request.Field, request.Value); err != nil {
		log.Printf("Error saving device field: %v", err)
		http.Error(w, "Failed to save device field", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]bool{"success": true}); err != nil {
		log.Printf("Error writing device settings response: %v", err)
	}
}

func validDeviceValue(field, value string) bool {
	if !utf8.ValidString(value) || len(value) > 256 || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return false
	}
	return field != "friendly_name" || strings.TrimSpace(value) != ""
}

func validateWifi(c *storage.WifiConfig) error {
	if len(c.NetworkName) == 0 || len(c.NetworkName) > 32 || c.NetworkName[0] == '-' || c.NetworkName[len(c.NetworkName)-1] == '-' {
		return fmt.Errorf("nom réseau invalide")
	}
	for _, r := range c.NetworkName {
		if !(r >= 'a' && r <= 'z') && !(r >= 'A' && r <= 'Z') && !(r >= '0' && r <= '9') && r != '-' {
			return fmt.Errorf("le nom réseau doit contenir uniquement des lettres, chiffres et tirets")
		}
	}
	if c.Mode != "ap" && c.Mode != "client" {
		return fmt.Errorf("mode Wi-Fi invalide")
	}
	if len(c.SSID) == 0 || len(c.SSID) > 32 || !utf8.ValidString(c.SSID) || strings.ContainsRune(c.SSID, 0) {
		return fmt.Errorf("le SSID doit contenir entre 1 et 32 octets")
	}
	if c.PSK == "" {
		return nil
	}
	if len(c.PSK) >= 8 && len(c.PSK) <= 63 {
		for i := 0; i < len(c.PSK); i++ {
			if c.PSK[i] < 0x20 || c.PSK[i] > 0x7e {
				return fmt.Errorf("mot de passe Wi-Fi invalide")
			}
		}
		return nil
	}
	if c.Mode == "client" && len(c.PSK) == 64 {
		if _, err := hex.DecodeString(c.PSK); err == nil {
			return nil
		}
	}
	return fmt.Errorf("mot de passe Wi-Fi invalide")
}

func (h *Handler) handleWifiRebootStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	h.wifiMu.Lock()
	failed := h.rebootFailed
	h.wifiMu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(w).Encode(map[string]bool{"failed": failed}); err != nil {
		log.Printf("Error writing Wi-Fi reboot status: %v", err)
	}
}

func (h *Handler) handleWifiSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.Method == http.MethodPost {
		h.wifiMu.Lock()
		defer h.wifiMu.Unlock()
		if h.rebootPending {
			http.Error(w, "Un redémarrage est déjà en cours", http.StatusConflict)
			return
		}
	}
	cfg, err := h.storage.LoadWifiConfig()
	if err != nil {
		log.Printf("Error loading WiFi config: %v", err)
		http.Error(w, "Failed to load WiFi configuration", http.StatusInternalServerError)
		return
	}
	if cfg == nil {
		cfg = &storage.WifiConfig{}
	}
	if cfg.Mode == "" {
		cfg.Mode = "client"
	}
	if r.Method == http.MethodGet {
		if cfg.Mode == "ap" {
			cfg.SSID = cfg.NetworkName
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if err := json.NewEncoder(w).Encode(struct {
			NetworkName string `json:"networkName"`
			Mode        string `json:"mode"`
			SSID        string `json:"ssid"`
			HasPassword bool   `json:"hasPassword"`
		}{cfg.NetworkName, cfg.Mode, cfg.SSID, cfg.PSK != ""}); err != nil {
			log.Printf("Error encoding WiFi settings: %v", err)
		}
		return
	}
	var request struct {
		NetworkName string  `json:"networkName"`
		Mode        string  `json:"mode"`
		SSID        string  `json:"ssid"`
		PSK         *string `json:"psk"`
	}
	if !apirequest.DecodeJSON(w, r, &request) {
		return
	}
	previous := *cfg
	cfg.NetworkName, cfg.Mode, cfg.SSID = request.NetworkName, request.Mode, request.SSID
	if cfg.Mode == "ap" {
		cfg.SSID = cfg.NetworkName
		cfg.Hidden = false
	}
	if request.PSK != nil {
		cfg.PSK = *request.PSK
	}
	if err := validateWifi(cfg); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if *cfg == previous && !h.rebootFailed {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]bool{"success": true, "reboot": false}); err != nil {
			log.Printf("Error writing Wi-Fi settings response: %v", err)
		}
		return
	}
	if *cfg != previous && h.applyWifi == nil {
		http.Error(w, "Wi-Fi configuration unavailable", http.StatusServiceUnavailable)
		return
	}
	if *cfg != previous {
		if err := h.applyWifi(cfg); err != nil {
			log.Printf("Error applying WiFi configuration: %v", err)
			http.Error(w, "Failed to apply WiFi configuration", http.StatusInternalServerError)
			return
		}
	}
	h.rebootPending = true
	h.rebootFailed = false
	go func() {
		time.Sleep(h.rebootDelay)
		if err := h.reboot(); err != nil {
			log.Printf("Failed to reboot after Wi-Fi configuration change: %v", err)
			h.wifiMu.Lock()
			h.rebootPending = false
			h.rebootFailed = true
			h.wifiMu.Unlock()
		}
	}()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]bool{"success": true, "reboot": true}); err != nil {
		log.Printf("Error writing Wi-Fi settings response: %v", err)
	}
}
