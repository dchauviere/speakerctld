package settings

import (
	"bytes"
	"encoding/json"
	"html/template"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dchauviere/speakerctld/internal/state"
	"github.com/dchauviere/speakerctld/internal/storage"
	"github.com/dchauviere/speakerctld/internal/systemd"
	"github.com/dchauviere/speakerctld/internal/ui"
)

// Handler handles HTTP requests for the settings API
type Handler struct {
	stateMachine  state.StateMachine
	storage       storage.Storage
	dataDir       string
	assets        fs.FS
	name          string
	description   string
	wifiInterface string
	applyWifi     func(*storage.WifiConfig) error
	reboot        func() error
	rebootDelay   time.Duration
	wifiMu        sync.Mutex
	rebootPending bool
	rebootFailed  bool
}

// NewHandler creates a new settings API handler
func NewHandler(stateMachine state.StateMachine, storage storage.Storage) *Handler {
	return &Handler{
		stateMachine:  stateMachine,
		storage:       storage,
		dataDir:       "/data",
		assets:        ui.SettingsAssets(),
		name:          ui.DefaultName,
		description:   ui.DefaultDescription,
		wifiInterface: "wlan0",
		reboot:        systemd.Reboot,
		rebootDelay:   3 * time.Second,
	}
}

// SetWifiInterface selects the interface used to report the network address.
func (h *Handler) SetWifiInterface(name string) { h.wifiInterface = name }

// SetWifiApply installs the network configuration transaction.
func (h *Handler) SetWifiApply(apply func(*storage.WifiConfig) error) { h.applyWifi = apply }

// SetBranding configures the name and description displayed on the settings page.
func (h *Handler) SetBranding(name, description string) {
	h.name = name
	h.description = description
}

// SetDataDir selects the directory used for device and firmware information.
func (h *Handler) SetDataDir(dataDir string) {
	h.dataDir = dataDir
}

// ServeHTTP implements http.Handler for the settings API
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// The captive portal serves settings only after provisioning.
	currentState := h.stateMachine.CurrentState()
	if currentState != state.Online && currentState != state.ConfiguredAP && (currentState != state.FirstBootAP || !h.stateMachine.IsProvisioned()) {
		http.Error(w, "Settings API not available in current state", http.StatusForbidden)
		return
	}

	switch {
	case r.URL.Path == "/":
		h.serveSettingsPage(w, r)
	case r.URL.Path == "/api/settings":
		h.handleGetSettings(w, r)
	case r.URL.Path == "/api/firmware/info":
		h.handleFirmwareInfo(w, r)
	case r.URL.Path == "/api/firmware/check":
		h.handleFirmwareCheck(w, r)
	case r.URL.Path == "/api/system/info":
		h.handleSystemInfo(w, r)
	case r.URL.Path == "/api/system/device":
		h.handleDeviceField(w, r)
	case r.URL.Path == "/api/settings/wifi":
		h.handleWifiSettings(w, r)
	case r.URL.Path == "/api/settings/wifi/reboot-status":
		h.handleWifiRebootStatus(w, r)
	case r.URL.Path == "/static/settings.css":
		h.serveStaticFile(w, r, "settings/settings.css")
	case r.URL.Path == "/static/settings.js":
		h.serveStaticFile(w, r, "settings/settings.js")
	default:
		http.NotFound(w, r)
	}
}

// serveSettingsPage serves the settings HTML page
func (h *Handler) serveSettingsPage(w http.ResponseWriter, r *http.Request) {
	// Read and render the embedded HTML template.
	file, err := h.assets.Open("settings/index.html")
	if err != nil {
		http.Error(w, "Failed to load settings page", http.StatusInternalServerError)
		return
	}
	defer file.Close()

	data, err := io.ReadAll(file)
	if err != nil {
		http.Error(w, "Failed to read settings page", http.StatusInternalServerError)
		return
	}

	page, err := template.New("settings").Parse(string(data))
	if err != nil {
		http.Error(w, "Failed to parse settings page", http.StatusInternalServerError)
		return
	}
	var buffer bytes.Buffer
	if err := page.Execute(&buffer, struct {
		Name        string
		Description string
	}{Name: h.name, Description: h.description}); err != nil {
		http.Error(w, "Failed to render settings page", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, err = w.Write(buffer.Bytes())
	if err != nil {
		log.Printf("Error writing settings page: %v", err)
	}
}

// serveStaticFile serves static files from embedded assets
func (h *Handler) serveStaticFile(w http.ResponseWriter, r *http.Request, path string) {
	file, err := h.assets.Open(path)
	if err != nil {
		http.Error(w, "File not found", http.StatusNotFound)
		return
	}
	defer file.Close()

	data, err := io.ReadAll(file)
	if err != nil {
		http.Error(w, "Failed to read file", http.StatusInternalServerError)
		return
	}

	// Set appropriate content type based on file extension
	switch filepath.Ext(path) {
	case ".css":
		data = ui.ApplyTheme(data)
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	case ".js":
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	default:
		w.Header().Set("Content-Type", "application/octet-stream")
	}

	_, err = w.Write(data)
	if err != nil {
		log.Printf("Error writing static file %s: %v", path, err)
	}
}

// handleGetSettings handles GET requests for settings
func (h *Handler) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Load WiFi config to get current SSID
	wifiConfig, err := h.storage.LoadWifiConfig()
	if err != nil {
		log.Printf("Error loading WiFi config: %v", err)
	}

	// Load device info
	deviceInfo, err := h.getDeviceInfo()
	if err != nil {
		log.Printf("Error loading device info: %v", err)
		http.Error(w, "Failed to load device information", http.StatusInternalServerError)
		return
	}

	// Prepare response
	settings := ui.SettingsData{
		DeviceName:  deviceInfo.DeviceID,
		CurrentSSID: "",
	}

	if wifiConfig != nil {
		settings.CurrentSSID = wifiConfig.SSID
	}

	// Set content type
	w.Header().Set("Content-Type", "application/json")

	// Return JSON response
	if err := json.NewEncoder(w).Encode(settings); err != nil {
		log.Printf("Error encoding settings: %v", err)
	}
}

// handleFirmwareInfo handles GET requests for firmware information
func (h *Handler) handleFirmwareInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Placeholder firmware info
	firmwareInfo := ui.FirmwareInfo{
		Version: "1.0.0",
		Date:    "2024-01-01",
	}

	// Try to read version from file
	if version, err := os.ReadFile(filepath.Join(h.dataDir, "firmware-version")); err == nil {
		firmwareInfo.Version = string(version)
	}

	// Set content type
	w.Header().Set("Content-Type", "application/json")

	// Return JSON response
	if err := json.NewEncoder(w).Encode(firmwareInfo); err != nil {
		log.Printf("Error encoding firmware info: %v", err)
	}
}

// handleFirmwareCheck handles POST requests to check for firmware updates
func (h *Handler) handleFirmwareCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Placeholder - always return no update available
	w.Header().Set("Content-Type", "application/json")

	json.NewEncoder(w).Encode(map[string]interface{}{
		"updateAvailable": false,
		"currentVersion":  "1.0.0",
		"latestVersion":   "1.0.0",
		"message":         "No firmware update available",
	})
}

// handleSystemInfo handles GET requests for system information
func (h *Handler) handleSystemInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Load WiFi config
	wifiConfig, err := h.storage.LoadWifiConfig()
	if err != nil {
		log.Printf("Error loading WiFi config: %v", err)
		http.Error(w, "Failed to load WiFi configuration", http.StatusInternalServerError)
		return
	}
	fs := storage.NewFileStorage(h.dataDir)
	name, err := fs.LoadDeviceField("friendly_name")
	if err != nil {
		log.Printf("Error loading device name: %v", err)
		http.Error(w, "Failed to load device name", http.StatusInternalServerError)
		return
	}
	location, err := fs.LoadDeviceField("location")
	if err != nil {
		log.Printf("Error loading location: %v", err)
		http.Error(w, "Failed to load device location", http.StatusInternalServerError)
		return
	}
	version, err := readVersion("/etc/os-release")
	if err != nil {
		log.Printf("Error reading operating system version: %v", err)
		http.Error(w, "Failed to read system version", http.StatusInternalServerError)
		return
	}
	ip, err := interfaceAddress(h.wifiInterface)
	if err != nil {
		log.Printf("Error reading WiFi interface: %v", err)
		http.Error(w, "Failed to read WiFi interface", http.StatusInternalServerError)
		return
	}
	result := struct {
		DeviceName  string `json:"deviceName"`
		Location    string `json:"location"`
		Version     string `json:"version"`
		NetworkName string `json:"networkName"`
		Mode        string `json:"mode"`
		State       string `json:"state"`
		IPAddress   string `json:"ipAddress"`
		SSID        string `json:"ssid"`
		Connected   bool   `json:"connected"`
	}{DeviceName: name, Location: location, Version: version, IPAddress: ip,
		State: string(h.stateMachine.CurrentState())}
	if wifiConfig != nil {
		result.NetworkName, result.Mode, result.SSID = wifiConfig.NetworkName, wifiConfig.Mode, wifiConfig.SSID
		if h.stateMachine.CurrentState() == state.FirstBootAP || result.Mode == "ap" {
			result.Mode, result.SSID = "ap", result.NetworkName
		}
		if result.Mode == "" {
			result.Mode = "client"
		}
		result.Connected = ip != "" && ((result.Mode == "ap" && (h.stateMachine.CurrentState() == state.ConfiguredAP || h.stateMachine.CurrentState() == state.FirstBootAP)) ||
			(result.Mode == "client" && h.stateMachine.CurrentState() == state.Online))
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(w).Encode(result); err != nil {
		log.Printf("Error encoding system info: %v", err)
	}
}

// getDeviceInfo loads device information
func (h *Handler) getDeviceInfo() (*storage.DeviceInfo, error) {
	fs := storage.NewFileStorage(h.dataDir)
	return fs.LoadDeviceInfo()
}

func readVersion(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "VERSION_ID=") {
			raw := strings.TrimSpace(strings.TrimPrefix(line, "VERSION_ID="))
			if strings.HasPrefix(raw, "\"") {
				return strconv.Unquote(raw)
			}
			return strings.Trim(raw, "'"), nil
		}
	}
	return "", nil
}

func interfaceAddress(name string) (string, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return "", err
	}
	var iface *net.Interface
	for i := range interfaces {
		if interfaces[i].Name == name {
			iface = &interfaces[i]
			break
		}
	}
	if iface == nil {
		log.Printf("Wi-Fi interface %s is unavailable", name)
		return "", nil
	}
	if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
		return "", nil
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return "", err
	}
	var ipv6 string
	for _, addr := range addrs {
		if ipNet, ok := addr.(*net.IPNet); ok && ipNet.IP.IsGlobalUnicast() && !ipNet.IP.IsLinkLocalUnicast() {
			if ipNet.IP.To4() != nil {
				return ipNet.IP.String(), nil
			}
			if ipv6 == "" {
				ipv6 = ipNet.IP.String()
			}
		}
	}
	return ipv6, nil
}
