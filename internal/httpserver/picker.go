package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// pickTimeout is how long the folder picker may stay open.
const pickTimeout = 10 * time.Minute

// errNoPicker is returned where there is no folder picker (not Windows).
var errNoPicker = errors.New("the folder picker works only on Windows; type the folder path instead")

// pickFolderFunc shows a folder picker that starts at start and returns the
// chosen folder, or "" when the picker was closed without a choice. Tests
// replace it.
var pickFolderFunc = pickFolder

// pickLock lets only one picker be open at a time.
var pickLock sync.Mutex

// pickFolderAPI opens the Windows folder picker on this computer and
// answers {"path": ...} or {"cancelled": true}.
func (s *settings) pickFolderAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Start string `json:"start"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid request: %v", err))
		return
	}
	if !pickLock.TryLock() {
		writeError(w, http.StatusConflict, errors.New("a folder picker is already open; finish that one first"))
		return
	}
	defer pickLock.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), pickTimeout)
	defer cancel()
	path, err := pickFolderFunc(ctx, in.Start)
	switch {
	case errors.Is(err, errNoPicker):
		writeError(w, http.StatusNotImplemented, err)
	case err != nil:
		writeError(w, http.StatusInternalServerError, fmt.Errorf("the folder picker failed: %v", err))
	case path == "":
		writeJSON(w, http.StatusOK, map[string]any{"cancelled": true})
	default:
		writeJSON(w, http.StatusOK, map[string]any{"path": path})
	}
}
