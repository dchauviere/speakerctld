package state

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"

	"github.com/dchauviere/speakerctld/internal/network"
	"github.com/dchauviere/speakerctld/internal/storage"
	"github.com/dchauviere/speakerctld/internal/systemd"
)

// Orchestrator coordinates state transitions with systemd targets and configuration generation.
type Orchestrator struct {
	stateMachine    StateMachine
	storage         storage.Storage
	configGenerator *network.ConfigGenerator
	systemdManager  *systemd.SystemdManager
	deviceID        string
	mu              sync.Mutex
}

// NewOrchestrator creates a new orchestrator with all required components.
func NewOrchestrator(st storage.Storage, deviceID, wifiInterface string) (*Orchestrator, error) {
	// Create state machine
	sm, err := NewStateMachine(st)
	if err != nil {
		return nil, err
	}

	// Create systemd manager
	systemdMgr, err := systemd.NewSystemdManager()
	if err != nil {
		return nil, err
	}

	// Create config generator
	configGen := network.NewConfigGenerator(st, network.WithWifiInterface(wifiInterface))

	return &Orchestrator{
		stateMachine:    sm,
		storage:         st,
		configGenerator: configGen,
		systemdManager:  systemdMgr,
		deviceID:        deviceID,
	}, nil
}

// Close cleans up resources.
func (o *Orchestrator) Close() {
	if o.configGenerator != nil {
		o.configGenerator.Close()
	}
	if o.systemdManager != nil {
		o.systemdManager.Close()
	}
}

// GetSystemdManager returns the systemd manager instance.
func (o *Orchestrator) GetSystemdManager() *systemd.SystemdManager {
	return o.systemdManager
}

// TransitionTo performs a state transition and updates the system accordingly.
// This includes:
// 1. Validating and executing the state transition (unless already in the target state)
// 2. Configuring NetworkManager and generating dnsmasq configuration
// 3. Starting/stopping systemd targets
func (o *Orchestrator) TransitionTo(target State) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.transitionTo(target)
}

// TransitionFrom ignores a stale monitor observation after a configuration change.
func (o *Orchestrator) TransitionFrom(expected, target State, stillValid func() bool) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.stateMachine.CurrentState() != expected || !stillValid() {
		return nil
	}
	return o.transitionTo(target)
}

func (o *Orchestrator) transitionTo(target State) error {
	if o.stateMachine.CurrentState() == ConfiguredAP && target != ConfiguredAP && target != FirstBootAP {
		return ErrInvalidTransition
	}
	// Check if we're already in the target state - if so, just re-apply the setup
	// This is important for idempotent initialization on startup
	currentState := o.stateMachine.CurrentState()
	if currentState != target {
		// Only attempt transition if changing state
		if err := o.stateMachine.Transition(target); err != nil {
			return err
		}
		log.Printf("State transitioned to: %s", target)
	} else {
		// Already in target state - just re-apply the setup for initialization
		log.Printf("Already in state %s, re-applying setup", target)
	}

	// Handle state-specific actions regardless of whether we transitioned
	switch target {
	case FirstBootAP:
		return o.handleFirstBootAP()
	case WifiConnect:
		return o.handleWifiConnect()
	case Online:
		return o.handleOnline()
	case ConfiguredAP:
		config, err := o.storage.LoadWifiConfig()
		if err != nil {
			return err
		}
		if config == nil || config.Mode != "ap" {
			return errors.New("configured AP has no matching Wi-Fi configuration")
		}
		return o.activateConfiguredAP(config)
	default:
		return nil
	}
}

// handleFirstBootAP sets up the first boot access point.
func (o *Orchestrator) handleFirstBootAP() error {
	return o.handleAccessPoint(FirstBootAP)
}

// handleWifiConnect sets up Wi-Fi client mode.
func (o *Orchestrator) handleWifiConnect() error {
	if err := o.stopAccessPointServices(); err != nil {
		return err
	}
	// Configure Wi-Fi client connection using NetworkManager
	// This replaces the old wpa_supplicant-based configuration
	if err := o.configGenerator.ConfigureWifiClient(); err != nil {
		return err
	}

	// Enable wifi-client.target which should start NetworkManager
	// Note: With NetworkManager integration, the target should start NetworkManager
	// instead of (or in addition to) wpa_supplicant
	if err := o.systemdManager.EnableTarget(systemd.TargetWifiClient); err != nil {
		return err
	}

	// Clean up AP mode config
	if err := o.configGenerator.CleanupAPConfigs(); err != nil {
		log.Printf("Warning: failed to cleanup old configs: %v", err)
	}

	log.Println("Wi-Fi client mode activated with NetworkManager")
	return nil
}

// handleOnline is called when we're successfully connected to Wi-Fi.
func (o *Orchestrator) handleOnline() error {
	// In ONLINE state, we just need to ensure wifi-client.target is running
	// The actual connection monitoring is done elsewhere
	log.Println("System is online")
	return nil
}

func (o *Orchestrator) handleAccessPoint(target State) error {
	if err := o.stopAccessPointServices(); err != nil {
		return err
	}
	if err := o.configGenerator.CleanupWifiConnections(); err != nil {
		return err
	}
	if err := o.configGenerator.GenerateDnsmasqConfig(network.State(target)); err != nil {
		return err
	}
	if err := o.configGenerator.ConfigureAccessPoint(network.State(target), o.deviceID); err != nil {
		return err
	}
	if err := o.systemdManager.EnableTarget(systemd.TargetAP); err != nil {
		stopErr := o.stopAccessPointServices()
		cleanupErr := o.configGenerator.CleanupWifiConnections()
		return errors.Join(err, stopErr, cleanupErr)
	}
	log.Printf("%s access point activated", target)
	return nil
}

func (o *Orchestrator) stopAccessPointServices() error {
	if err := o.systemdManager.StopUnit(systemd.TargetAP); err != nil {
		return err
	}
	if err := o.systemdManager.StopUnit(systemd.UnitDnsmasq); err != nil {
		return err
	}
	return o.systemdManager.StopUnitIfExists("speakerctld-hostapd.service")
}

// CurrentState returns the current state of the orchestrator.
func (o *Orchestrator) CurrentState() State {
	return o.stateMachine.CurrentState()
}

// IsProvisioned returns whether the device has been provisioned.
func (o *Orchestrator) IsProvisioned() bool {
	return o.stateMachine.IsProvisioned()
}

// WifiFailureCount returns the current Wi-Fi failure count.
func (o *Orchestrator) WifiFailureCount() int {
	return o.stateMachine.WifiFailureCount()
}

// ResetWifiFailures resets the Wi-Fi failure counter.
func (o *Orchestrator) ResetWifiFailures() error {
	return o.stateMachine.ResetWifiFailures()
}

// IncrementWifiFailures increments the Wi-Fi failure counter.
// If the threshold is reached, it activates the captive portal.
func (o *Orchestrator) IncrementWifiFailures() error {
	return o.IncrementWifiFailuresIf(func() bool { return true })
}

// IncrementWifiFailuresIf rechecks a monitor observation under the network lock.
func (o *Orchestrator) IncrementWifiFailuresIf(stillFailed func() bool) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	previous := o.stateMachine.CurrentState()
	if previous != WifiConnect || !stillFailed() {
		return nil
	}
	if err := o.stateMachine.IncrementWifiFailures(); err != nil {
		return err
	}
	if previous != FirstBootAP && o.stateMachine.CurrentState() == FirstBootAP {
		if err := o.handleFirstBootAP(); err != nil {
			return errors.Join(err, o.stateMachine.Transition(previous))
		}
	}
	return nil
}

func (o *Orchestrator) activateConfiguredAP(config *storage.WifiConfig) error {
	if err := o.stopAccessPointServices(); err != nil {
		return err
	}
	if err := o.configGenerator.CleanupWifiConnections(); err != nil {
		return err
	}
	if err := o.configGenerator.GenerateDnsmasqConfig(network.ConfiguredAP); err != nil {
		return err
	}
	if err := o.configGenerator.ConfigureConfiguredAP(config); err != nil {
		return err
	}
	if err := o.systemdManager.EnableTarget(systemd.TargetAP); err != nil {
		return errors.Join(err, o.stopAccessPointServices(), o.configGenerator.CleanupWifiConnections())
	}
	return nil
}

func (o *Orchestrator) activateClient(config *storage.WifiConfig) error {
	if err := o.stopAccessPointServices(); err != nil {
		return err
	}
	if err := o.configGenerator.CleanupWifiConnections(); err != nil {
		return err
	}
	if err := o.configGenerator.ConfigureWifiClientAndWait(config); err != nil {
		return err
	}
	return o.systemdManager.EnableTarget(systemd.TargetWifiClient)
}

// ApplyWifiConfig applies a candidate and restores the previous network on failure.
func (o *Orchestrator) ApplyWifiConfig(config *storage.WifiConfig, dataDir string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	return applyWifiChange(o.storage, dataDir, config, wifiChangeActions{
		activateAP:       o.activateConfiguredAP,
		activateClient:   o.activateClient,
		activateRecovery: o.handleFirstBootAP,
		restoreState:     o.stateMachine.(*stateMachine).restoreState,
		setHostname:      systemd.SetTransientHostname,
	})
}

type wifiChangeActions struct {
	activateAP       func(*storage.WifiConfig) error
	activateClient   func(*storage.WifiConfig) error
	activateRecovery func() error
	restoreState     func(*storage.SystemState) error
	setHostname      func(string) error
}

func applyWifiChange(st storage.Storage, dataDir string, config *storage.WifiConfig, actions wifiChangeActions) error {
	previousConfig, err := st.LoadWifiConfig()
	if err != nil {
		return err
	}
	previousState, err := st.LoadSystemState()
	if err != nil || previousState == nil {
		return fmt.Errorf("load previous system state: %v", err)
	}
	fs := storage.NewFileStorage(dataDir)
	hostnamePath := filepath.Join(dataDir, "device", "hostname")
	oldFile, err := os.ReadFile(hostnamePath)
	hadHostname := err == nil
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("read previous hostname: %w", err)
	}
	oldHostname, err := os.Hostname()
	if err != nil {
		return fmt.Errorf("read current hostname: %w", err)
	}
	snapshot := &storage.WifiSnapshot{
		Config: previousConfig, State: previousState, HostnameFile: string(oldFile),
		HasHostnameFile: hadHostname, RuntimeHostname: oldHostname,
	}
	if err := fs.BeginWifiChange(snapshot); err != nil {
		return fmt.Errorf("begin Wi-Fi change: %w", err)
	}
	networkChanged := false
	restore := func() error {
		var failures []error
		canFinish := true
		if err := fs.RestoreWifiChange(snapshot); err != nil {
			failures = append(failures, fmt.Errorf("restore persistent configuration: %w", err))
			canFinish = false
		}
		if err := actions.setHostname(oldHostname); err != nil {
			failures = append(failures, fmt.Errorf("restore hostname: %w", err))
			canFinish = false
		}
		if err := actions.restoreState(previousState); err != nil {
			failures = append(failures, fmt.Errorf("restore system state: %w", err))
			canFinish = false
		}
		var networkErr error
		switch {
		case !networkChanged:
		case State(previousState.State) == Online || State(previousState.State) == WifiConnect:
			if previousConfig == nil {
				networkErr = errors.New("missing previous client configuration")
			} else {
				networkErr = actions.activateClient(previousConfig)
			}
		case State(previousState.State) == ConfiguredAP:
			if previousConfig == nil {
				networkErr = errors.New("missing previous AP configuration")
			} else {
				networkErr = actions.activateAP(previousConfig)
			}
		default:
			networkErr = actions.activateRecovery()
		}
		if networkErr != nil {
			failures = append(failures, fmt.Errorf("restore previous network: %w", networkErr))
			fallback := *previousState
			fallback.State = string(FirstBootAP)
			fallback.WifiFailureCount = maxWifiFailures
			if err := actions.restoreState(&fallback); err != nil {
				failures = append(failures, fmt.Errorf("save recovery state: %w", err))
				canFinish = false
			} else if err := actions.activateRecovery(); err != nil {
				failures = append(failures, fmt.Errorf("activate recovery portal: %w", err))
				canFinish = false
			}
		}
		if canFinish {
			if err := fs.FinishWifiChange(); err != nil {
				failures = append(failures, fmt.Errorf("finish Wi-Fi rollback: %w", err))
			}
		}
		return errors.Join(failures...)
	}
	fail := func(err error) error {
		return errors.Join(err, restore())
	}
	if err := actions.setHostname(config.NetworkName); err != nil {
		return fail(err)
	}
	networkChanged = true
	if config.Mode == "ap" {
		err = actions.activateAP(config)
	} else {
		err = actions.activateClient(config)
	}
	if err != nil {
		return fail(fmt.Errorf("activate new Wi-Fi configuration: %w", err))
	}
	if err := fs.SaveDeviceField("hostname", config.NetworkName); err != nil {
		return fail(err)
	}
	if err := st.SaveWifiConfig(config); err != nil {
		return fail(err)
	}
	next := *previousState
	next.WifiFailureCount = 0
	next.State = string(Online)
	if config.Mode == "ap" {
		next.State = string(ConfiguredAP)
	}
	if err := actions.restoreState(&next); err != nil {
		return fail(err)
	}
	if err := fs.FinishWifiChange(); err != nil {
		return fail(fmt.Errorf("commit Wi-Fi change: %w", err))
	}
	log.Printf("Wi-Fi configuration applied in mode %s", config.Mode)
	return nil
}

// CanTransitionTo checks if a transition to the target state is possible.
func (o *Orchestrator) CanTransitionTo(target State) bool {
	return o.stateMachine.CanTransitionTo(target)
}

// SetProvisioned marks the device as provisioned.
// This is called after Wi-Fi configuration is received.
func (o *Orchestrator) SetProvisioned() error {
	return o.stateMachine.SetProvisioned()
}

// Transition performs a simple state transition without orchestration.
// This implements the StateMachine interface.
// For orchestrated transitions with config generation, use TransitionTo() instead.
func (o *Orchestrator) Transition(target State) error {
	return o.stateMachine.Transition(target)
}
