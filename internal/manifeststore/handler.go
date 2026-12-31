package manifeststore

import (
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"strconv"

	"github.com/Moustafa-Elgammal/gamewarden/internal/studiosig"
)

// MaxUpload is the largest manifest an upload may carry. Give the Verifier passed to
// Handler at least this MaxBody.
const MaxUpload = 1 << 20

// Handler serves the studio's manifest endpoints. Requests are signed (agentsig) with the
// ADMIN key, which should differ from the key that signs player calls: whoever holds it
// decides which tools agents may call. The signed X-AG-Player names the acting admin and is
// recorded on the version. Mount it at /v1/studio/manifest and /v1/studio/manifest/.
//
//	PUT  /v1/studio/manifest                       upload and activate (JSON, or YAML with Content-Type application/yaml)
//	GET  /v1/studio/manifest                       the active manifest
//	GET  /v1/studio/manifest/versions              all versions, newest first
//	GET  /v1/studio/manifest/versions/{id}         one version with its manifest
//	POST /v1/studio/manifest/validate              check a manifest, store nothing (same body as the upload)
//	POST /v1/studio/manifest/versions/{id}/activate  roll back (or forward) to a version
func Handler(m *Manager, v *studiosig.Verifier) http.Handler {
	h := &handler{m: m, v: v}
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /v1/studio/manifest", h.upload)
	mux.HandleFunc("GET /v1/studio/manifest", h.active)
	mux.HandleFunc("GET /v1/studio/manifest/versions", h.list)
	mux.HandleFunc("GET /v1/studio/manifest/versions/{id}", h.version)
	mux.HandleFunc("POST /v1/studio/manifest/validate", h.validate)
	mux.HandleFunc("POST /v1/studio/manifest/versions/{id}/activate", h.activate)
	return mux
}

type handler struct {
	m *Manager
	v *studiosig.Verifier
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, code string) {
	reply(w, status, map[string]string{"error": code})
}

// verify checks the admin signature and returns the acting admin and the body.
func (h *handler) verify(w http.ResponseWriter, r *http.Request) (string, []byte, bool) {
	actor, body, err := h.v.Verify(w, r)
	switch {
	case err == nil:
		return actor, body, true
	case errors.Is(err, studiosig.ErrBusy):
		fail(w, http.StatusServiceUnavailable, "temporarily_unavailable")
	case errors.Is(err, studiosig.ErrTooLarge):
		fail(w, http.StatusRequestEntityTooLarge, "too_large")
	default:
		fail(w, http.StatusUnauthorized, "invalid_client")
	}
	return "", nil, false
}

// format picks YAML for the YAML content types and JSON for anything else.
func format(r *http.Request) Format {
	switch mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt {
	case "application/yaml", "application/x-yaml", "text/yaml":
		return YAML
	}
	return JSON
}

func (h *handler) upload(w http.ResponseWriter, r *http.Request) {
	actor, body, ok := h.verify(w, r)
	if !ok {
		return
	}
	v, err := h.m.Upload(r.Context(), actor, body, format(r))
	switch {
	case err == nil:
		reply(w, http.StatusCreated, v)
	case errors.Is(err, ErrInvalid):
		reply(w, http.StatusUnprocessableEntity, map[string]string{"error": "invalid_manifest", "detail": err.Error()})
	default:
		fail(w, http.StatusServiceUnavailable, "temporarily_unavailable")
	}
}

func (h *handler) active(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.verify(w, r); !ok {
		return
	}
	v, doc, err := h.m.store.Active(r.Context(), h.m.tenant)
	switch {
	case err == nil:
		reply(w, http.StatusOK, map[string]any{"version": v, "manifest": json.RawMessage(doc)})
	case errors.Is(err, ErrNotFound):
		fail(w, http.StatusNotFound, "not_found")
	default:
		fail(w, http.StatusServiceUnavailable, "temporarily_unavailable")
	}
}

// version returns any stored version, so a caller can compare two before a rollback.
func (h *handler) version(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.verify(w, r); !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		fail(w, http.StatusNotFound, "not_found")
		return
	}
	v, doc, err := h.m.store.Get(r.Context(), h.m.tenant, id)
	switch {
	case err == nil:
		reply(w, http.StatusOK, map[string]any{"version": v, "manifest": json.RawMessage(doc)})
	case errors.Is(err, ErrNotFound):
		fail(w, http.StatusNotFound, "not_found")
	default:
		fail(w, http.StatusServiceUnavailable, "temporarily_unavailable")
	}
}

func (h *handler) validate(w http.ResponseWriter, r *http.Request) {
	_, body, ok := h.verify(w, r)
	if !ok {
		return
	}
	c, err := Validate(body, format(r))
	if err != nil {
		reply(w, http.StatusUnprocessableEntity, map[string]string{"error": "invalid_manifest", "detail": err.Error()})
		return
	}
	reply(w, http.StatusOK, c)
}

func (h *handler) list(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.verify(w, r); !ok {
		return
	}
	vs, err := h.m.store.List(r.Context(), h.m.tenant)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "temporarily_unavailable")
		return
	}
	reply(w, http.StatusOK, map[string]any{"versions": vs})
}

func (h *handler) activate(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.verify(w, r); !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		fail(w, http.StatusNotFound, "not_found")
		return
	}
	v, err := h.m.Rollback(r.Context(), id)
	switch {
	case err == nil:
		reply(w, http.StatusOK, v)
	case errors.Is(err, ErrNotFound):
		fail(w, http.StatusNotFound, "not_found")
	case errors.Is(err, ErrInvalid):
		reply(w, http.StatusUnprocessableEntity, map[string]string{"error": "invalid_manifest", "detail": err.Error()})
	default:
		fail(w, http.StatusServiceUnavailable, "temporarily_unavailable")
	}
}
