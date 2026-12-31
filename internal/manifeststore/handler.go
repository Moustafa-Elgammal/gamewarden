package manifeststore

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/studiosig"
	"github.com/Moustafa-Elgammal/gamewarden/internal/turns"
)

// MaxUpload is the largest manifest an upload may carry. Give the Verifier passed to
// Handler at least this MaxBody.
const MaxUpload = 1 << 20

// MaxYAML is the largest one in YAML. Reading YAML takes many times its size in memory, and some
// documents a lot of time. JSON may be as large as MaxUpload.
const MaxYAML = 256 << 10

const (
	// readWait is how long a manifest waits for the ones before it.
	readWait = 10 * time.Second
	// storeTime bounds the change itself, which goes on although the caller leaves.
	storeTime = 15 * time.Second
	// maxDetail bounds the text about what is wrong with a manifest.
	maxDetail = 8 << 10
)

// Audit naming for the admin activity feed. The event's argument hash is the manifest's SHA-256,
// so it matches the sha256 of the version that went live.
const (
	AuditUpload   = "admin.manifest.upload"
	AuditActivate = "admin.manifest.activate"
)

// Handler serves the studio's manifest endpoints. Requests are signed (agentsig) with the
// ADMIN key, which should differ from the key that signs player calls: whoever holds it
// decides which tools agents may call. The signed X-AG-Player names the acting admin. It is
// recorded on the version that it uploads, and in an audit event for every change that goes live.
// Mount it at /v1/studio/manifest and /v1/studio/manifest/.
//
//	PUT  /v1/studio/manifest                       upload and activate (JSON, or YAML with Content-Type application/yaml)
//	GET  /v1/studio/manifest                       the active manifest
//	GET  /v1/studio/manifest/versions              all versions, newest first
//	GET  /v1/studio/manifest/versions/{id}         one version with its manifest
//	POST /v1/studio/manifest/validate              check a manifest, store nothing (same body as the upload)
//	                                               ?draft=1: rules added later are listed, not refused
//	POST /v1/studio/manifest/versions/{id}/activate  roll back (or forward) to a version
func Handler(m *Manager, v *studiosig.Verifier, a audit.Auditor) http.Handler {
	h := &handler{m: m, v: v, audit: a, now: time.Now, reading: turns.New(1)}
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
	m     *Manager
	v     *studiosig.Verifier
	audit audit.Auditor
	now   func() time.Time
	// reading lets in one uploaded document at a time: a hostile one takes a lot of memory for its size.
	reading turns.Turns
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
	return h.checked(w, r, h.v.Verify)
}

func (h *handler) checked(w http.ResponseWriter, r *http.Request, verify func(http.ResponseWriter, *http.Request) (string, []byte, error)) (string, []byte, bool) {
	actor, body, err := verify(w, r)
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

// turn waits until the document may be read. The caller must call leave. It answers when it is refused.
func (h *handler) turn(w http.ResponseWriter, r *http.Request, body []byte) (leave func(), ok bool) {
	if format(r) == YAML && len(body) > MaxYAML {
		refuse(w, errors.New("a manifest in YAML can have at most 256 KiB, send a larger one as JSON"))
		return nil, false
	}
	ctx, cancel := context.WithTimeout(r.Context(), readWait)
	defer cancel()
	leave, err := h.reading.Wait(ctx)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "temporarily_unavailable")
		return nil, false
	}
	return leave, true
}

// refuse says what is wrong with a manifest.
func refuse(w http.ResponseWriter, err error) {
	detail := err.Error()
	if len(detail) > maxDetail {
		detail = strings.ToValidUTF8(detail[:maxDetail], "") + "..."
	}
	reply(w, http.StatusUnprocessableEntity, map[string]string{"error": "invalid_manifest", "detail": detail})
}

func (h *handler) upload(w http.ResponseWriter, r *http.Request) {
	actor, body, ok := h.verify(w, r)
	if !ok {
		return
	}
	leave, ok := h.turn(w, r, body)
	if !ok {
		return
	}
	defer leave()
	// It finishes although the caller leaves: a change without its audit event would be worse.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), storeTime)
	defer cancel()
	v, err := h.m.Upload(ctx, actor, body, format(r))
	switch {
	case err == nil:
		h.record(ctx, actor, AuditUpload, v)
		reply(w, http.StatusCreated, v)
	case errors.Is(err, ErrInvalid):
		refuse(w, err)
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
	_, body, ok := h.checked(w, r, h.v.VerifyRead)
	if !ok {
		return
	}
	leave, ok := h.turn(w, r, body)
	if !ok {
		return
	}
	defer leave()
	check := Validate
	if r.URL.Query().Get("draft") == "1" {
		check = ValidateDraft
	}
	c, err := check(body, format(r))
	if err != nil {
		refuse(w, err)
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
	actor, _, ok := h.verify(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		fail(w, http.StatusNotFound, "not_found")
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), storeTime) // as in upload
	defer cancel()
	v, err := h.m.Rollback(ctx, id)
	switch {
	case err == nil:
		h.record(ctx, actor, AuditActivate, v)
		reply(w, http.StatusOK, v)
	case errors.Is(err, ErrNotFound):
		fail(w, http.StatusNotFound, "not_found")
	case errors.Is(err, ErrInvalid):
		refuse(w, err)
	default:
		fail(w, http.StatusServiceUnavailable, "temporarily_unavailable")
	}
}

// record notes who changed what agents may call. For an activation this is the only trace: the
// version keeps the name of whoever uploaded it.
func (h *handler) record(ctx context.Context, actor, action string, v Version) {
	slog.Info("manifest changed", "actor", actor, "action", action, "tenant", h.m.tenant, "version", v.ID, "sha256", v.SHA256)
	if h.audit == nil {
		return
	}
	audit.RecordDetached(ctx, h.audit, audit.Event{
		Time: h.now().UTC(), Tenant: h.m.tenant, Player: actor, Tool: action, Tier: audit.AdminTier,
		Outcome: "ok", ArgsSHA: v.SHA256,
	})
}
