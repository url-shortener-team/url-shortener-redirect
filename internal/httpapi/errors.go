package httpapi

import (
	"encoding/json"
	"net/http"
)

// CodeInternalError is the machine-readable code of an unexpected failure,
// shared with other services of the team.
const CodeInternalError = "internal_error"

// ErrorResponse is the unified error body: a stable code and a user-facing
// message in English. Internal details are never included.
type ErrorResponse struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	// The status line is already sent; an encoding error can only mean the
	// client went away, so there is nothing useful left to do with it.
	_ = json.NewEncoder(w).Encode(body)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, ErrorResponse{Code: code, Message: message})
}
