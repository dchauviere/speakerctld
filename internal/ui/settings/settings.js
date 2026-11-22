// Global state for firmware update
let firmwareUpdateState = {
    ws: null,
    uploadInProgress: false,
    uploading: false,
    currentProgress: 0,
    currentStatus: 'idle',
    error: null
};

// Configuration constants
const FIRMWARE_CONFIG = {
    maxFileSize: 500 * 1024 * 1024, // 500MB in bytes
    maxFileSizeDisplay: '500 Mo',
    validExtensions: ['.swu', '.bin', '.img'],
    validMimeTypes: ['application/octet-stream', 'application/bin', 'application/x-bin']
};

function switchTab(event, tabName) {
    const tabButtons = document.querySelectorAll('.nav-tab');
    document.querySelectorAll('.tab-content').forEach(tab => {
        tab.classList.remove('active');
    });
    tabButtons.forEach(tab => {
        tab.classList.remove('active');
        tab.setAttribute('aria-selected', 'false');
        tab.setAttribute('tabindex', '-1');
    });
    
    const panel = document.getElementById(tabName);
    const selectedTab = event.currentTarget;
    panel.classList.add('active');
    selectedTab.classList.add('active');
    selectedTab.setAttribute('aria-selected', 'true');
    selectedTab.setAttribute('tabindex', '0');
    
    if (tabName === 'firmware') {
        loadFirmwareInfo();
    }
}

function navigateTabs(event) {
    const tabs = Array.from(document.querySelectorAll('.nav-tab'));
    const currentIndex = tabs.indexOf(document.activeElement);
    let nextIndex;

    switch (event.key) {
        case 'ArrowRight':
            nextIndex = (currentIndex + 1) % tabs.length;
            break;
        case 'ArrowLeft':
            nextIndex = (currentIndex - 1 + tabs.length) % tabs.length;
            break;
        case 'Home':
            nextIndex = 0;
            break;
        case 'End':
            nextIndex = tabs.length - 1;
            break;
        default:
            return;
    }

    event.preventDefault();
    tabs[nextIndex].focus();
    tabs[nextIndex].click();
}

let savedDevice = null;
let savedWifi = null;
let savingSettings = false;
let clientSSID = '';

function wifiValues() {
    const mode = document.getElementById('wifi-mode').value;
    return {
        networkName: document.getElementById('wifi-name').value,
        mode: mode,
        ssid: mode === 'ap' ? document.getElementById('wifi-name').value : document.getElementById('wifi-ssid').value
    };
}

function wifiChanged() {
    if (!savedWifi) return false;
    const current = wifiValues();
    return current.networkName !== savedWifi.networkName || current.mode !== savedWifi.mode ||
        current.ssid !== savedWifi.ssid || document.getElementById('wifi-password').value !== '' ||
        (document.getElementById('wifi-clear-password').checked && savedWifi.hasPassword);
}

function deviceChanged() {
    return savedDevice && (document.getElementById('device-name').value !== savedDevice.name ||
        document.getElementById('device-location').value !== savedDevice.location);
}

function updateSaveBar() {
    document.getElementById('save-bar').hidden = !(deviceChanged() || wifiChanged());
}

function updateWifiMode() {
    const ssid = document.getElementById('wifi-ssid');
    const ap = document.getElementById('wifi-mode').value === 'ap';
    if (ap && !ssid.readOnly) clientSSID = ssid.value;
    if (!ap && ssid.readOnly) ssid.value = clientSSID;
    ssid.readOnly = ap;
    if (ap) ssid.value = document.getElementById('wifi-name').value;
    updateSaveBar();
}

function loadSettings() {
    if (savingSettings || wifiChanged()) return Promise.resolve();
    return fetch('/api/settings/wifi')
    .then(response => {
        if (!response.ok) throw new Error('Impossible de charger la configuration Wi-Fi.');
        return response.json();
    })
    .then(data => {
        if (savingSettings || wifiChanged()) return;
        savedWifi = {networkName: data.networkName || '', mode: data.mode || 'client',
            ssid: data.mode === 'ap' ? data.networkName || '' : data.ssid || '', hasPassword: data.hasPassword};
        document.getElementById('wifi-name').value = data.networkName || '';
        document.getElementById('wifi-mode').value = data.mode || 'client';
        document.getElementById('wifi-ssid').value = data.ssid || '';
        document.getElementById('wifi-ssid').readOnly = data.mode === 'ap';
        clientSSID = data.mode === 'client' ? data.ssid || '' : '';
        document.getElementById('wifi-password').value = '';
        document.getElementById('wifi-clear-password').checked = false;
        document.getElementById('wifi-password').placeholder = data.hasPassword ? 'Laisser vide pour conserver le mot de passe' : 'Réseau ouvert si vide';
        document.querySelectorAll('#wifi-form input, #wifi-form select').forEach(input => { input.disabled = false; });
        updateWifiMode();
    })
    .catch(error => {
        const status = document.getElementById('wifi-status');
        status.className = 'status error';
        status.textContent = error.message;
    });
}

async function saveSettings() {
    if (savingSettings || !(deviceChanged() || wifiChanged())) return;
    const status = document.getElementById('save-status');
    const button = document.getElementById('save-settings');
    const password = document.getElementById('wifi-password').value;
    const clear = document.getElementById('wifi-clear-password').checked;
    if (clear && password) {
        status.className = 'status error';
        status.textContent = 'Choisissez un mot de passe ou un réseau ouvert, pas les deux.';
        return;
    }
    const wifiDirty = wifiChanged();
    if (deviceChanged() && !document.getElementById('device-name').checkValidity()) {
        document.getElementById('tab-info').click();
        document.getElementById('device-name').reportValidity();
        return;
    }
    if (wifiDirty && !document.getElementById('wifi-form').checkValidity()) {
        document.getElementById('tab-settings').click();
        document.getElementById('wifi-form').reportValidity();
        return;
    }
    const data = wifiValues();
    if (clear || password) data.psk = clear ? '' : password;
    savingSettings = true;
    button.disabled = true;
    const inputs = document.querySelectorAll('#device-name, #device-location, #wifi-form input, #wifi-form select');
    inputs.forEach(input => { input.disabled = true; });
    status.className = 'status info';
    status.textContent = 'Enregistrement en cours ; la connexion peut être interrompue.';
    try {
        for (const [field, id, key] of [['friendly_name', 'device-name', 'name'], ['location', 'device-location', 'location']]) {
            const value = document.getElementById(id).value;
            if (savedDevice && value !== savedDevice[key]) {
                const response = await fetch('/api/system/device', {
                    method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify({field, value})
                });
                if (!response.ok) throw new Error(await response.text());
                savedDevice[key] = value.trim();
                document.getElementById(id).value = savedDevice[key];
            }
        }
        if (wifiDirty) {
            const page = document.getElementById('wifi-reboot-page');
            const frame = page.querySelector('iframe');
            await new Promise((resolve, reject) => {
                frame.onload = resolve;
                frame.onerror = () => {
                    page.hidden = true;
                    reject(new Error('Impossible de charger la page de redémarrage.'));
                };
                frame.src = '/rebooting?wifi=1';
                page.hidden = false;
            });
            await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
            let response;
            try {
                response = await fetch('/api/settings/wifi', {
                    method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify(data)
                });
            } catch (error) {
                frame.contentWindow.postMessage('wifi-unconfirmed', window.location.origin);
                return;
            }
            if (!response.ok) {
                page.hidden = true;
                throw new Error(await response.text());
            }
            let result;
            try {
                result = await response.json();
            } catch (error) {
                frame.contentWindow.postMessage('wifi-unconfirmed', window.location.origin);
                return;
            }
            if (result.reboot) return;
            page.hidden = true;
            savedWifi = {...data, hasPassword: clear ? false : password ? true : savedWifi.hasPassword};
            document.getElementById('wifi-password').value = '';
            document.getElementById('wifi-clear-password').checked = false;
            document.getElementById('wifi-password').placeholder = savedWifi.hasPassword ? 'Laisser vide pour conserver le mot de passe' : 'Réseau ouvert si vide';
        }
        status.className = 'status success';
        status.textContent = 'Configuration sauvegardée.';
    } catch (error) {
        status.className = 'status error';
        status.textContent = 'Sauvegarde incomplète ou non confirmée : ' + error.message;
    } finally {
        inputs.forEach(input => { input.disabled = input.closest('#wifi-form') ? !savedWifi : !savedDevice; });
        button.disabled = false;
        savingSettings = false;
        updateSaveBar();
    }
    if (!deviceChanged() && !wifiChanged()) refreshInfo();
}

function refreshSettings() {
    loadSettings();
}

async function factoryReset() {
    if (!window.confirm('Effacer toutes les données persistantes, y compris l\'identité de l\'appareil, et redémarrer ? Cette opération est irréversible.')) {
        return;
    }
    const button = document.getElementById('factory-reset-btn');
    const status = document.getElementById('factory-reset-status');
    button.disabled = true;
    status.className = 'status info';
    status.textContent = 'Demande de réinitialisation en cours...';
    try {
        const response = await fetch('/api/system/factory-reset', {
            method: 'POST',
            headers: {'Content-Type': 'application/json'},
            body: JSON.stringify({confirm: true})
        });
        if (!response.ok) {
            throw new Error(await response.text());
        }
        status.textContent = 'Réinitialisation demandée. L\'enceinte va redémarrer.';
    } catch (error) {
        status.className = 'status error';
        status.textContent = 'Échec de la demande : ' + error.message;
        button.disabled = false;
    }
}

function loadFirmwareInfo() {
    fetch('/api/firmware/info')
    .then(response => response.json())
    .then(data => {
        document.getElementById('current-version').textContent = data.version || 'Inconnu';
        document.getElementById('current-date').textContent = data.date || 'Inconnu';
    })
    .catch(error => {
        console.error('Error loading firmware info:', error);
        document.getElementById('current-version').textContent = 'Erreur';
        document.getElementById('current-date').textContent = 'Erreur';
    });
}

function checkUpdate() {
    const checkBtn = document.getElementById('check-update-btn');
    const statusDiv = document.getElementById('upload-status');
    
    if (checkBtn) {
        checkBtn.disabled = true;
    }
    
    showStatus('Vérification des mises à jour...', 'info');
    
    fetch('/api/firmware/check')
    .then(response => response.json())
    .then(data => {
        if (checkBtn) {
            checkBtn.disabled = false;
        }
        
        if (data.updateAvailable) {
            showStatus('Mise à jour disponible! Version: ' + data.latestVersion, 'success');
            document.getElementById('update-btn').disabled = false;
        } else {
            showStatus('Aucune mise à jour disponible. Version actuelle: ' + data.currentVersion, 'info');
        }
    })
    .catch(error => {
        if (checkBtn) {
            checkBtn.disabled = false;
        }
        showStatus('Erreur: ' + error.message, 'error');
    });
}

// Initialize WebSocket connection for firmware update progress
function initWebSocket() {
    // Close existing connection if any
    if (firmwareUpdateState.ws) {
        firmwareUpdateState.ws.close();
        firmwareUpdateState.ws = null;
    }

    // Create new WebSocket connection
    // Use wss:// if the page was loaded with https://, otherwise ws://
    const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    const wsUrl = protocol + '//' + window.location.host + '/ws';
    
    try {
        firmwareUpdateState.ws = new WebSocket(wsUrl);
        
        firmwareUpdateState.ws.onopen = function() {
            console.log('WebSocket connection established for firmware updates');
        };
        
        firmwareUpdateState.ws.onmessage = function(event) {
            const data = JSON.parse(event.data);
            console.log('WebSocket message:', data);
            
            if (data.type === 'firmware_progress') {
                handleFirmwareProgress(data.payload);
            } else if (data.type === 'firmware_update') {
                if (data.payload.success === true) {
                    handleFirmwareComplete(data.payload);
                } else if (data.payload.error) {
                    handleFirmwareFailed(data.payload);
                } else {
                    handleFirmwareUpdate(data.payload);
                }
            } else if (data.type === 'firmware_status') {
                handleFirmwareStatus(data.payload);
            }
        };
        
        firmwareUpdateState.ws.onclose = function() {
            console.log('WebSocket connection closed');
            // Attempt to reconnect after a delay
            setTimeout(initWebSocket, 5000);
        };
        
        firmwareUpdateState.ws.onerror = function(error) {
            console.error('WebSocket error:', error);
        };
        
    } catch (error) {
        console.error('Failed to create WebSocket:', error);
    }
}

// Handle firmware progress updates
function handleFirmwareProgress(progress) {
    firmwareUpdateState.currentProgress = progress;
    firmwareUpdateState.currentStatus = progress.status;
    
    firmwareUpdateState.uploading = false;
    setProgress('Mise à jour en cours', progress.step_percent || progress.download_percent || 0);
    hideStatus();
}

// Show the progress bar with a phase label and a percentage
function setProgress(label, percent) {
    const container = document.getElementById('firmware-progress-container');
    const labelEl = document.getElementById('firmware-progress-label');
    const bar = document.getElementById('firmware-progress-bar');
    const percentEl = document.getElementById('firmware-progress-percent');
    if (container) container.classList.remove('hidden');
    if (labelEl) labelEl.textContent = label;
    if (bar) bar.value = percent;
    if (percentEl) percentEl.textContent = percent + '%';
}

// Upload the firmware with XHR, which (unlike fetch) reports upload progress
function uploadFirmware(formData) {
    return new Promise((resolve, reject) => {
        const xhr = new XMLHttpRequest();
        xhr.open('POST', '/api/firmware/upload');
        xhr.upload.onprogress = function(e) {
            if (e.lengthComputable && firmwareUpdateState.uploading) {
                setProgress('Téléchargement du firmware', Math.round(e.loaded * 100 / e.total));
            }
        };
        xhr.onload = function() {
            let data = {};
            try { data = JSON.parse(xhr.responseText); } catch (e) { /* not JSON */ }
            if (xhr.status < 200 || xhr.status >= 300) {
                reject(new Error(data.message || data.error || 'Échec du téléchargement: ' + xhr.statusText));
            } else {
                resolve(data);
            }
        };
        xhr.onerror = function() { reject(new Error('Erreur réseau pendant le téléchargement')); };
        xhr.send(formData);
    });
}

// Handle firmware update status
function handleFirmwareStatus(status) {
    firmwareUpdateState.currentStatus = status.status;
    
    if (status.status === 'idle') {
        firmwareUpdateState.uploadInProgress = false;
    } else if (status.status === 'start' || status.status === 'run' || status.status === 'download') {
        firmwareUpdateState.uploadInProgress = true;
    }
}

// Show the reboot landing page, which polls until the speaker is back
function redirectToRebooting() {
    if (firmwareUpdateState.rebooting) {
        return;
    }
    firmwareUpdateState.rebooting = true;
    window.location.href = '/rebooting';
}

// Handle firmware update completion
function handleFirmwareComplete(payload) {
    if (payload.reboot) {
        redirectToRebooting();
        return;
    }
    firmwareUpdateState.uploadInProgress = false;
    firmwareUpdateState.currentProgress = 100;
    firmwareUpdateState.currentStatus = 'success';
    
    showStatus('Mise à jour terminée avec succès! ' + payload.message, 'success');
    
    // Reset file input
    const fileInput = document.getElementById('firmware-file');
    if (fileInput) {
        fileInput.value = '';
    }
    
    // Re-enable buttons
    const updateBtn = document.getElementById('update-btn');
    const checkBtn = document.getElementById('check-update-btn');
    if (updateBtn) {
        updateBtn.disabled = false;
    }
    if (checkBtn) {
        checkBtn.disabled = false;
    }
    
    // Refresh firmware info
    setTimeout(loadFirmwareInfo, 2000);
}

// Handle firmware update failure
function handleFirmwareFailed(payload) {
    firmwareUpdateState.uploadInProgress = false;
    firmwareUpdateState.currentStatus = 'failed';
    firmwareUpdateState.error = payload.message || payload.error || 'Erreur inconnue';
    
    // Replace the progress bar with the error message
    const failedContainer = document.getElementById('firmware-progress-container');
    if (failedContainer) {
        failedContainer.classList.add('hidden');
    }
    showStatus('Échec de la mise à jour: ' + firmwareUpdateState.error, 'error');
    
    // Re-enable buttons
    const updateBtn = document.getElementById('update-btn');
    const checkBtn = document.getElementById('check-update-btn');
    if (updateBtn) {
        updateBtn.disabled = false;
    }
    if (checkBtn) {
        checkBtn.disabled = false;
    }
}

// Handle firmware update started/stopped
function handleFirmwareUpdate(payload) {
    if (payload.status === 'started') {
        firmwareUpdateState.uploadInProgress = true;
        firmwareUpdateState.currentStatus = 'started';
        hideStatus();
    }
}

// Hide status message
function hideStatus() {
    const statusDiv = document.getElementById('upload-status');
    if (statusDiv) {
        statusDiv.classList.add('hidden');
    }
}

// Show status message
function showStatus(message, type) {
    const statusDiv = document.getElementById('upload-status');
    if (statusDiv) {
        statusDiv.textContent = message;
        statusDiv.className = 'status ' + type;
        statusDiv.classList.remove('hidden');
    }
}

// Update firmware upload button state based on file selection
function updateUploadButtonState() {
    const fileInput = document.getElementById('firmware-file');
    const updateBtn = document.getElementById('update-btn');
    
    if (fileInput && updateBtn) {
        // Enable update button only if a file is selected and no update is in progress
        updateBtn.disabled = fileInput.files.length === 0 || firmwareUpdateState.uploadInProgress;
    }
}

// Update firmware function - handles file upload
async function updateFirmware() {
    const fileInput = document.getElementById('firmware-file');
    const file = fileInput.files[0];
    
    if (!file) {
        showStatus('Veuillez sélectionner un fichier de firmware', 'error');
        return;
    }
    
    // Validate file type
    const validTypes = ['application/octet-stream', 'application/bin', 'application/x-bin', ''];
    const validExtensions = ['.swu', '.bin', '.img'];
    const fileName = file.name.toLowerCase();
    const hasValidExtension = validExtensions.some(ext => fileName.endsWith(ext));
    
    if (!hasValidExtension) {
        showStatus('Type de fichier invalide. Veuillez sélectionner un fichier .swu, .bin ou .img', 'error');
        return;
    }
    
    // Check file size
    if (file.size > FIRMWARE_CONFIG.maxFileSize) {
        showStatus('Le fichier est trop grand. Taille maximale: ' + FIRMWARE_CONFIG.maxFileSizeDisplay, 'error');
        return;
    }
    
    // Confirm update
    if (!window.confirm('Êtes-vous sûr de vouloir installer ce firmware? Cette opération peut prendre plusieurs minutes.')) {
        return;
    }
    
    const updateBtn = document.getElementById('update-btn');
    const checkBtn = document.getElementById('check-update-btn');
    const statusDiv = document.getElementById('upload-status');
    
    // Set state
    firmwareUpdateState.uploadInProgress = true;
    firmwareUpdateState.currentProgress = 0;
    firmwareUpdateState.currentStatus = 'uploading';
    firmwareUpdateState.error = null;
    
    // Disable buttons
    if (updateBtn) updateBtn.disabled = true;
    if (checkBtn) checkBtn.disabled = true;
    
    firmwareUpdateState.uploading = true;
    hideStatus();
    setProgress('Téléchargement du firmware', 0);
    
    // Create FormData for file upload
    const formData = new FormData();
    formData.append('firmware', file);
    
    try {
        // Upload firmware file
        const data = await uploadFirmware(formData);
        firmwareUpdateState.uploading = false;
        
        if (data.status === 'started') {
            setProgress('Mise à jour en cours', 0);
            hideStatus();
            // The update is now running in the background
            // Progress will be reported via WebSocket
        } else {
            throw new Error('Réponse inattendue du serveur');
        }
        
    } catch (error) {
        firmwareUpdateState.uploading = false;
        firmwareUpdateState.uploadInProgress = false;
        firmwareUpdateState.error = error.message;
        const progressBox = document.getElementById('firmware-progress-container');
        if (progressBox) progressBox.classList.add('hidden');
        
        // Re-enable buttons
        if (updateBtn) updateBtn.disabled = false;
        if (checkBtn) checkBtn.disabled = false;
        
        showStatus('Erreur: ' + error.message, 'error');
        console.error('Firmware upload error:', error);
    }
}

// Cancel firmware update
async function cancelFirmwareUpdate() {
    if (!firmwareUpdateState.uploadInProgress) {
        return;
    }
    
    if (!window.confirm('Êtes-vous sûr de vouloir annuler la mise à jour du firmware?')) {
        return;
    }
    
    try {
        const response = await fetch('/api/firmware/cancel', {
            method: 'POST',
            headers: {'Content-Type': 'application/json'}
        });
        
        if (response.ok) {
            showStatus('Mise à jour annulée', 'info');
            firmwareUpdateState.uploadInProgress = false;
            firmwareUpdateState.currentStatus = 'cancelled';
        } else {
            const errorData = await response.json().catch(() => ({}));
            showStatus('Échec de l\'annulation: ' + (errorData.error || response.statusText), 'error');
        }
    } catch (error) {
        showStatus('Erreur lors de l\'annulation: ' + error.message, 'error');
    }
}

// Get firmware update status
function getFirmwareStatus() {
    fetch('/api/firmware/status')
    .then(response => response.json())
    .then(data => {
        console.log('Firmware status:', data);
        const wasInProgress = firmwareUpdateState.uploadInProgress;
        firmwareUpdateState.currentStatus = data.status;
        firmwareUpdateState.uploadInProgress = data.is_running || data.in_progress;

        // Fallback if the completion event was missed on the WebSocket
        if (wasInProgress && data.status === 'success' && !data.is_running) {
            redirectToRebooting();
            return;
        }
        
        if (data.is_running || data.in_progress) {
            // Update is in progress, show status
            const progress = data.progress || {};
            handleFirmwareProgress(progress);
        }
    })
    .catch(error => {
        console.error('Error getting firmware status:', error);
    });
}

// Format file size for display
function formatFileSize(bytes) {
    if (bytes < 1024) return bytes + ' octets';
    if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(2) + ' Ko';
    if (bytes < 1024 * 1024 * 1024) return (bytes / (1024 * 1024)).toFixed(2) + ' Mo';
    return (bytes / (1024 * 1024 * 1024)).toFixed(2) + ' Go';
}

// Set up file upload drag and drop
function setupFileUpload() {
    const fileUploadDiv = document.getElementById('file-upload');
    const fileInput = document.getElementById('firmware-file');
    
    if (!fileUploadDiv || !fileInput) {
        return;
    }
    
    // Handle file selection
    fileInput.addEventListener('change', function() {
        updateUploadButtonState();
        
        // Show selected file name
        if (this.files.length > 0) {
            const fileName = this.files[0].name;
            const fileInfo = document.getElementById('file-info');
            if (fileInfo) {
                fileInfo.textContent = 'Fichier sélectionné: ' + fileName + ' (' + formatFileSize(this.files[0].size) + ')';
                fileInfo.classList.remove('hidden');
            }
        }
    });
    
    // Drag and drop handlers
    fileUploadDiv.addEventListener('dragover', function(e) {
        e.preventDefault();
        e.stopPropagation();
        this.classList.add('dragover');
    });
    
    fileUploadDiv.addEventListener('dragleave', function(e) {
        e.preventDefault();
        e.stopPropagation();
        this.classList.remove('dragover');
    });
    
    fileUploadDiv.addEventListener('drop', function(e) {
        e.preventDefault();
        e.stopPropagation();
        this.classList.remove('dragover');
        
        if (e.dataTransfer.files.length > 0) {
            fileInput.files = e.dataTransfer.files;
            updateUploadButtonState();
            
            const fileName = e.dataTransfer.files[0].name;
            const fileInfo = document.getElementById('file-info');
            if (fileInfo) {
                fileInfo.textContent = 'Fichier sélectionné: ' + fileName + ' (' + formatFileSize(e.dataTransfer.files[0].size) + ')';
                fileInfo.classList.remove('hidden');
            }
        }
    });
    
    // Click to select file
    fileUploadDiv.addEventListener('click', function() {
        fileInput.click();
    });
}

function loadSystemInfo() {
    if (savingSettings) return Promise.resolve();
    return fetch('/api/system/info')
    .then(response => {
        if (!response.ok) throw new Error('Impossible de charger les informations.');
        return response.json();
    })
    .then(data => {
        if (!savingSettings && !deviceChanged()) {
            savedDevice = {name: data.deviceName || '', location: data.location || ''};
            document.getElementById('device-name').value = savedDevice.name;
            document.getElementById('device-location').value = savedDevice.location;
            document.getElementById('device-name').disabled = false;
            document.getElementById('device-location').disabled = false;
        }
        document.getElementById('system-version').textContent = data.version || 'Inconnue';
        document.getElementById('network-name').textContent = data.networkName || 'Non configuré';
        document.getElementById('network-mode').textContent = data.mode === 'ap' ? "Point d'accès" : data.mode === 'client' ? 'Client' : 'Non configuré';
        document.getElementById('ip-address').textContent = data.ipAddress || 'Non disponible';
        document.getElementById('network-ssid').textContent = data.ssid || 'Non configuré';
        document.getElementById('network-status').textContent = data.connected ? 'Connecté' : 'Déconnecté';
        document.getElementById('configure-wifi').hidden = data.state !== 'FIRSTBOOT_AP';
        updateSaveBar();
    })
    .catch(error => {
        console.error('Error loading system info:', error);
        const status = document.getElementById('device-status');
        status.className = 'status error';
        status.textContent = error.message;
        throw error;
    });
}

function refreshInfo() {
    loadSystemInfo().catch(() => {});
}

// Initialize - load data on page load
document.addEventListener('DOMContentLoaded', function() {
    refreshInfo();
    loadSettings();
    document.querySelectorAll('#device-name, #device-location, #wifi-form input, #wifi-form select').forEach(input => {
        const onChange = () => {
            document.getElementById('save-status').className = 'status hidden';
            updateWifiMode();
        };
        input.addEventListener('input', onChange);
        input.addEventListener('change', onChange);
    });
    
    // Set up file upload
    setupFileUpload();
    
    // Initialize WebSocket connection
    initWebSocket();
    
    // Check firmware update status periodically
    setInterval(getFirmwareStatus, 5000);
    
    // Check if there's an update in progress on page load
    getFirmwareStatus();
});
