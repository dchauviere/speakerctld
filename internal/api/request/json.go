package request

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// DecodeJSON rejects cross-origin requests, unknown fields and extra JSON values.
func DecodeJSON(w http.ResponseWriter, r *http.Request, dst interface{}) bool {
	if r.Header.Get("Content-Type") != "application/json" || !SameOrigin(r) {
		http.Error(w, "Invalid request", http.StatusForbidden)
		return false
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil || decoder.Decode(&struct{}{}) != io.EOF {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return false
	}
	return true
}

// SameOrigin rejects browser requests initiated from another origin.
func SameOrigin(r *http.Request) bool {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		if err != nil || u.Scheme != scheme || !strings.EqualFold(u.Host, r.Host) || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			return false
		}
	}
	return true
}
